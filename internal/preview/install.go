package preview

import (
	"context"
	"os"
	"syscall"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

func (m *Manager) Install(scope Scope) (Status, error) {
	if model.IsAlias(scope.Kind) {
		return Status{}, problem("account_browser", "Start a preview to prepare the account's sandboxed Chromium container.")
	}
	dir, err := bundleDir(m.options.WorkerDir)
	if err != nil {
		return Status{}, err
	}
	cmd, err := workerCommand(dir, m.options.Node)
	if err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Status{}, problem("unavailable", "The Tandem server is stopping.")
	}
	if m.installCancel != nil {
		return m.installStatus, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	cmd.Args = append(cmd.Args, "install")
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "NODE_EXTRA_CA_CERTS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	var log processLog
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.WaitDelay = time.Second
	if err := agent.StartGroup(cmd); err != nil {
		cancel()
		return Status{}, err
	}
	m.installCancel = cancel
	finished := make(chan struct{})
	m.installDone = finished
	m.installStatus = Status{State: "installing", Reason: "Installing Chromium on the Tandem server."}
	go func() {
		defer close(finished)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		status := Status{State: "configured", Reason: "Managed Chromium installed. Start a preview to use it."}
		select {
		case err := <-done:
			if err != nil {
				reason := browserDiagnostic(log.String())
				if reason == "" {
					reason = err.Error()
				}
				status = Status{State: "unavailable", Reason: "Chromium installation failed: " + reason, Recovery: "Check the server’s network access, retry installation, or use a compatible installed browser."}
			}
		case <-ctx.Done():
			agent.Adopt(cmd)
			if !agent.SignalGroup(cmd, syscall.SIGKILL) {
				_ = cmd.Process.Kill()
			}
			agent.SignalAdopted(cmd, syscall.SIGKILL)
			<-done
			status = Status{State: "unavailable", Reason: "Chromium installation timed out or the Tandem server stopped."}
		}
		agent.EndTree(cmd, time.Second)
		agent.Exited(cmd)
		cancel()
		m.mu.Lock()
		m.installStatus, m.installCancel, m.installDone = status, nil, nil
		m.mu.Unlock()
	}()
	return m.installStatus, nil
}
