package preview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPreviewWorkerFixture(t *testing.T) {
	switch os.Getenv("TANDEM_PREVIEW_WORKER_FIXTURE") {
	case "blocked":
		time.Sleep(time.Minute)
	case "broken":
		fmt.Fprintln(os.Stderr, "Chromium sandbox could not start with https://localhost:3000/?token=private-sample")
		os.Exit(2)
	}
}

func fixtureWorker(t *testing.T, mode string) *worker {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestPreviewWorkerFixture$")
	cmd.Env = append(workerEnvironment(), "TANDEM_PREVIEW_WORKER_FIXTURE="+mode)
	w, err := startWorker(cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	return w
}

func TestPreviewWorkerCallTimeoutUnblocksPipeWrite(t *testing.T) {
	w := fixtureWorker(t, "blocked")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := w.call(ctx, "call", map[string]any{"text": strings.Repeat("a", 120<<10)})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unresponsive browser worker returned %v", err)
	}
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceling browser call left its worker running")
	}
}

func TestPreviewWorkerReportsSanitizedStderr(t *testing.T) {
	w := fixtureWorker(t, "broken")
	select {
	case <-w.done:
	case <-time.After(2 * time.Second):
		t.Fatal("broken worker did not close")
	}
	err := w.exited()
	if ErrorCode(err) != "browser_exited" || !strings.Contains(err.Error(), "Chromium sandbox could not start") ||
		strings.Contains(err.Error(), "private-sample") {
		t.Fatalf("worker failure = %v", err)
	}
}
