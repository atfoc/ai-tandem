package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ai-whiteboard/internal/chats"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/preview"
)

func TestPreviewClientLaunchApprovalAndScope(t *testing.T) {
	e := newRawEnv(t)
	cm := e.a.Chats
	home := cm.DefaultCwd
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLaunch := func(script string) {
		raw := []byte(`{"configurations":[{"name":"web","runtimeExecutable":"npm","runtimeArgs":["run","` + script + `"],"port":5173}]}`)
		if err := os.WriteFile(filepath.Join(home, ".claude", "launch.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLaunch("dev")
	main, err := cm.CreateChat(chats.NewChat{Agent: model.Claude, Group: model.Ungrouped, Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	other, err := cm.CreateChat(chats.NewChat{Agent: model.Claude, Group: model.Ungrouped, Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Preview = preview.New(preview.Options{WorkerDir: t.TempDir(), BlockedPorts: []int{6006}, Check: e.s.PreviewScopeActive})
	t.Cleanup(e.s.Preview.Close)
	h := e.s.routes()
	call := func(method, id, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/chats/"+id+"/preview", strings.NewReader(body))
		r.Header.Set(ClientHeader, clientID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	list := call(http.MethodGet, main.ID, "")
	if list.Code != 200 {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	missing := call(http.MethodGet, l5NoChat, "")
	if missing.Code != http.StatusNotFound || strings.TrimSpace(missing.Body.String()) != `{"code":"not_found","error":"no such chat"}` {
		t.Fatalf("list of a missing chat: %d %s", missing.Code, missing.Body)
	}
	var inventory preview.Overview
	if err := json.Unmarshal(list.Body.Bytes(), &inventory); err != nil || len(inventory.Configs) != 1 || inventory.Configs[0].Name != "web" {
		t.Fatalf("inventory: %+v, %v", inventory, err)
	}
	start := call(http.MethodPost, main.ID, `{"action":"start","name":"web"}`)
	if start.Code != 202 {
		t.Fatalf("start: %d %s", start.Code, start.Body)
	}
	var auth struct{ State, ApprovalID string }
	if err := json.Unmarshal(start.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	if auth.State != "approval_required" || auth.ApprovalID == "" {
		t.Fatalf("approval: %#v", auth)
	}
	approve := `{"action":"approve","approvalId":"` + auth.ApprovalID + `"}`
	if escaped := call(http.MethodPost, other.ID, approve); escaped.Code != 404 {
		t.Fatalf("cross-chat approval: %d %s", escaped.Code, escaped.Body)
	}
	writeLaunch("changed")
	if changed := call(http.MethodPost, main.ID, approve); changed.Code != 409 || !strings.Contains(changed.Body.String(), "launch_changed") {
		t.Fatalf("changed command approval: %d %s", changed.Code, changed.Body)
	}
	unsafe := call(http.MethodPost, main.ID, `{"action":"start","url":"http://localhost:6006"}`)
	if unsafe.Code != 403 {
		t.Fatalf("Tandem listener was accepted as a preview: %d %s", unsafe.Code, unsafe.Body)
	}
}

func TestPreviewMCPRequiresCallerCredential(t *testing.T) {
	e := newRawEnv(t)
	e.s.Preview = preview.New(preview.Options{})
	t.Cleanup(e.s.Preview.Close)
	req := httptest.NewRequest(http.MethodPost, "http://localhost:6006/mcp/preview", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer unknown")
	res := httptest.NewRecorder()
	e.s.MCPHandler(6006).ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d %s", res.Code, res.Body)
	}
}

func TestPreviewMCPToolsAndApprovalForActiveChat(t *testing.T) {
	e := newRawEnv(t)
	cm := e.a.Chats
	chat, err := cm.CreateChat(chats.NewChat{Agent: model.Claude, Group: model.Ungrouped, Cwd: cm.DefaultCwd})
	if err != nil {
		t.Fatal(err)
	}
	if err := cm.Send(chat.ID, "Verify the web build", "", nil); err != nil {
		t.Fatal(err)
	}
	metaData, err := os.ReadFile(filepath.Join(e.a.DataDir, "chats", chat.ID, "chat.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta model.ChatMeta
	if err := json.Unmarshal(metaData, &meta); err != nil || meta.Token == "" {
		t.Fatalf("the active chat's MCP credential was not persisted: %v", err)
	}
	e.s.Preview = preview.New(preview.Options{WorkerDir: t.TempDir(), Check: e.s.PreviewScopeActive})
	t.Cleanup(e.s.Preview.Close)
	handler := e.s.MCPHandler(6006)
	post := func(request string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:6006/mcp/preview", strings.NewReader(request))
		req.Header.Set("Authorization", "Bearer "+meta.Token)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("MCP status %d: %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	type toolList struct {
		Result struct{ Tools []preview.Tool }
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if tools := decode[toolList](t, post(list)).Result.Tools; len(tools) != len(preview.Tools()) {
		t.Fatalf("a live Claude chat received %d preview tools", len(tools))
	}
	start := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"preview_start","arguments":{"url":"http://localhost:5173"}}}`)
	if !strings.Contains(start, "approval_required") {
		t.Fatalf("the agent's start must request user approval: %s", start)
	}
	if err := cm.SetArchive(chat.ID, model.Archive{Archived: true}); err != nil {
		t.Fatal(err)
	}
	if tools := decode[toolList](t, post(list)).Result.Tools; len(tools) != 0 {
		t.Fatal("an archived chat can still discover preview tools")
	}
}

func TestPreviewManualCaptureStaysInChatHistory(t *testing.T) {
	e := newRawEnv(t)
	cm := e.a.Chats
	chat, err := cm.CreateChat(chats.NewChat{Agent: model.Claude, Group: model.Ungrouped, Cwd: cm.DefaultCwd})
	if err != nil {
		t.Fatal(err)
	}
	bytes := []byte("\x89PNG\r\n\x1a\nfixture capture")
	image, err := cm.SavePreviewImage(chat.ID, "Preview.png", "image/png", bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := cm.RecordPreviewCapture(chat.ID, model.MainBranch, "", image); err != nil {
		t.Fatal(err)
	}
	_, items, _, err := cm.Items(chat.ID)
	if err != nil || len(items) != 1 || items[0].PreviewImage == nil || *items[0].PreviewImage != image {
		t.Fatalf("stored preview history = %+v, %v", items, err)
	}
	if _, saved, err := cm.Image(chat.ID, image.ID); err != nil || string(saved) != string(bytes) {
		t.Fatalf("stored preview bytes differ: %v", err)
	}
}
