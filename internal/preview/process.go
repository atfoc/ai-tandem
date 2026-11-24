package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-whiteboard/internal/agent"
)

const (
	PreviewReadyTimeout = 60 * time.Second
	previewProbeTimeout = 2 * time.Second
	previewStopGrace    = 800 * time.Millisecond
	previewLogLimit     = 48 << 10
)

// Process tracks one development server started by Tandem, or an attachment
// to a server owned elsewhere. The launch configuration must be authorized
// by the caller before starting or probing a server.
type Process struct {
	cfg    LaunchConfig
	probe  networkProbe
	run    *agent.Run
	logs   processLog
	redact *strings.Replacer
	done   chan struct{}

	stopped  atomic.Bool
	stopOnce sync.Once
	stopErr  error
	killOnce sync.Once
	killErr  error
	endOnce  sync.Once
	exitErr  error // written before done closes
}

type networkProbe func(ctx context.Context, kind, value string) (string, error)

// StartProcess prepares and starts the approved launch. ctx covers startup
// only. A runner needs a probe in its network namespace. Call Stop to clean up.
func StartProcess(ctx context.Context, cfg LaunchConfig, runner agent.Runner, probe networkProbe) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if runner != nil && probe == nil {
		return nil, errors.New("a Docker preview requires a probe in the account's network")
	}
	p := &Process{
		cfg: cfg, probe: probe, done: make(chan struct{}), redact: launchRedactor(cfg),
	}
	if cfg.Attached() {
		return p, nil
	}
	if err := p.selectPort(ctx); err != nil {
		return nil, err
	}
	cfg = p.cfg
	env := make([]string, 0, len(cfg.Env)+1)
	for key, value := range cfg.Env {
		if key != "PORT" && (runtime.GOOS != "windows" || !strings.EqualFold(key, "PORT")) {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, "PORT="+strconv.Itoa(cfg.Port))
	slices.Sort(env)
	if runner == nil {
		cmd, err := hostPreviewCommand(cfg)
		if err != nil {
			return nil, err
		}
		cmd.Dir = cfg.Cwd
		cmd.Env = append(previewHostEnv(), env...)
		p.run = &agent.Run{Cmd: cmd}
	} else {
		// The Docker runner's shell sets up process ownership first. Apply
		// project variables only inside that wrapper so PATH or loader settings
		// cannot affect the commands used to establish ownership.
		argv := append([]string{"/usr/bin/env", "--"}, env...)
		argv = append(append(argv, cfg.Executable), cfg.Args...)
		run, err := runner.Command(ctx, cfg.Cwd, nil, argv)
		if err != nil {
			return nil, fmt.Errorf("prepare development server: %s", p.redact.Replace(err.Error()))
		}
		p.run = run
	}
	if err := ctx.Err(); err != nil {
		agent.ReleaseRun(p.run)
		return nil, err
	}
	cmd := p.run.Cmd
	cmd.Stdout, cmd.Stderr = &p.logs, &p.logs
	cmd.WaitDelay = previewStopGrace
	if err := agent.StartGroup(cmd); err != nil {
		agent.ReleaseRun(p.run)
		return nil, fmt.Errorf("start development server %q: %s", cfg.Describe().Executable, p.redact.Replace(err.Error()))
	}
	go p.waitExit()
	if runner == nil {
		go p.watchHostChildren()
	}
	return p, nil
}

func (p *Process) Attached() bool { return p.cfg.Attached() }

func (p *Process) URL() string { return p.cfg.URL }

func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) Err() error {
	select {
	case <-p.done:
		return p.exitErr
	default:
		return nil
	}
}

func (p *Process) Logs() string {
	text := p.redact.Replace(p.logs.String())
	if len(text) > previewLogLimit {
		text = text[len(text)-previewLogLimit:]
	}
	return strings.ToValidUTF8(text, "\uFFFD")
}

