package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"ai-whiteboard/internal/model"
)

func TestPreviewFailedHistoryCannotBlockNewPreviews(t *testing.T) {
	m := New(Options{WorkerDir: t.TempDir()})
	t.Cleanup(m.Close)
	scope := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	for i := range maxPreviewHistory + 8 {
		value, err := m.RequestStart(scope, LaunchRequest{Name: fmt.Sprintf("broken-%02d", i), URL: "http://127.0.0.1:3456"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		info, err := m.Approve(scope, value.(Approval).ID, true)
		if err != nil {
			t.Fatalf("preview %d: %v", i, err)
		}
		work, err := m.get(scope, info.(Info).ID)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-work.done:
		case <-time.After(time.Second):
			t.Fatal("missing worker did not fail promptly")
		}
	}
	history := m.Overview(scope, "", nil).Previews
	if len(history) > maxPreviewHistory || history[0].Name == "broken-00" {
		t.Fatalf("failed preview history was not bounded: %d entries", len(history))
	}
}

func TestPreviewApprovalBelongsToScopeAndLaunchFingerprint(t *testing.T) {
	m := New(Options{})
	t.Cleanup(m.Close)
	before := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	after := before
	after.Branch = "fork"
	writeLaunchFixture(t, before.Workspace, `{"configurations":[{"name":"web","runtimeExecutable":"npm","runtimeArgs":["run","dev"]}]}`)
	request, err := m.RequestStart(before, LaunchRequest{Name: "web"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := request.(Approval).ID
	if _, err := m.Approve(after, id, true); ErrorCode(err) != "approval_missing" {
		t.Fatalf("another branch approved this launch: %v", err)
	}
	writeLaunchFixture(t, before.Workspace, `{"configurations":[{"name":"web","runtimeExecutable":"npm","runtimeArgs":["run","preview"]}]}`)
	if _, err := m.Approve(before, id, true); ErrorCode(err) != "launch_changed" {
		t.Fatalf("launch command changed after request: %v", err)
	}
	request, err = m.RequestStart(before, LaunchRequest{Name: "web"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.CancelChat(before.Chat)
	if _, err := m.Approve(before, request.(Approval).ID, true); ErrorCode(err) != "approval_missing" {
		t.Fatalf("chat cancellation left a valid approval: %v", err)
	}
}

func TestPreviewScopeCheckCanCallBackIntoManager(t *testing.T) {
	var m *Manager
	var checking atomic.Bool
	m = New(Options{Check: func(Scope) bool {
		if checking.Load() {
			m.Runtime()
		}
		return true
	}})
	checking.Store(true)
	t.Cleanup(m.Close)
	scope := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	done := make(chan error, 1)
	go func() {
		value, err := m.RequestStart(scope, LaunchRequest{URL: "http://127.0.0.1:3456"}, nil)
		if err == nil {
			_, err = m.Approve(scope, value.(Approval).ID, true)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Error("scope check blocked on Manager's lock")
	}
}

func TestPreviewScopeCancellationKeepsCleanupTracked(t *testing.T) {
	m := New(Options{})
	t.Cleanup(m.Close)
	scope := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	ctx, cancel := context.WithCancel(context.Background())
	p := &session{scope: scope, ctx: ctx, cancel: cancel, done: make(chan struct{}), info: Info{ID: "active", State: "ready"}}
	m.items[p.info.ID] = p
	var done bool
	t.Cleanup(func() {
		if !done {
			close(p.done)
		}
	})
	m.CancelKind(scope.Kind)
	if ctx.Err() == nil {
		t.Fatal("account cancellation left its preview running")
	}
	if _, err := m.get(scope, p.info.ID); ErrorCode(err) != "preview_missing" {
		t.Fatalf("retired preview remains available: %v", err)
	}
	m.mu.Lock()
	m.pruneLocked(maxPreviewHistory)
	kept := len(m.items)
	m.mu.Unlock()
	if kept != 1 {
		t.Fatal("canceled preview disappeared before cleanup was complete")
	}
	close(p.done)
	done = true
	m.mu.Lock()
	m.pruneLocked(maxPreviewHistory)
	kept = len(m.items)
	m.mu.Unlock()
	if kept != 0 {
		t.Fatal("completed and retired preview remains tracked")
	}
}

func TestPreviewModeAndFrameMetadata(t *testing.T) {
	raw := json.RawMessage(`{"url":"http://localhost:3456/?code=session-secret#auth-fragment","tabs":[{"id":"2","title":"Welcome","url":"http://localhost:3456/?code=tab-secret"}],"mode":"screenshot-only","reason":"Fallback","measuredViewport":{"width":375,"height":812},"measuredDPR":1,"viewport":{"width":375,"height":812},"data":"AAAA","mimeType":"image/jpeg"}`)
	meta := browserMetadata(raw)
	if state := openedRuntime(meta); state.State != "screenshot-only" || state.Reason != "Fallback" {
		t.Fatalf("fallback runtime = %+v", state)
	}
	var frame struct {
		Data, MimeType, URL string
		Viewport            struct{ Width, Height int }
		Tabs                []struct{ URL string }
	}
	if err := json.Unmarshal(redactedBrowserReply(raw), &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Data != "AAAA" || frame.MimeType != "image/jpeg" || frame.Viewport.Width != 375 || frame.Viewport.Height != 812 {
		t.Fatalf("frame metadata = %+v", frame)
	}
	if frame.URL != "http://localhost:3456/?code=session-secret#auth-fragment" ||
		len(frame.Tabs) != 1 || frame.Tabs[0].URL != "http://localhost:3456/?code=tab-secret" {
		t.Fatalf("live browser URL was not kept in full: %+v", frame)
	}
}

func TestPreviewLoopbackNamesAreOneOrigin(t *testing.T) {
	if !containsOrigin([]string{"http://localhost:8765"}, "http://127.0.0.1:8765") ||
		!containsOrigin([]string{"http://[::1]:8765"}, "http://localhost:8765") ||
		containsOrigin([]string{"http://localhost:8765"}, "http://127.0.0.1:8766") ||
		containsOrigin([]string{"http://localhost:8765"}, "https://localhost:8765") {
		t.Fatal("loopback origin comparison is wrong")
	}
	if got := expandOrigin("http://localhost:1"); len(got) != 3 {
		t.Fatalf("expandOrigin = %v", got)
	}
	if got := expandOrigin("https://example.com"); len(got) != 1 {
		t.Fatalf("expandOrigin = %v", got)
	}
}

func TestPreviewAlwaysGrantAndWaiting(t *testing.T) {
	path := t.TempDir() + "/grants.json"
	m := New(Options{GrantsPath: path})
	t.Cleanup(m.Close)
	scope := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	ctx := context.Background()
	// An answer in the thread finishes the waiting call.
	go func() {
		for range 100 {
			if list := m.Overview(scope, "", nil).Approvals; len(list) > 0 {
				_, _ = m.Decide(scope, list[0].ID, "always")
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	res, err := m.CallWait(ctx, func() (any, error) {
		return m.RequestStart(scope, LaunchRequest{Name: "web", URL: "http://example.test:3456"}, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(Info); !ok {
		t.Fatalf("waiting call returned %T", res)
	}
	if got := New(Options{GrantsPath: path}).Grants(scope); len(got) != 1 || got[0].Kind != "attach" {
		t.Fatalf("grant was not persisted: %+v", got)
	}
	// The remembered grant covers a second request without a card.
	res, err = m.RequestStart(scope, LaunchRequest{Name: "web2", URL: "http://example.test:3456"}, nil)
	if _, ok := res.(Info); err != nil || !ok {
		t.Fatalf("remembered grant asked again: %T %v", res, err)
	}
}

func TestPreviewDenyReturnsDeniedError(t *testing.T) {
	m := New(Options{})
	t.Cleanup(m.Close)
	scope := Scope{Chat: "chat", Branch: "main", Workspace: t.TempDir(), Kind: model.Claude}
	go func() {
		for range 100 {
			if list := m.Overview(scope, "", nil).Approvals; len(list) > 0 {
				_, _ = m.Decide(scope, list[0].ID, "deny")
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, err := m.CallWait(context.Background(), func() (any, error) {
		return m.RequestStart(scope, LaunchRequest{URL: "http://example.test:3456"}, nil)
	})
	if ErrorCode(err) != "denied" {
		t.Fatalf("err = %v", err)
	}
}

func TestPreviewGrantsFollowTheProjectNotTheClone(t *testing.T) {
	m := New(Options{GrantsPath: t.TempDir() + "/g.json"})
	t.Cleanup(m.Close)
	source := Scope{Chat: "c", Branch: "main", Workspace: t.TempDir(), Project: "/src/app", Kind: model.Claude}
	clone := Scope{Chat: "c", Branch: "main", SID: "w1", Workspace: t.TempDir(), Project: "/src/app", Kind: model.Codex}
	m.grants.add(Grant{Project: m.project(source), Kind: "attach", Key: originKey("http://localhost:3456")})
	res, err := m.RequestStart(clone, LaunchRequest{URL: "http://127.0.0.1:3456"}, nil)
	if _, ok := res.(Info); err != nil || !ok {
		t.Fatalf("a clone of the project asked again: %T %v", res, err)
	}
}

func TestPreviewToolsCarryReadOnlyAnnotations(t *testing.T) {
	for _, tool := range Tools() {
		readOnly := tool.Annotations["readOnlyHint"] == true
		if tool.Name == "browser_snapshot" && !readOnly || tool.Name == "browser_click" && readOnly {
			t.Fatalf("%s annotations = %v", tool.Name, tool.Annotations)
		}
	}
}
