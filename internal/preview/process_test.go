package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPreviewReadinessHostPolicy(t *testing.T) {
	private := netip.MustParseAddr("10.2.3.4")
	public := netip.MustParseAddr("::ffff:93.184.216.34")
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || host != "app.example" {
			t.Fatalf("unexpected lookup %s %s", network, host)
		}
		return []netip.Addr{private, public, netip.MustParseAddr("169.254.169.254"), netip.IPv6Loopback()}, nil
	}
	got, err := previewHostAddresses(context.Background(), "APP.example.", lookup)
	if err != nil || !slices.Equal(got, []netip.Addr{public}) {
		t.Fatalf("public addresses: %v, %v", got, err)
	}
	got, err = previewHostAddresses(context.Background(), "APP.LOCALHOST.", lookup)
	if err != nil || len(got) != 2 || !got[0].IsLoopback() || !got[1].IsLoopback() {
		t.Fatalf("local development addresses: %v, %v", got, err)
	}
}

func TestPreviewWindowsBatchShims(t *testing.T) {
	interpreter, npm := `C:\Windows\System32\cmd.exe`, `C:\Program Files\nodejs\npm.cmd`
	line, err := previewBatchCommandLine(interpreter, npm, []string{"run", "dev", "--", "--port", "5173"})
	want := `"C:\Windows\System32\cmd.exe" /d /v:off /s /c ""C:\Program Files\nodejs\npm.cmd" "run" "dev" "--" "--port" "5173""`
	if err != nil || line != want {
		t.Fatalf("batch command line = %q, %v", line, err)
	}
	for _, arg := range []string{`%VARIABLE%`, `x!y`, `x"&y`, `x|y`, "next\ncommand"} {
		if _, err := previewBatchCommandLine(interpreter, npm, []string{arg}); err == nil {
			t.Fatalf("accepted ambiguous batch argument %q", arg)
		}
	}
}

func TestPreviewProcessFixture(t *testing.T) {
	if os.Getenv("TANDEM_PREVIEW_TEST_CHILD") != "1" {
		return
	}
	if os.Getenv("TANDEM_PREVIEW_TEST_MODE") == "fail" {
		fmt.Fprintln(os.Stderr, "server configuration error")
		os.Exit(2)
	}
	fmt.Fprintln(os.Stdout, "confirm redaction: "+os.Getenv("TANDEM_PREVIEW_TEST_TOKEN"))
	ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		t.Fatal(err)
	}
	err = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Fatal(err)
}

func fixtureLaunchConfig(t *testing.T, port int, autoPort bool) LaunchConfig {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return LaunchConfig{
		Name: "fixture", Workspace: dir, Cwd: dir, Executable: executable,
		Args: []string{"-test.run=^TestPreviewProcessFixture$"},
		Env: map[string]string{
			"TANDEM_PREVIEW_TEST_CHILD": "1", "TANDEM_PREVIEW_TEST_TOKEN": "sensitive-fixture-value",
		},
		Port: port, AutoPort: &autoPort, URL: "http://127.0.0.1:" + strconv.Itoa(port),
	}
}

func TestPreviewProcessMovesOccupiedPort(t *testing.T) {
	occupied := localPreviewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer occupied.Close()
	port := occupied.Listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cfg := fixtureLaunchConfig(t, port, false)
	if _, err := StartProcess(ctx, cfg, nil, nil); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("fixed port = %v", err)
	}
	*cfg.AutoPort = true
	process, err := StartProcess(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Stop()
	if process.URL() == occupied.URL {
		t.Fatal("preview used someone else's already-listening server")
	}
	if err := process.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if output := process.Logs(); !strings.Contains(output, "confirm redaction: [redacted]") || strings.Contains(output, "sensitive-fixture-value") {
		t.Fatalf("logs = %q", output)
	}
	if err := process.Stop(); err != nil || process.Err() != nil {
		t.Fatalf("stop = %v, exit = %v", err, process.Err())
	}
	if res, err := http.Get(occupied.URL); err != nil {
		t.Fatalf("stopping the preview affected the existing server: %v", err)
	} else {
		res.Body.Close()
	}
}

func TestPreviewProcessAttachmentStopsOnlyTheAttachment(t *testing.T) {
	other := localPreviewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer other.Close()
	redirect := localPreviewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	cfg, err := ResolveLaunch(t.TempDir(), LaunchRequest{URL: redirect.URL})
	if err != nil {
		t.Fatal(err)
	}
	process, err := StartProcess(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !process.Attached() {
		t.Fatal("the existing server must be classified as attached")
	}
	if err := process.WaitReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := process.Stop(); err != nil {
		t.Fatal(err)
	}
	if res, err := http.Get(redirect.URL); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("redirect server after attach/stop: %v, %v", res, err)
	} else {
		res.Body.Close()
	}
}

func TestPreviewProcessReportsEarlyExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	p := &Process{}
	port, err := p.freePort(ctx)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		// The fixture exits before trying to listen. This still exercises
		// process cleanup and diagnostic output inside a network sandbox.
		port = 65439
	} else if err != nil {
		t.Fatal(err)
	}
	cfg := fixtureLaunchConfig(t, port, false)
	cfg.Env["TANDEM_PREVIEW_TEST_MODE"] = "fail"
	process, err := StartProcess(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Stop()
	if err := process.WaitReady(ctx); err == nil || !strings.Contains(err.Error(), "exited") || !strings.Contains(process.Logs(), "server configuration error") {
		t.Fatalf("ready = %v, logs = %s", err, process.Logs())
	}
}

func localPreviewTestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skip("this environment forbids opening loopback listeners")
	}
	if err != nil {
		t.Fatal(err)
	}
	s := &httptest.Server{Listener: ln, Config: &http.Server{Handler: handler}}
	s.Start()
	return s
}

func TestPreviewPortArgsRewritesMatchingOptions(t *testing.T) {
	old := []string{"dev", "--", "--port", "3000", "-p=3000", "--port=4000"}
	out, found := replacePortArgs(old, 3000, 3123)
	if !found || strings.Join(out, " ") != "dev -- --port 3123 -p=3123 --port=4000" || old[3] != "3000" {
		t.Fatalf("port options = %v, found %v, original %v", out, found, old)
	}
}