func (p *Process) Stop() error {
	p.stopOnce.Do(func() {
		p.stopped.Store(true)
		if p.Attached() {
			close(p.done)
			return
		}
		select {
		case <-p.done:
			p.stopErr = p.killErr
			return
		default:
		}
		cmd := p.run.Cmd
		if p.run.Kill == nil {
			agent.Adopt(cmd)
		}
		p.stopErr = p.killRemote()
		p.endHostTree()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
			p.stopErr = errors.Join(p.stopErr, errors.New("the development server is still stopping"))
		}
	})
	return p.stopErr
}

func (p *Process) killRemote() error {
	p.killOnce.Do(func() {
		if p.run.Kill == nil {
			return
		}
		if err := p.run.Kill(); err != nil {
			p.killErr = fmt.Errorf("stop development server: %s", p.redact.Replace(err.Error()))
		}
	})
	return p.killErr
}

func (p *Process) endHostTree() {
	p.endOnce.Do(func() { agent.EndTree(p.run.Cmd, previewStopGrace) })
}

func (p *Process) waitExit() {
	cmd := p.run.Cmd
	err := cmd.Wait()
	if p.run.Kill != nil {
		p.killRemote()
	} else {
		agent.ReleaseRun(p.run)
	}
	p.endHostTree()
	agent.Exited(cmd)
	if !p.stopped.Load() {
		if err == nil {
			p.exitErr = errors.New("the development server exited")
		} else {
			p.exitErr = fmt.Errorf("the development server exited: %s", p.redact.Replace(err.Error()))
		}
	}
	close(p.done)
}

func (p *Process) watchHostChildren() {
	if runtime.GOOS == "windows" {
		return
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-tick.C:
			agent.Adopt(p.run.Cmd)
		}
	}
}

// WaitReady probes the configured URL in the server's own network.
// It keeps trying during startup, reports the most recent failed check,
// and never follows redirects outside the approved URL.
func (p *Process) WaitReady(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, PreviewReadyTimeout)
	defer cancel()
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	var problem error
	for {
		select {
		case <-p.done:
			if err := p.Err(); err != nil {
				return err
			}
			return errors.New("the preview was stopped")
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return fmt.Errorf("the development server did not become ready at %s: %v", displayLaunchURL(p.URL()), problem)
		default:
		}
		probeCtx, probeCancel := context.WithTimeout(ctx, previewProbeTimeout)
		problem = p.probeHTTP(probeCtx)
		probeCancel()
		if problem == nil {
			select {
			case <-p.done:
				if err := p.Err(); err != nil {
					return err
				}
				return errors.New("the preview was stopped")
			default:
				return nil
			}
		}
		select {
		case <-p.done:
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (p *Process) probeHTTP(ctx context.Context) error {
	if p.probe != nil {
		_, err := p.probe(ctx, "http", p.URL())
		return err
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: dialPreviewHost}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL(), nil)
	if err != nil {
		return errors.New("invalid preview URL")
	}
	res, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return errors.New(p.redact.Replace(err.Error()))
	}
	res.Body.Close()
	return nil
}

func dialPreviewHost(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dial := net.Dialer{}
	// An explicit IP address was approved. For names, use the same policy as
	// the browser proxy and connect to the address that passed the check.
	if _, err := netip.ParseAddr(host); err == nil {
		return dial.DialContext(ctx, network, address)
	}
	addresses, err := previewHostAddresses(ctx, host, net.DefaultResolver.LookupNetIP)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, address := range addresses {
		conn, err := dial.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func previewHostAddresses(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}, nil
	}
	addresses, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	addresses = slices.DeleteFunc(addresses, func(ip netip.Addr) bool { return !publicPreviewAddress(ip) })
	if len(addresses) == 0 {
		return nil, errors.New("approve an explicit IP address for a private development host")
	}
	return addresses, nil
}

func publicPreviewAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Is4() {
		a := ip.As4()
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && a[0] != 0 && a[0] < 224 &&
			!(a[0] == 100 && a[1]&0xc0 == 64) && !(a[0] == 192 && a[1] == 0) &&
			!(a[0] == 198 && (a[1] == 18 || a[1] == 19))
	}
	return ip.Is6() && ip.As16()[0]&0xe0 == 0x20
}

