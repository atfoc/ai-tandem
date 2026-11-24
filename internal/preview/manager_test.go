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
	if frame.URL != "http://localhost:3456/?code=%5Bredacted%5D#%5Bredacted%5D" ||
		len(frame.Tabs) != 1 || frame.Tabs[0].URL != "http://localhost:3456/?code=%5Bredacted%5D" {
		t.Fatalf("raw browser URL was not sanitized: %+v", frame)
	}
}
