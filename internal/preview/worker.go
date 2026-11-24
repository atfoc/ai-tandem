package preview

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/headless"
)

const (
	workerFile       = "worker.mjs"
	workerShutdown   = 1500 * time.Millisecond
	maxWorkerRequest = 256 << 10
)

type workerReply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

type worker struct {
	cmd       *exec.Cmd
	in        io.WriteCloser
	replies   chan workerReply
	done      chan struct{}
	sequence  int
	closeOnce sync.Once
	stderr    processLog
	exitErr   error // stored before done closes
}

func bundleDir(explicit string) (string, error) {
	var dirs []string
	if explicit != "" {
		dirs = []string{explicit}
	} else if path, err := os.Executable(); err == nil {
		path, _ = filepath.Abs(path)
		dir := filepath.Dir(path)
		dirs = []string{filepath.Join(dir, "preview-worker"), filepath.Join(dir, "resources", "preview-worker"), filepath.Join(dir, "..", "Resources", "preview-worker")}
	}
	for _, dir := range dirs {
		if fi, err := os.Stat(filepath.Join(dir, workerFile)); err == nil && fi.Mode().IsRegular() {
			return filepath.Abs(dir)
		}
	}
	return "", problem("worker_missing", "Browser Preview worker was not found on the Tandem server. Install a build with Preview or set AIWB_PREVIEW_WORKER_DIR to the worker bundle.")
}

func workerCommand(dir, node string) (*exec.Cmd, error) {
	rt, err := headless.FindRuntime(node)
	if err != nil {
		return nil, problem("runtime_missing", "Browser Preview needs a supported Node runtime on the Tandem server. %s", err)
	}
	cmd := exec.Command(rt.Path, filepath.Join(dir, workerFile))
	cmd.Dir = dir
	cmd.Env = workerEnvironment()
	if rt.Electron {
		cmd.Env = append(cmd.Env, "ELECTRON_RUN_AS_NODE=1")
	}
	return cmd, nil
}

// The worker needs OS paths and browser discovery settings. Session credentials belong to the
// dev server's execution environment and never need to be inherited by the browser.
func workerEnvironment() []string {
	keys := []string{"PATH", "HOME", "USERPROFILE", "SystemRoot", "CommonProgramFiles", "ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA", "APPDATA", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "TMPDIR", "TMP", "TEMP", "LANG", "LC_ALL", "PLAYWRIGHT_BROWSERS_PATH"}
	var env []string
	for _, key := range keys {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return env
}

func startWorker(cmd *exec.Cmd, cleanup func()) (*worker, error) {
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	w := &worker{cmd: cmd, in: in, replies: make(chan workerReply, 1), done: make(chan struct{})}
	cmd.Stderr = &w.stderr
	if err := agent.StartGroup(cmd); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	go func() {
		defer close(w.done)
		s := bufio.NewScanner(out)
		s.Buffer(make([]byte, 64<<10), 24<<20)
		for s.Scan() {
			var reply workerReply
			if json.Unmarshal(s.Bytes(), &reply) != nil || reply.ID == 0 {
				w.exitErr = errors.New("the worker returned invalid JSON")
				break
			}
			select {
			case w.replies <- reply:
			default:
				w.stop()
			}
		}
		w.exitErr = errors.Join(w.exitErr, s.Err())
		_ = out.Close()
		w.stop()
		w.exitErr = errors.Join(w.exitErr, cmd.Wait())
		agent.EndTree(cmd, time.Second)
		agent.Exited(cmd)
		if cleanup != nil {
			cleanup()
		}
	}()
	return w, nil
}

func (w *worker) probe(ctx context.Context, kind, value string) (string, error) {
	raw, err := w.call(ctx, "probe", map[string]any{"kind": kind, "value": value})
	if err != nil {
		return "", err
	}
	var result struct{ Value string }
	if err := json.Unmarshal(raw, &result); err != nil || result.Value == "" {
		return "", errors.New("the preview worker returned an invalid probe result")
	}
	return result.Value, nil
}

// The preview serializes calls to its worker. When a timed-out request may still be running,
// discard the worker so a late response can never become the result of a different call.
func (w *worker) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.sequence++
	id := w.sequence
	request, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if len(request) > maxWorkerRequest {
		return nil, problem("invalid_request", "The browser request is too large.")
	}
	written := make(chan error, 1)
	go func() {
		_, err := w.in.Write(append(request, '\n'))
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			w.stop()
			return nil, w.exited()
		}
	case <-ctx.Done():
		w.stop()
		return nil, fmt.Errorf("send browser %s: %w", method, ctx.Err())
	case <-w.done:
		return nil, w.exited()
	}
	select {
	case reply := <-w.replies:
		if err := ctx.Err(); err != nil {
			w.stop()
			return nil, err
		}
		if reply.ID != id {
			w.stop()
			return nil, errors.New("the Browser Preview worker returned an unexpected response")
		}
		if reply.Error != nil {
			reply.Error.Message = browserDiagnostic(reply.Error.Message)
			return nil, reply.Error
		}
		return reply.Result, nil
	case <-w.done:
		return nil, w.exited()
	case <-ctx.Done():
		w.stop()
		return nil, fmt.Errorf("browser %s: %w", method, ctx.Err())
	}
}

func (w *worker) exited() error {
	reason := browserDiagnostic(w.stderr.String())
	if reason == "" {
		select {
		case <-w.done:
			if w.exitErr != nil {
				reason = browserDiagnostic(w.exitErr.Error())
			}
		default:
		}
	}
	if reason == "" {
		return problem("browser_exited", "The Browser Preview worker exited. Restart the preview.")
	}
	return problem("browser_exited", "The Browser Preview worker exited: %s", reason)
}

var diagnosticURL = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)

func browserDiagnostic(message string) string {
	message = diagnosticURL.ReplaceAllStringFunc(message, func(raw string) string {
		safe := displayLaunchURL(raw)
		if safe == "" {
			return "[redacted URL]"
		}
		return safe
	})
	const limit = 2000
	if len(message) > limit {
		message = message[len(message)-limit:]
	}
	return strings.TrimSpace(strings.ToValidUTF8(message, "\uFFFD"))
}

func (w *worker) stop() {
	w.closeOnce.Do(func() {
		_ = w.in.Close()
		go func() {
			t := time.NewTimer(workerShutdown)
			defer t.Stop()
			select {
			case <-w.done:
			case <-t.C:
				agent.Adopt(w.cmd)
				if !agent.SignalGroup(w.cmd, syscall.SIGKILL) {
					_ = w.cmd.Process.Kill()
				}
				agent.SignalAdopted(w.cmd, syscall.SIGKILL)
			}
		}()
	})
}

func (w *worker) close() {
	w.stop()
	select {
	case <-w.done:
	case <-time.After(8 * time.Second):
	}
}

func platformBrowserName() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
