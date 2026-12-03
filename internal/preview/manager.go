package preview

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

type Scope struct {
	Chat, Branch, SID, Workspace string
	// Project owns remembered grants. Empty means the workspace.
	Project string
	Kind    model.AgentKind
}

type Options struct {
	WorkerDir, Node, Docker string
	BlockedPorts            []int
	Check                   func(Scope) bool
	Runner                  func(model.AgentKind) agent.Runner
	Prepare                 func(model.AgentKind) error
	Container               func(model.AgentKind) string
	SaveImage               func(chat, name, mimeType string, data []byte) (model.Image, error)
	// Project maps a scope to the project that owns its grants (the source
	// repository root). Empty means the scope's workspace.
	Project func(Scope) string
	// GrantsPath persists "always for this project" grants. Empty keeps them in memory.
	GrantsPath string
	// AutoLaunch and AutoAttach start launch.json entries and loopback attaches
	// without an approval card.
	AutoLaunch, AutoAttach bool
	// IdleTimeout stops unused previews. Zero means 10 minutes, negative means never.
	IdleTimeout time.Duration
	// Busy reports that the agent owning a scope is in a turn.
	Busy func(Scope) bool
	// Notify is called (without locks held) when approvals or previews change.
	Notify func(Scope)
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func problem(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type Info struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	URL        string          `json:"url,omitempty"`
	State      string          `json:"state"`
	Error      string          `json:"error,omitempty"`
	Attached   bool            `json:"attached"`
	Browser    json.RawMessage `json:"browser,omitempty"`
	Controller string          `json:"controller"`
	Pinned     bool            `json:"pinned,omitempty"`
	StopsIn    int             `json:"stopsIn,omitempty"` // seconds, shown in the last 3 minutes
	SID        string          `json:"sid,omitempty"`
	Branch     string          `json:"branch,omitempty"`
}

type Approval struct {
	ID          string             `json:"id"`
	Kind        string             `json:"kind"`
	Description string             `json:"description"`
	Launch      *LaunchDescription `json:"launch,omitempty"`
	Origin      string             `json:"origin,omitempty"`
	URL         string             `json:"url,omitempty"`
	Loopback    bool               `json:"loopback,omitempty"`
	Changed     []string           `json:"changed,omitempty"`
	AdHoc       bool               `json:"adHoc,omitempty"`
	SID         string             `json:"sid,omitempty"`
	Branch      string             `json:"branch,omitempty"`
	Project     string             `json:"-"`
	wait        *approvalWait
	fullURL     string
	tab         string
	scope       Scope
	request     LaunchRequest
	fingerprint string
	device      any
	previewID   string
	expires     time.Time
}

type approvalWait struct {
	done chan struct{}
	res  any
	err  error
}

type Status struct {
	Name     string `json:"name,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	Recovery string `json:"recovery,omitempty"`
}

type Overview struct {
	Configs     []LaunchDescription `json:"configs"`
	Previews    []Info              `json:"previews"`
	Approvals   []Approval          `json:"approvals"`
	Tools       []Status            `json:"tools"`
	Runtime     Status              `json:"runtime"`
	ConfigError string              `json:"configError,omitempty"`
}

type Manager struct {
	options       Options
	mu            sync.Mutex
	items         map[string]*session
	pending       map[string]*Approval
	shutdown      chan struct{}
	closed        bool
	generation    uint64
	installCancel context.CancelFunc
	installStatus Status
	installDone   chan struct{}
	grants        *grantStore
	pins          map[string]bool
}

type session struct {
	scope   Scope
	info    Info
	request LaunchRequest
	key     string
	device  any
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	created time.Time
	retired bool   // manager mu
	lastURL string // where the browser was when the preview ended; manager mu
	manager *Manager
	idle    bool // stopped by the idle lease; manager mu
	pinned  bool
	lastUse time.Time
	watchAt time.Time

	mu           sync.Mutex
	op           sync.Mutex
	proc         *Process
	browser      *worker
	origins      []string
	controller   string
	controlUntil time.Time
	frame        json.RawMessage
	frameAt      time.Time
	runtime      Status
}

const (
	maxPreviews        = 12
	maxPreviewHistory  = 4 * maxPreviews
	maxPending         = 32
	approvalTTL        = 30 * time.Minute
	approvalWaitTime   = 2 * time.Minute
	defaultIdle        = 10 * time.Minute
	watchTTL           = 30 * time.Second
	controlTTL         = 30 * time.Second
	browserOpenTimeout = 45 * time.Second
	browserTimeout     = 24 * time.Second
	minFrameInterval   = 200 * time.Millisecond
)

func New(options Options) *Manager {
	m := &Manager{options: options, items: map[string]*session{}, pending: map[string]*Approval{}, shutdown: make(chan struct{}),
		grants: loadGrants(options.GrantsPath), pins: map[string]bool{}}
	go m.reap()
	return m
}

func newID() string {
	var key [16]byte
	_, _ = rand.Read(key[:])
	return hex.EncodeToString(key[:])
}

func (m *Manager) Runtime() Status {
	m.mu.Lock()
	installed := m.installStatus
	m.mu.Unlock()
	if installed.State != "" {
		return installed
	}
	if _, err := bundleDir(m.options.WorkerDir); err != nil {
		return Status{State: "unavailable", Reason: err.Error(), Recovery: "Install a Tandem server build with Browser Preview."}
	}
	return Status{State: "configured", Reason: "Chromium is checked when a preview opens."}
}

func (m *Manager) Overview(scope Scope, client string, discovery []Status) Overview {
	o := Overview{Configs: []LaunchDescription{}, Previews: []Info{}, Approvals: []Approval{}, Runtime: m.Runtime()}
	if configs, err := FindConfigs(scope.Workspace); err != nil {
		o.ConfigError = err.Error()
	} else if configs != nil {
		o.Configs = configs
	}
	now := time.Now()
	var ready, degraded, unavailable Status
	m.mu.Lock()
	for _, p := range m.items {
		if p.scope != scope || p.retired {
			continue
		}
		p.mu.Lock()
		info, runtime := p.viewLocked(client), p.runtime
		p.mu.Unlock()
		o.Previews = append(o.Previews, info)
		if info.State == "stopping" {
			continue
		}
		switch runtime.State {
		case "ready":
			ready = runtime
		case "screenshot-only":
			degraded = runtime
		case "unavailable":
			unavailable = runtime
		}
	}
	for _, a := range m.pending {
		if (a.scope == scope || (scope.SID == "" && a.scope.Chat == scope.Chat && a.scope.Branch == scope.Branch)) && now.Before(a.expires) {
			o.Approvals = append(o.Approvals, *a)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(o.Previews, func(a, b Info) int { return strings.Compare(a.Name, b.Name) })
	switch {
	case ready.State != "":
		o.Runtime = ready
	case degraded.State != "":
		o.Runtime = degraded
	case unavailable.State != "" && o.Runtime.State != "installing":
		o.Runtime = unavailable
	}
	o.Tools = ToolStatus(o.Runtime, discovery)
	return o
}

func (p *session) view(client string) Info {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.viewLocked(client)
}

func (p *session) viewLocked(client string) Info {
	result := p.info
	result.Controller = "agent"
	result.Pinned = p.pinned
	if left := p.idleLeft(); left > 0 && left <= 3*time.Minute && !p.pinned {
		result.StopsIn = int(left.Seconds())
	}
	if p.ctx.Err() != nil && (result.State == "starting" || result.State == "ready") {
		result.State = "stopping"
		return result
	}
	if p.controller != "" && time.Now().Before(p.controlUntil) {
		result.Controller = "other"
		if p.controller == client {
			result.Controller = "you"
		}
	}
	return result
}

func (m *Manager) notify(scope Scope) {
	if m.options.Notify != nil {
		m.options.Notify(scope)
	}
}

// preapproved reports whether a launch needs no card: a remembered grant, or an
// automatic approval for launch.json entries and loopback attaches.
func (m *Manager) preapproved(scope Scope, req LaunchRequest, cfg LaunchConfig, key string) bool {
	project := m.project(scope)
	if cfg.Attached() {
		origin, err := m.origin(cfg.URL)
		if err != nil {
			return false
		}
		if m.grants.has(project, "attach", originKey(origin), "") {
			return true
		}
		return m.options.AutoAttach && loopbackURL(cfg.URL)
	}
	if req.Executable != "" {
		return false // an ad hoc command is only ever allowed once
	}
	return m.grants.has(project, "launch", cfg.Name, key) || m.options.AutoLaunch
}

func (m *Manager) RequestStart(scope Scope, req LaunchRequest, device any) (any, error) {
	generation, err := m.checkScope(scope)
	if err != nil {
		return nil, err
	}
	cfg, err := ResolveLaunch(scope.Workspace, req)
	if err != nil {
		return nil, err
	}
	if _, err := m.origin(cfg.URL); err != nil {
		return nil, err
	}
	key := cfg.Fingerprint()
	auto := m.preapproved(scope, req, cfg, key)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, problem("unavailable", "The Tandem server is stopping.")
	}
	if generation != m.generation {
		m.mu.Unlock()
		return nil, problem("preview_unavailable", "The preview session changed. Try again.")
	}
	for _, p := range m.items {
		if !p.retired && p.scope == scope && p.key == key {
			info := p.view("")
			switch info.State {
			case "ready", "starting":
				m.mu.Unlock()
				return info, nil
			case "stopping":
				m.mu.Unlock()
				return nil, problem("stopping", "The previous preview is still stopping. Try again shortly.")
			}
		}
	}
	for _, a := range m.pending {
		if a.scope == scope && a.fingerprint == key && time.Now().Before(a.expires) {
			m.mu.Unlock()
			return *a, nil
		}
	}
	if auto {
		m.mu.Unlock()
		return m.start(scope, cfg, req, device, generation)
	}
	desc := cfg.Describe()
	description := "Run " + desc.Name + " in " + desc.Cwd
	if cfg.Attached() {
		description = "Attach to " + desc.URL
	}
	a := &Approval{ID: newID(), Kind: "launch", Description: description, Launch: &desc, scope: scope, request: req, SID: scope.SID, Branch: scope.Branch,
		fingerprint: key, device: device, expires: time.Now().Add(approvalTTL), wait: &approvalWait{done: make(chan struct{})},
		AdHoc: req.Executable != "", Loopback: cfg.Attached() && loopbackURL(cfg.URL), URL: desc.URL, Project: m.project(scope)}
	if old, ok := m.grants.previous(a.Project, "launch", cfg.Name); ok && old != key {
		a.Changed = []string{"command, arguments, working directory or environment"}
	}
	if err := m.rememberApproval(a); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Unlock()
	m.notify(scope)
	return *a, nil
}

func (m *Manager) rememberApproval(a *Approval) error {
	if len(m.pending) >= maxPending {
		return problem("approval_limit", "Too many preview approvals are pending. Review them in Preview.")
	}
	m.pending[a.ID] = a
	return nil
}

// resolve answers whoever waits on an approval. Callers hold no lock.
func (a *Approval) resolve(res any, err error) {
	if a.wait == nil {
		return
	}
	select {
	case <-a.wait.done:
	default:
		a.wait.res, a.wait.err = res, err
		close(a.wait.done)
	}
}

func errDenied() error {
	return problem("denied", "The user denied this Browser Preview request. Do not retry it, and do not start the server through the shell to get around it.")
}

// Await blocks until the person answers an approval, the context ends, or the
// wait time passes. A false second result means it is still pending.
func (m *Manager) Await(ctx context.Context, a Approval, d time.Duration) (any, bool, error) {
	if a.wait == nil {
		return nil, false, nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-a.wait.done:
		return a.wait.res, true, a.wait.err
	case <-timer.C:
		return nil, false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// CallWait runs a preview request and, if it needs an approval, waits for the
// person's answer and finishes the request. It never holds a session lock
// while waiting.
func (m *Manager) CallWait(ctx context.Context, run func() (any, error)) (any, error) {
	res, err := run()
	if err != nil {
		return nil, err
	}
	a, ok := res.(Approval)
	if !ok {
		return res, nil
	}
	got, done, err := m.Await(ctx, a, approvalWaitTime)
	if err != nil {
		return nil, err
	}
	if !done {
		return a, nil
	}
	if a.Kind == "origin" {
		// The origin is granted: repeat the navigation that asked for it.
		return run()
	}
	return got, nil
}

func (m *Manager) Approve(scope Scope, id string, allow bool) (any, error) {
	mode := "once"
	if !allow {
		mode = "deny"
	}
	return m.Decide(scope, id, mode)
}

// Decide answers a pending approval: mode is once, always or deny. A parent
// chat scope may answer its subagents' approvals, because only a person can.
func (m *Manager) Decide(scope Scope, id, mode string) (any, error) {
	m.mu.Lock()
	a := m.pending[id]
	sameScope := a != nil && (a.scope == scope || (scope.SID == "" && a.scope.Chat == scope.Chat && a.scope.Branch == scope.Branch))
	if a == nil || !sameScope || time.Now().After(a.expires) || m.closed {
		m.mu.Unlock()
		return nil, problem("approval_missing", "That preview approval expired or belongs to a different session.")
	}
	scope = a.scope
	requestedGeneration := m.generation
	delete(m.pending, id)
	m.mu.Unlock()
	defer m.notify(scope)
	if mode == "deny" || mode == "" || (mode != "once" && mode != "always") {
		err := errDenied()
		a.resolve(nil, err)
		return map[string]any{"state": "denied"}, nil
	}
	res, err := m.apply(scope, a, mode == "always", requestedGeneration)
	a.resolve(res, err)
	return res, err
}

func (m *Manager) apply(scope Scope, a *Approval, always bool, requestedGeneration uint64) (any, error) {
	if a.Kind == "origin" {
		if always {
			m.grants.add(Grant{Project: a.Project, Kind: "origin", Key: originKey(a.Origin)})
		}
		return m.GrantOrigin(scope, a.previewID, a.Origin)
	}
	cfg, err := ResolveLaunch(scope.Workspace, a.request)
	if err != nil {
		return nil, err
	}
	if cfg.Fingerprint() != a.fingerprint {
		return nil, problem("launch_changed", "The preview command changed. Start it again to review the updated command.")
	}
	origin, err := m.origin(cfg.URL)
	if err != nil {
		return nil, err
	}
	generation, err := m.checkScope(scope)
	if err != nil {
		return nil, err
	}
	if generation != requestedGeneration {
		return nil, problem("preview_unavailable", "The preview session changed. Request approval again.")
	}
	if always && !a.AdHoc {
		if cfg.Attached() {
			m.grants.add(Grant{Project: a.Project, Kind: "attach", Key: originKey(origin)})
		} else {
			m.grants.add(Grant{Project: a.Project, Kind: "launch", Key: cfg.Name, Fingerprint: a.fingerprint})
		}
	}
	return m.start(scope, cfg, a.request, a.device, generation)
}

// checkScope never calls into the chat manager while holding Preview's lock.
// The generation catches lifecycle callbacks between the check and insertion.
func (m *Manager) checkScope(scope Scope) (uint64, error) {
	m.mu.Lock()
	generation, closed := m.generation, m.closed
	m.mu.Unlock()
	if closed || (m.options.Check != nil && !m.options.Check(scope)) {
		return 0, problem("preview_unavailable", "This session can no longer start or use a preview.")
	}
	return generation, nil
}

func (m *Manager) start(scope Scope, cfg LaunchConfig, req LaunchRequest, device any, generation uint64) (Info, error) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &session{manager: m, scope: scope, key: cfg.Fingerprint(), request: req, device: device, ctx: ctx, cancel: cancel, done: make(chan struct{}), created: time.Now(), lastUse: time.Now(),
		info: Info{SID: scope.SID, Branch: scope.Branch, ID: newID(), Name: cfg.Name, URL: cfg.URL, Attached: cfg.Attached(), State: "starting", Controller: "agent"}}
	m.mu.Lock()
	if m.closed || generation != m.generation {
		m.mu.Unlock()
		cancel()
		return Info{}, problem("preview_unavailable", "This session can no longer start a preview.")
	}
	active := 0
	for id, old := range m.items {
		select {
		case <-old.done:
			if old.scope == scope && old.key == p.key {
				delete(m.items, id)
			}
		default:
			if !old.retired && old.scope == scope && old.key == p.key {
				info := old.view("")
				m.mu.Unlock()
				cancel()
				if info.State == "stopping" {
					return Info{}, problem("stopping", "The previous preview is still stopping. Try again shortly.")
				}
				return info, nil
			}
			active++
		}
	}
	m.pruneLocked(maxPreviewHistory - 1)
	if active >= maxPreviews {
		// Make room by stopping the longest-idle unpinned preview.
		var victim *session
		var victimUse time.Time
		for _, old := range m.items {
			select {
			case <-old.done:
				continue
			default:
			}
			old.mu.Lock()
			busy := old.pinned || old.retired || old.ctx.Err() != nil || old.controller != "" && time.Now().Before(old.controlUntil) || time.Since(old.watchAt) < watchTTL
			use := old.lastUse
			old.mu.Unlock()
			if !busy && (victim == nil || use.Before(victimUse)) {
				victim, victimUse = old, use
			}
		}
		if victim == nil {
			m.mu.Unlock()
			cancel()
			return Info{}, problem("preview_limit", "The Tandem server reached its preview limit and every preview is in use or pinned. Stop one first.")
		}
		victim.idle = true
		victim.cancel()
	}
	p.pinned = m.pins[pinKey(scope, cfg.Name)]
	var resume time.Time
	for _, old := range m.items {
		if old.scope == scope && old.key == p.key && old.lastURL != "" && old.created.After(resume) {
			resume, p.lastURL = old.created, old.lastURL
		}
	}
	m.items[p.info.ID] = p
	m.mu.Unlock()
	m.notify(scope)
	initial := p.info
	go m.run(p, cfg)
	return initial, nil
}

func (m *Manager) run(p *session, cfg LaunchConfig) {
	defer close(p.done)
	ctx := p.ctx
	var process *Process
	var browser *worker
	err := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, err := bundleDir(m.options.WorkerDir)
		if err != nil {
			return err
		}
		var runner agent.Runner
		var probe networkProbe
		var cmd *exec.Cmd
		var cleanup func()
		if model.IsAlias(p.scope.Kind) {
			if m.options.Runner != nil {
				runner = m.options.Runner(p.scope.Kind)
			}
			if runner == nil || m.options.Container == nil {
				return problem("account_unavailable", "The Claude account cannot start a Browser Preview.")
			}
			if m.options.Prepare != nil {
				if err := m.options.Prepare(p.scope.Kind); err != nil {
					return problem("account_unavailable", "Prepare the Claude account for Browser Preview: %s", err)
				}
			}
			// Probe from the browser sidecar. Account images can provide Claude and
			// the project's runtime without installing Node for Tandem's probes.
			prepare, done := context.WithTimeout(ctx, 6*time.Minute)
			cmd, cleanup, err = DockerBrowserCommand(prepare, m.options.Docker, m.options.Container(p.scope.Kind), root)
			done()
			if err != nil {
				return problem("browser_unavailable", "Could not prepare the account's browser worker: %s", err)
			}
		} else {
			cmd, err = workerCommand(root, m.options.Node)
			if err != nil {
				return err
			}
		}
		browser, err = startWorker(cmd, cleanup)
		if err != nil {
			if cleanup != nil {
				cleanup()
			}
			return problem("browser_unavailable", "Could not start the browser worker: %s", err)
		}
		if runner != nil {
			probe = browser.probe
			ping, cancel := context.WithTimeout(ctx, browserOpenTimeout)
			_, err = probe(ping, "ping", "")
			cancel()
			if err != nil {
				return err
			}
		}
		startCtx, finish := context.WithTimeout(ctx, PreviewReadyTimeout)
		defer finish()
		process, err = StartProcess(startCtx, cfg, runner, probe)
		if err != nil {
			return err
		}
		p.mu.Lock()
		p.proc = process
		p.info.URL = process.URL()
		p.mu.Unlock()
		origin, err := m.origin(process.URL())
		if err != nil {
			return err
		}
		if err := process.WaitReady(startCtx); err != nil {
			return err
		}
		openURL := process.URL()
		m.mu.Lock()
		resumeURL := p.lastURL
		m.mu.Unlock()
		if resumeURL != "" {
			if a, err1 := m.origin(resumeURL); err1 == nil && a == origin {
				openURL = resumeURL // back to where the browser was before an idle stop
			}
		}
		options := map[string]any{"url": openURL, "origins": expandOrigin(origin), "blockedPorts": m.options.BlockedPorts}
		if p.device != nil {
			options["device"] = normalizeDevice(p.device)
		}
		if path := os.Getenv("AIWB_PREVIEW_BROWSER"); path != "" && runner == nil {
			options["executablePath"] = path
		}
		openCtx, cancel := context.WithTimeout(ctx, browserOpenTimeout)
		defer cancel()
		opened, err := browser.call(openCtx, "open", options)
		if err != nil {
			return err
		}
		p.mu.Lock()
		if ctx.Err() == nil {
			p.browser = browser
			p.origins = expandOrigin(origin)
			p.info.Browser = browserMetadata(opened)
			p.info.State = "ready"
			p.runtime = openedRuntime(p.info.Browser)
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-browser.done:
			return browser.exited()
		case <-process.Done():
			if err := process.Err(); err != nil {
				return err
			}
			return problem("preview_exited", "The preview server stopped. Check the logs and restart it.")
		}
	}()
	canceled := ctx.Err() != nil
	p.mu.Lock()
	var last struct{ URL string }
	_ = json.Unmarshal(p.info.Browser, &last)
	p.mu.Unlock()
	if last.URL != "" && last.URL != "about:blank" {
		m.mu.Lock()
		p.lastURL = last.URL
		m.mu.Unlock()
	}
	p.cancel()
	if browser != nil {
		browser.close()
	}
	if process != nil {
		_ = process.Stop()
	}
	p.mu.Lock()
	p.browser = nil
	p.frame = nil
	p.controller = ""
	p.runtime = Status{}
	if err != nil && !canceled {
		p.info.State, p.info.Error = "failed", err.Error()
		switch ErrorCode(err) {
		case "browser_unavailable", "browser_exited", "worker_missing", "runtime_missing":
			p.runtime = Status{State: "unavailable", Reason: err.Error(), Recovery: "Check the server's browser runtime or restart the preview."}
		}
	} else {
		p.info.State, p.info.Error = "stopped", ""
		m.mu.Lock()
		idle := p.idle
		m.mu.Unlock()
		if idle {
			p.info.Error = "Stopped · idle. Call preview_start with the same name to restart it; no new approval is needed."
		}
	}
	p.mu.Unlock()
	m.notify(p.scope)
}

func (m *Manager) origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(u.Host, "\\%") {
		return "", problem("invalid_origin", "A preview needs an HTTP or HTTPS URL without credentials.")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", problem("invalid_origin", "A preview URL needs an HTTP or HTTPS host.")
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 || slices.Contains(m.options.BlockedPorts, n) {
		return "", problem("forbidden_origin", "That port is reserved or invalid for Browser Preview.")
	}
	port = strconv.Itoa(n)
	outHost := host
	if strings.Contains(host, ":") {
		outHost = "[" + host + "]"
	}
	if !(u.Scheme == "http" && port == "80") && !(u.Scheme == "https" && port == "443") {
		outHost = net.JoinHostPort(host, port)
	}
	return u.Scheme + "://" + outHost, nil
}

func (m *Manager) get(scope Scope, id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, problem("unavailable", "The Tandem server is stopping.")
	}
	if id != "" {
		if p := m.items[id]; p != nil && p.scope == scope && !p.retired {
			return p, nil
		}
		return nil, problem("preview_missing", "That preview does not belong to this session.")
	}
	var found *session
	for _, p := range m.items {
		if !p.retired && p.scope == scope && p.view("").State == "ready" {
			if found != nil {
				return nil, problem("preview_required", "Choose a preview ID from preview_list.")
			}
			found = p
		}
	}
	if found == nil {
		return nil, problem("preview_missing", "Start a preview or choose a preview ID from preview_list.")
	}
	return found, nil
}

func (m *Manager) Stop(scope Scope, id, client string) (Info, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return Info{}, err
	}
	p.mu.Lock()
	if p.viewLocked(client).Controller == "other" {
		p.mu.Unlock()
		return Info{}, problem("controlled", "Another client controls this preview.")
	}
	p.cancel()
	p.mu.Unlock()
	select {
	case <-p.done:
	case <-time.After(4 * time.Second):
	}
	return p.view(client), nil
}

func (m *Manager) Restart(scope Scope, id, client string) (any, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return nil, err
	}
	if _, err := m.Stop(scope, id, client); err != nil {
		return nil, err
	}
	select {
	case <-p.done:
		return m.RequestStart(scope, p.request, p.device)
	default:
		return nil, problem("stopping", "The previous preview is still stopping. Try again shortly.")
	}
}

func (m *Manager) Logs(scope Scope, id string) (any, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	proc := p.proc
	p.mu.Unlock()
	if proc == nil {
		return map[string]string{"logs": p.view("").Error}, nil
	}
	return map[string]string{"logs": proc.Logs()}, nil
}

func (m *Manager) Control(scope Scope, id, client string, take bool) (Info, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return Info{}, err
	}
	if client == "" {
		return Info{}, problem("permission", "Only a connected Tandem client can take control.")
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil || p.browser == nil || p.runtime.State == "screenshot-only" {
		return Info{}, problem("not_ready", "This preview cannot be controlled until an interactive browser is ready.")
	}
	if p.viewLocked(client).Controller == "other" {
		return Info{}, problem("controlled", "Another client controls this preview.")
	}
	if take {
		p.controller, p.controlUntil = client, time.Now().Add(controlTTL)
	} else {
		p.controller = ""
	}
	return p.viewLocked(client), nil
}

func (m *Manager) requestOrigin(scope Scope, p *session, origin, full string) (Approval, error) {
	m.mu.Lock()
	if m.closed || p.retired || p.ctx.Err() != nil {
		m.mu.Unlock()
		return Approval{}, problem("stopping", "The preview is stopping.")
	}
	for _, a := range m.pending {
		if a.scope == scope && a.previewID == p.info.ID && a.Kind == "origin" && originKey(a.Origin) == originKey(origin) && time.Now().Before(a.expires) {
			m.mu.Unlock()
			return *a, nil
		}
	}
	a := &Approval{ID: newID(), Kind: "origin", Description: "Allow this preview to load " + origin, Origin: origin, URL: displayLaunchURL(full),
		fullURL: full, scope: scope, SID: scope.SID, Branch: scope.Branch, previewID: p.info.ID, expires: time.Now().Add(approvalTTL), Project: m.project(scope),
		Loopback: loopbackURL(origin), wait: &approvalWait{done: make(chan struct{})}}
	err := m.rememberApproval(a)
	m.mu.Unlock()
	if err == nil {
		m.notify(scope)
	}
	return *a, err
}

func (m *Manager) GrantOrigin(scope Scope, id, raw string) (Info, error) {
	origin, err := m.origin(raw)
	if err != nil {
		return Info{}, err
	}
	p, err := m.get(scope, id)
	if err != nil {
		return Info{}, err
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	active, origins := p.browser, slices.Clone(p.origins)
	p.mu.Unlock()
	if active == nil || p.ctx.Err() != nil {
		return Info{}, problem("not_ready", "The preview browser is not ready.")
	}
	if containsOrigin(origins, origin) {
		return p.view(""), nil
	}
	if len(origins) >= 24 {
		return Info{}, problem("origin_limit", "The preview reached its origin limit.")
	}
	for _, o := range expandOrigin(origin) {
		if !slices.Contains(origins, o) {
			origins = append(origins, o)
		}
	}
	ctx, cancel := context.WithTimeout(p.ctx, browserTimeout)
	defer cancel()
	if _, err := active.call(ctx, "call", map[string]any{"action": "origins", "origins": origins}); err != nil {
		return Info{}, err
	}
	p.mu.Lock()
	if p.ctx.Err() == nil {
		p.origins = origins
	}
	p.mu.Unlock()
	return p.view(""), nil
}

func normalizeDevice(device any) any {
	if obj, ok := device.(map[string]any); ok {
		if preset, ok := obj["preset"].(string); ok && len(obj) == 1 {
			return preset
		}
	}
	return device
}

func browserMetadata(raw json.RawMessage) json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	meta := map[string]json.RawMessage{}
	for _, key := range []string{"url", "title", "viewport", "device", "tab", "tabs", "engine", "version", "source", "mode",
		"reason", "measuredViewport", "measuredDPR", "reset", "reloadErrors", "navigationError"} {
		if v := obj[key]; v != nil {
			meta[key] = v
		}
	}
	if len(meta) == 0 {
		return nil
	}
	redactBrowserLocations(meta)
	data, _ := json.Marshal(meta)
	return data
}

func openedRuntime(meta json.RawMessage) Status {
	var state struct{ Mode, Reason string }
	_ = json.Unmarshal(meta, &state)
	if state.Mode == "screenshot-only" {
		if state.Reason == "" {
			state.Reason = "Only standalone screenshots are available. Interactive browser verification is blocked."
		}
		return Status{State: "screenshot-only", Reason: state.Reason, Recovery: "Install or repair Chromium for interactive preview."}
	}
	return Status{State: "ready"}
}

// redactBrowserLocations keeps the live URLs whole: the agent supplied or
// caused them and needs them to navigate again. Only diagnostics are cleaned.
func redactBrowserLocations(value map[string]json.RawMessage) {
	var navigationError Error
	if json.Unmarshal(value["navigationError"], &navigationError) == nil {
		navigationError.Message = browserDiagnostic(navigationError.Message)
		value["navigationError"], _ = json.Marshal(navigationError)
	}
}

type Screenshot struct {
	Image   model.Image     `json:"image"`
	Browser json.RawMessage `json:"browser,omitempty"`
	Data    string          `json:"-"`
}

func (m *Manager) Call(scope Scope, id, action, client string, args map[string]any) (any, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return nil, err
	}
	p.op.Lock()
	defer p.op.Unlock()
	p.mu.Lock()
	p.lastUse = time.Now()
	active := p.browser
	controller := p.viewLocked(client).Controller
	origins := slices.Clone(p.origins)
	if controller == "you" {
		p.controlUntil = time.Now().Add(controlTTL)
	}
	p.mu.Unlock()
	if active == nil || p.ctx.Err() != nil {
		return nil, problem("not_ready", "The preview browser is not ready. Use preview_list for its state.")
	}
	if mutates(action) && (controller == "other" || (client != "" && controller != "you")) {
		return nil, problem("controlled", "Take control of the preview before interacting with it, or wait for the user to release it.")
	}
	if action == "navigate" || action == "new_tab" {
		if raw, _ := args["url"].(string); raw != "" {
			origin, err := m.origin(raw)
			if err != nil {
				return nil, err
			}
			if !containsOrigin(origins, origin) {
				if !m.grants.has(m.project(scope), "origin", originKey(origin), "") {
					// The caller waits for the answer after this returns and p.op is free.
					return m.requestOrigin(scope, p, origin, raw)
				}
				// GrantOrigin takes p.op itself.
				p.op.Unlock()
				_, err := m.GrantOrigin(scope, id, origin)
				p.op.Lock()
				if err != nil {
					return nil, err
				}
			}
		}
	}
	params := map[string]any{"action": action}
	for key, value := range args {
		if key != "action" && key != "origins" && key != "blockedPorts" {
			params[key] = value
		}
	}
	if device := params["device"]; device != nil {
		params["device"] = normalizeDevice(device)
	}
	ctx, cancel := context.WithTimeout(p.ctx, browserTimeout)
	defer cancel()
	raw, err := active.call(ctx, "call", params)
	if err != nil {
		return nil, err
	}
	if p.ctx.Err() != nil {
		return nil, problem("stopping", "The preview is stopping.")
	}
	if meta := browserMetadata(raw); meta != nil {
		p.mu.Lock()
		if p.ctx.Err() == nil {
			p.info.Browser = meta
			p.runtime = openedRuntime(meta)
			if mutates(action) {
				p.frame = nil
			}
		}
		p.mu.Unlock()
	}
	if action != "screenshot" {
		return redactedBrowserReply(raw), nil
	}
	return m.screenshot(scope, raw)
}

func redactedBrowserReply(raw json.RawMessage) json.RawMessage {
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return raw
	}
	redactBrowserLocations(value)
	result, _ := json.Marshal(value)
	return result
}

func (m *Manager) screenshot(scope Scope, raw json.RawMessage) (Screenshot, error) {
	var img struct{ Data, MimeType string }
	if err := json.Unmarshal(raw, &img); err != nil {
		return Screenshot{}, err
	}
	data, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil {
		return Screenshot{}, err
	}
	if m.options.SaveImage == nil {
		return Screenshot{}, problem("screenshot_store", "The chat screenshot store is unavailable.")
	}
	name := "Browser preview.png"
	switch img.MimeType {
	case "image/jpeg":
		name = "Browser preview.jpg"
	case "image/webp":
		name = "Browser preview.webp"
	}
	ref, err := m.options.SaveImage(scope.Chat, name, img.MimeType, data)
	return Screenshot{Image: ref, Browser: browserMetadata(raw), Data: img.Data}, err
}

// Frame shares a recent bounded capture between viewers. Returning nil lets the caller skip
// an update when an agent action or another viewer is using the browser.
func (m *Manager) Frame(scope Scope, id, client string) (json.RawMessage, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.watchAt = time.Now()
	active, frame, age := p.browser, p.frame, time.Since(p.frameAt)
	viewable := p.runtime.State != "screenshot-only" && p.ctx.Err() == nil
	if p.viewLocked(client).Controller == "you" {
		p.controlUntil = time.Now().Add(controlTTL)
	}
	p.mu.Unlock()
	if active == nil || !viewable {
		return nil, nil
	}
	if len(frame) != 0 && age < minFrameInterval {
		return frame, nil
	}
	if !p.op.TryLock() {
		return frame, nil
	}
	defer p.op.Unlock()
	p.mu.Lock()
	frame, age = p.frame, time.Since(p.frameAt)
	p.mu.Unlock()
	if len(frame) != 0 && age < minFrameInterval {
		return frame, nil
	}
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	raw, err := active.call(ctx, "frame", nil)
	if err != nil {
		return nil, err
	}
	raw = redactedBrowserReply(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return nil, nil
	}
	p.frame, p.frameAt = raw, time.Now()
	return raw, nil
}

func (m *Manager) reap() {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case now := <-t.C:
			var expired []Scope
			m.mu.Lock()
			for id, a := range m.pending {
				if now.After(a.expires) {
					delete(m.pending, id)
					a.resolve(nil, problem("approval_expired", "The preview approval expired before the user answered."))
					expired = append(expired, a.scope)
				}
			}
			check := make([]*session, 0, len(m.items))
			for _, p := range m.items {
				if !p.retired {
					check = append(check, p)
				}
			}
			m.mu.Unlock()
			for _, scope := range expired {
				m.notify(scope)
			}
			m.stopIdle(check)
			for _, p := range check {
				if m.options.Check != nil && !m.options.Check(p.scope) {
					m.mu.Lock()
					if m.items[p.info.ID] == p && !p.retired {
						p.retired = true
						p.cancel()
					}
					m.mu.Unlock()
				}
			}
			m.mu.Lock()
			m.pruneLocked(maxPreviewHistory)
			m.mu.Unlock()
		case <-m.shutdown:
			return
		}
	}
}

// CancelChat revokes approval and cancels all previews owned by a chat.
// It schedules cleanup and does not wait for a process or browser.
func (m *Manager) CancelChat(chat string) {
	m.cancelWhere(func(s Scope) bool { return chat == s.Chat })
}

// CancelKind is used before stopping or replacing the agent's execution environment.
func (m *Manager) CancelKind(kind model.AgentKind) {
	m.cancelWhere(func(s Scope) bool { return kind == s.Kind })
}

func (m *Manager) CancelWorker(chat, branch, sid string) {
	m.cancelWhere(func(s Scope) bool { return chat == s.Chat && branch == s.Branch && sid == s.SID })
}

func (m *Manager) cancelWhere(match func(Scope) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	for id, approval := range m.pending {
		if match(approval.scope) {
			delete(m.pending, id)
			approval.resolve(nil, problem("preview_unavailable", "This session can no longer start or use a preview."))
		}
	}
	for _, p := range m.items {
		if match(p.scope) {
			p.retired = true
			p.cancel()
		}
	}
}

// Keep completed previews as bounded history. Retired previews are removed
// only after cleanup has finished, so Close can find every remaining process.
func (m *Manager) pruneLocked(limit int) {
	completed := make([]*session, 0)
	for id, p := range m.items {
		select {
		case <-p.done:
			if p.retired {
				delete(m.items, id)
			} else {
				completed = append(completed, p)
			}
		default:
		}
	}
	excess := len(m.items) - limit
	if excess <= 0 {
		return
	}
	slices.SortFunc(completed, func(a, b *session) int { return a.created.Compare(b.created) })
	for _, p := range completed[:min(excess, len(completed))] {
		delete(m.items, p.info.ID)
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.shutdown)
	if m.installCancel != nil {
		m.installCancel()
	}
	installDone := m.installDone
	for _, p := range m.items {
		p.cancel()
	}
	all := m.items
	m.items = nil
	m.mu.Unlock()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for _, p := range all {
		select {
		case <-p.done:
		case <-timer.C:
			return
		}
	}
	if installDone != nil {
		select {
		case <-installDone:
		case <-timer.C:
		}
	}
}

func pinKey(scope Scope, name string) string {
	return scope.Chat + "\x00" + scope.Branch + "\x00" + scope.SID + "\x00" + name
}

func (m *Manager) idleTimeout() time.Duration {
	switch d := m.options.IdleTimeout; {
	case d < 0:
		return 0
	case d == 0:
		return defaultIdle
	default:
		return d
	}
}

// idleLeft is the time before the lease runs out, or zero when idle stops are off.
func (p *session) idleLeft() time.Duration {
	if p.manager == nil {
		return 0
	}
	timeout := p.manager.idleTimeout()
	if timeout == 0 {
		return 0
	}
	since := p.lastUse
	if p.watchAt.After(since) {
		since = p.watchAt
	}
	return max(timeout-time.Since(since), time.Second)
}

// stopIdle ends previews whose lease ran out: nobody is in a turn, watching,
// controlling or calling tools, and the preview is not pinned.
func (m *Manager) stopIdle(list []*session) {
	timeout := m.idleTimeout()
	if timeout == 0 {
		return
	}
	for _, p := range list {
		busy := m.options.Busy != nil && m.options.Busy(p.scope)
		p.mu.Lock()
		if busy {
			p.lastUse = time.Now()
		}
		since := p.lastUse
		if p.watchAt.After(since) {
			since = p.watchAt
		}
		inUse := p.pinned || p.ctx.Err() != nil || p.info.State != "ready" ||
			(p.controller != "" && time.Now().Before(p.controlUntil)) || time.Since(since) < timeout
		p.mu.Unlock()
		if inUse {
			continue
		}
		m.mu.Lock()
		if !p.retired {
			p.idle = true
			p.cancel()
		}
		m.mu.Unlock()
	}
}

// Keep pins a preview so it never idles out, or releases the pin.
func (m *Manager) Keep(scope Scope, id string, keep bool) (Info, error) {
	p, err := m.get(scope, id)
	if err != nil {
		return Info{}, err
	}
	p.mu.Lock()
	p.pinned = keep
	p.lastUse = time.Now()
	name := p.info.Name
	p.mu.Unlock()
	m.mu.Lock()
	if keep {
		m.pins[pinKey(scope, name)] = true
	} else {
		delete(m.pins, pinKey(scope, name))
	}
	m.mu.Unlock()
	return p.view(""), nil
}

// Summary is what clients are pushed when approvals or previews of a chat change.
type Summary struct {
	Chat      string     `json:"chat"`
	Approvals []Approval `json:"approvals"`
	Previews  []Info     `json:"previews"`
}

// Summary lists every pending approval and live preview of a chat, subagents included.
func (m *Manager) Summary(chat string) Summary {
	out := Summary{Chat: chat, Approvals: []Approval{}, Previews: []Info{}}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.pending {
		if a.scope.Chat == chat && now.Before(a.expires) {
			out.Approvals = append(out.Approvals, *a)
		}
	}
	for _, p := range m.items {
		if p.scope.Chat != chat || p.retired {
			continue
		}
		info := p.view("")
		if info.State == "stopped" && info.Error == "" || info.State == "failed" {
			continue
		}
		out.Previews = append(out.Previews, info)
	}
	slices.SortFunc(out.Approvals, func(a, b Approval) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(out.Previews, func(a, b Info) int { return strings.Compare(a.ID, b.ID) })
	return out
}