func (p *Process) selectPort(ctx context.Context) error {
	taken, err := p.portTaken(ctx, p.cfg.Port)
	if err != nil {
		return fmt.Errorf("check development server port: %w", err)
	}
	if !taken {
		return nil
	}
	_, known := replacePortArgs(p.cfg.Args, p.cfg.Port, p.cfg.Port)
	mayMove := known
	if p.cfg.AutoPort != nil {
		mayMove = *p.cfg.AutoPort
	}
	u, err := launchURL(p.cfg.URL)
	if err != nil {
		return err
	}
	if !mayMove || !localPreviewHost(u.Hostname()) {
		return fmt.Errorf("port %d is already in use. Stop the other server, change the launch port, or explicitly attach to the running server", p.cfg.Port)
	}
	port, err := p.freePort(ctx)
	if err != nil {
		return fmt.Errorf("choose an available preview port: %w", err)
	}
	p.cfg.Args, _ = replacePortArgs(p.cfg.Args, p.cfg.Port, port)
	p.cfg.Port = port
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	p.cfg.URL = u.String()
	return nil
}

func replacePortArgs(args []string, original, replacement int) ([]string, bool) {
	out := slices.Clone(args)
	from, to := strconv.Itoa(original), strconv.Itoa(replacement)
	matched := false
	for i, arg := range out {
		key, value, assigned := strings.Cut(arg, "=")
		if key != "--port" && key != "-p" {
			continue
		}
		if assigned && value == from {
			out[i], matched = key+"="+to, true
		} else if !assigned && i+1 < len(out) && out[i+1] == from {
			out[i+1], matched = to, true
		}
	}
	return out, matched
}

func (p *Process) portTaken(ctx context.Context, port int) (bool, error) {
	if p.probe != nil {
		result, err := p.probe(ctx, "port", strconv.Itoa(port))
		if err != nil {
			return false, err
		}
		switch result {
		case "taken":
			return true, nil
		case "free":
			return false, nil
		default:
			return false, errors.New("the Docker port probe did not report a result")
		}
	}
	dial := net.Dialer{Timeout: 300 * time.Millisecond}
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := dial.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			conn.Close()
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (p *Process) freePort(ctx context.Context) (int, error) {
	if p.probe != nil {
		text, err := p.probe(ctx, "port", "0")
		if err != nil {
			return 0, err
		}
		port, err := strconv.Atoi(text)
		if err != nil || port < 1 || port > 65535 {
			return 0, errors.New("the Docker port probe did not return a valid port")
		}
		return port, nil
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// Only ambient runtime variables that developers need to find interpreters,
// home directories, system dependencies and temporary files reach the child.
// Project-specific environment comes from the approved launch configuration.
func previewHostEnv() []string {
	var out []string
	for _, e := range os.Environ() {
		key, _, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR", "TMP", "TEMP",
			"SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "APPDATA", "LOCALAPPDATA",
			"USERPROFILE", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMDATA", "HOMEDRIVE", "HOMEPATH":
			out = append(out, e)
		}
	}
	return out
}

// Keep extra raw bytes before the displayed tail so a secret qualified for
// redaction does not leak when the beginning of it falls outside the display.
type processLog struct {
	mu   sync.Mutex
	data []byte
}

func (l *processLog) Write(p []byte) (int, error) {
	const retained = previewLogLimit + maxLaunchBytes
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	if len(p) >= retained {
		l.data = append(l.data[:0], p[len(p)-retained:]...)
		return n, nil
	}
	if excess := len(l.data) + len(p) - retained; excess > 0 {
		copy(l.data, l.data[excess:])
		l.data = l.data[:len(l.data)-excess]
	}
	l.data = append(l.data, p...)
	return n, nil
}

func (l *processLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.data)
}
