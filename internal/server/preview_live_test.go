package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/jpeg"
	pngimage "image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"ai-whiteboard/internal/chats"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/preview"
)

const livePreviewHTML = `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Preview fixture</title><h1>Preview fixture</h1><label>Name <input></label>
<button id="submit">Submit</button><button id="touch">Touch check</button><output></output>
<script>
  document.querySelector('h1').dataset.device = [innerWidth, innerHeight, devicePixelRatio, navigator.maxTouchPoints].join(',');
  const output = document.querySelector('output');
  document.querySelector('#submit').onclick = () => {
    output.textContent = 'Hello ' + document.querySelector('input').value;
  };
  document.querySelector('#touch').addEventListener('touchstart', () => {
    output.dataset.tapped = 'true';
    console.error('fixture browser error');
    fetch('/missing').finally(() => { output.dataset.requestComplete = 'true'; });
    throw new Error('fixture page exception');
  });
</script>`

// TestBrowserPreviewLive uses the real shipped worker protocol and browser, while
// requests to Tandem go through the same guarded client handler as the app.
// Run with AIWB_TEST_BROWSER=1 on a host with Playwright and a supported browser.
func TestBrowserPreviewLive(t *testing.T) {
	if os.Getenv("AIWB_TEST_BROWSER") != "1" {
		t.Skip("set AIWB_TEST_BROWSER=1 to run the browser acceptance fixture")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("the sandbox restricts loopback fixture binding: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, livePreviewHTML)
	})
	fixture := &http.Server{Handler: mux}
	go func() { _ = fixture.Serve(listener) }()
	t.Cleanup(func() { _ = fixture.Close() })

	workerDir := os.Getenv("AIWB_PREVIEW_WORKER_DIR")
	if workerDir == "" {
		workerDir, err = filepath.Abs("../../packages/preview-worker")
		if err != nil {
			t.Fatal(err)
		}
	}
	e := newRawEnv(t, withClients)
	chat, err := e.a.Chats.CreateChat(chats.NewChat{Agent: model.Claude, Cwd: e.a.Chats.DefaultCwd})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Preview = preview.New(preview.Options{
		WorkerDir: workerDir, BlockedPorts: []int{4748, 6006}, Check: e.s.PreviewScopeActive,
		SaveImage: e.a.Chats.SavePreviewImage,
	})
	t.Cleanup(e.s.Preview.Close)
	handler := e.s.ClientHandler()
	base := "/api/chats/" + chat.ID + "/preview"
	postAs := func(client, action string, args map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		if args == nil {
			args = map[string]any{}
		}
		args["action"] = action
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return clientDoAs(handler, client, http.MethodPost, base, testHost, testSecret, string(body))
	}
	start := postAs(clientID, "start", map[string]any{"url": "http://" + listener.Addr().String(), "device": "phone"})
	wantReply(t, start, "request preview start", http.StatusAccepted, "")
	approval := decode[struct{ State, ApprovalID string }](t, start.Body.String())
	if approval.State != "approval_required" || approval.ApprovalID == "" {
		t.Fatalf("missing approval: %v", approval)
	}
	approved := postAs(clientID, "approve", map[string]any{"approvalId": approval.ApprovalID})
	wantReply(t, approved, "approve preview start", http.StatusOK, "")
	started := decode[preview.Info](t, approved.Body.String())
	if started.ID == "" || !started.Attached {
		t.Fatalf("expected an attached preview, got %+v", started)
	}
	waitForLivePreview(t, handler, base, started.ID)
	post := func(action string, args map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		if args == nil {
			args = map[string]any{}
		}
		args["previewId"] = started.ID
		w := postAs(clientID, action, args)
		wantReply(t, w, action, http.StatusOK, "")
		return w
	}
	post("take", nil)
	other := postAs(cid("preview-guest"), "click", map[string]any{"previewId": started.ID, "selector": "#submit"})
	wantReply(t, other, "other client cannot click while preview is controlled", http.StatusConflict, "")
	device := post("dom", map[string]any{"selector": "h1"}).Body.String()
	if !regexp.MustCompile(`375,812,3,[1-9]`).MatchString(device) {
		t.Fatalf("unexpected actual viewport, DPR, and touch: %s", device)
	}
	snapshot := decode[struct{ Snapshot string }](t, post("snapshot", nil).Body.String()).Snapshot
	ref := func(role, name string) string {
		t.Helper()
		m := regexp.MustCompile(role + ` "` + name + `" \[ref=([\w-]+)\]`).FindStringSubmatch(snapshot)
		if len(m) != 2 {
			t.Fatalf("could not find %s %q in snapshot:\n%s", role, name, snapshot)
		}
		return m[1]
	}
	post("type", map[string]any{"ref": ref("textbox", "Name"), "text": "Tandem"})
	post("click", map[string]any{"ref": ref("button", "Submit")})
	result := decode[struct{ Text string }](t, post("dom", map[string]any{"selector": "output"}).Body.String())
	if result.Text != "Hello Tandem" {
		t.Fatalf("form result: %q", result.Text)
	}
	post("tap", map[string]any{"ref": ref("button", "Touch check")})
	post("wait", map[string]any{"selector": `output[data-tapped="true"][data-request-complete="true"]`})
	console := post("console", nil).Body.String()
	browserErrors := post("errors", nil).Body.String()
	if !strings.Contains(console, "fixture browser error") || !strings.Contains(browserErrors, "fixture page exception") || !strings.Contains(browserErrors, `"status":404`) {
		t.Fatalf("missing browser diagnostics, console=%s errors=%s", console, browserErrors)
	}
	shot := decode[preview.Screenshot](t, post("screenshot", map[string]any{"scale": "device"}).Body.String())
	if shot.Image.ID == "" {
		t.Fatal("screenshot has no stored image")
	}
	frame := clientDoAs(handler, clientID, http.MethodGet, base+"/frame?previewId="+started.ID, testHost, testSecret, "")
	wantReply(t, frame, "live preview frame", http.StatusOK, "")
	raster := decode[struct{ Data, MimeType string }](t, frame.Body.String())
	frameData, err := base64.StdEncoding.DecodeString(raster.Data)
	if err != nil || raster.MimeType != "image/jpeg" {
		t.Fatalf("invalid frame, MIME type=%q error=%v", raster.MimeType, err)
	}
	if size, err := jpeg.DecodeConfig(bytes.NewReader(frameData)); err != nil || size.Width != 375 || size.Height != 812 {
		t.Fatalf("invalid frame dimensions: %+v, %v", size, err)
	}
	post("release", nil)
	post("stop", nil)
	image := clientDo(handler, http.MethodGet, "/api/chats/"+chat.ID+"/images/"+shot.Image.ID, testHost, testSecret)
	wantReply(t, image, "fetch stored screenshot after stop", http.StatusOK, "")
	if size, err := pngimage.DecodeConfig(image.Body); err != nil || size.Width != 1125 || size.Height != 2436 {
		t.Fatalf("invalid screenshot dimensions: %+v, %v", size, err)
	}
}

func waitForLivePreview(t *testing.T, handler http.Handler, path, id string) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		w := clientDoAs(handler, clientID, http.MethodGet, path, testHost, testSecret, "")
		wantReply(t, w, "preview inventory", http.StatusOK, "")
		list := decode[preview.Overview](t, w.Body.String())
		for _, info := range list.Previews {
			if info.ID != id {
				continue
			}
			switch info.State {
			case "ready":
				if list.Runtime.State != "ready" {
					t.Fatalf("interactive browser is required: %+v", list.Runtime)
				}
				return
			case "failed", "stopped":
				t.Fatalf("preview %s: %s", info.State, info.Error)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("preview did not become ready")
}
