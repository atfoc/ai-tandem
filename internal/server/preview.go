package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/chats"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/preview"
)

const previewRoute = "/api/chats/{id}/preview"

func (s *Server) previewRoutes(mux *routeMux) {
	mux.HandleFunc("GET "+previewRoute, s.previewOverview)
	mux.HandleFunc("POST "+previewRoute, s.previewAction)
	mux.HandleFunc("GET "+previewRoute+"/frame", s.previewFrame)
}

func (s *Server) previewScope(chat, branch, sid string) (preview.Scope, chats.PreviewSubject, error) {
	if branch == "" {
		branch = model.MainBranch
	}
	scope := preview.Scope{Chat: chat, Branch: branch, SID: sid}
	subject, err := s.App.Chats.PreviewSubject(chat, branch, sid)
	if err != nil {
		return scope, subject, err
	}
	if workspace := subject.Workspace; sameFolder(workspace, s.App.Home) || insideFolder(workspace, s.App.DataDir) {
		return scope, subject, &preview.Error{Code: "project_required", Message: "Choose a project workspace for this chat to use Browser Preview."}
	}
	scope.Workspace, scope.Kind, scope.Project = subject.Workspace, subject.Kind, subject.Project
	return scope, subject, nil
}

func sameFolder(path, folder string) bool {
	return folder != "" && filepath.Clean(folder) == filepath.Clean(path)
}

func insideFolder(path, folder string) bool {
	if folder == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func queryStrings(r *http.Request, args map[string]any, key string) string {
	if s := r.URL.Query().Get(key); s != "" {
		return s
	}
	return previewString(args, key)
}

func previewString(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func (s *Server) clientPreviewScope(w http.ResponseWriter, r *http.Request, args map[string]any) (preview.Scope, chats.PreviewSubject, bool) {
	chat := r.PathValue("id")
	if s.Preview == nil {
		if _, err := s.App.Chats.View(chat); err != nil {
			fail(w, err, http.StatusInternalServerError)
			return preview.Scope{}, chats.PreviewSubject{}, false
		}
		writeErrorCode(w, http.StatusNotImplemented, "Browser Preview is unavailable on this Tandem server.", "preview_unsupported")
		return preview.Scope{}, chats.PreviewSubject{}, false
	}
	scope, subject, err := s.previewScope(chat, queryStrings(r, args, "branch"), queryStrings(r, args, "sid"))
	if err != nil {
		writePreviewError(w, err)
		return scope, subject, false
	}
	return scope, subject, true
}

// previewSeen records the preview tools an agent's token has listed or called. A working
// call confirms a tool even when the agent adapter never reported discovery.
var (
	previewSeen   = map[string]map[string]bool{}
	previewSeenMu sync.Mutex
)

func seenKey(scope preview.Scope) string {
	return scope.Chat + "\x00" + scope.Branch + "\x00" + scope.SID
}

func markPreviewSeen(scope preview.Scope, names ...string) {
	previewSeenMu.Lock()
	defer previewSeenMu.Unlock()
	m := previewSeen[seenKey(scope)]
	if m == nil {
		m = map[string]bool{}
		previewSeen[seenKey(scope)] = m
	}
	for _, n := range names {
		m[n] = true
	}
}

func (s *Server) report(scope preview.Scope, subject chats.PreviewSubject) []preview.Status {
	out := report(subject)
	previewSeenMu.Lock()
	names := make([]string, 0)
	for n := range previewSeen[seenKey(scope)] {
		names = append(names, n)
	}
	previewSeenMu.Unlock()
	slices.Sort(names)
	known := map[string]bool{}
	for _, st := range out {
		known[strings.TrimPrefix(st.Name, "mcp__preview__")] = true
	}
	for _, n := range names {
		if !known[n] {
			out = append(out, preview.Status{Name: n, State: "discovered"})
		}
	}
	return out
}

// PreviewScopeBusy tells the idle lease that the agent owning a scope is in a turn.
func (s *Server) PreviewScopeBusy(scope preview.Scope) bool {
	_, subject, err := s.previewScope(scope.Chat, scope.Branch, scope.SID)
	return err == nil && subject.Busy
}

func report(subject chats.PreviewSubject) []preview.Status {
	var out []preview.Status
	for _, t := range subject.Tools {
		out = append(out, preview.Status{Name: t.Name, State: t.State, Reason: t.Reason})
	}
	if !subject.Active {
		out = append(out, preview.Status{Name: "preview", State: "unavailable", Reason: "The agent session is idle and its process is stopped.", Recovery: "Send a message or resume the worker to discover its tools."})
	}
	return out
}

func (s *Server) previewOverview(w http.ResponseWriter, r *http.Request) {
	scope, subject, ok := s.clientPreviewScope(w, r, nil)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.Preview.Overview(scope, r.Header.Get(ClientHeader), s.report(scope, subject)))
}

func (s *Server) previewAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var args map[string]any
	if !readJSON(w, r, &args) {
		return
	}
	scope, subject, ok := s.clientPreviewScope(w, r, args)
	if !ok {
		return
	}
	action := previewString(args, "action")
	result, err := s.callPreview(r.Context(), scope, subject, action, r.Header.Get(ClientHeader), args)
	if err != nil {
		writePreviewError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if a, ok := result.(preview.Approval); ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		result = approvalResponse(a)
	}
	writeJSON(w, result)
}

func (s *Server) previewFrame(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := s.clientPreviewScope(w, r, nil)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	raw, err := s.Preview.Frame(scope, r.URL.Query().Get("previewId"), r.Header.Get(ClientHeader))
	if err != nil {
		writePreviewError(w, err)
		return
	}
	if len(raw) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func approvalResponse(a preview.Approval) map[string]any {
	return map[string]any{"state": "approval_required", "approvalId": a.ID, "kind": a.Kind, "description": a.Description, "launch": a.Launch, "origin": a.Origin, "url": a.URL,
		"message": "Still waiting for the user to answer this approval in the chat or the Tandem Preview pane. Call the same tool again to keep waiting; do not start the server through the shell."}
}

func (s *Server) callPreview(ctx context.Context, scope preview.Scope, subject chats.PreviewSubject, action, client string, args map[string]any) (any, error) {
	if client == "" {
		// An agent's call waits for the person's answer instead of polling.
		switch action {
		case "start", "restart", "navigate", "new_tab":
			return s.Preview.CallWait(ctx, func() (any, error) { return s.callPreviewNow(scope, subject, action, client, args) })
		}
	}
	return s.callPreviewNow(scope, subject, action, client, args)
}

func (s *Server) callPreviewNow(scope preview.Scope, subject chats.PreviewSubject, action, client string, args map[string]any) (any, error) {
	m := s.Preview
	id := previewString(args, "previewId")
	switch action {
	case "list":
		return m.Overview(scope, client, s.report(scope, subject)), nil
	case "tools":
		out := m.Overview(scope, client, s.report(scope, subject))
		return map[string]any{"tools": out.Tools, "runtime": out.Runtime}, nil
	case "start":
		req, err := preview.ReadLaunchRequest(args)
		if err != nil {
			return nil, err
		}
		return m.RequestStart(scope, req, args["device"])
	case "stop", "detach":
		return m.Stop(scope, id, client)
	case "restart":
		return m.Restart(scope, id, client)
	case "logs":
		return m.Logs(scope, id)
	}
	if client != "" {
		switch action {
		case "approve", "deny":
			mode := previewString(args, "mode")
			if action == "deny" {
				mode = "deny"
			} else if mode == "" {
				mode = "once"
			}
			return m.Decide(scope, previewString(args, "approvalId"), mode)
		case "keep", "unkeep":
			return m.Keep(scope, id, action == "keep")
		case "grants":
			return map[string]any{"grants": m.Grants(scope)}, nil
		case "revoke":
			return map[string]any{"revoked": m.Revoke(scope, previewString(args, "grantKind"), previewString(args, "key"))}, nil
		case "take", "release":
			return m.Control(scope, id, client, action == "take")
		case "grant_origin":
			return m.GrantOrigin(scope, id, previewString(args, "url"))
		case "install_browser":
			return m.Install(scope)
		}
	}
	if preview.BrowserAction(action) {
		result, err := m.Call(scope, id, action, client, args)
		if shot, ok := result.(preview.Screenshot); ok && err == nil && client != "" {
			err = s.App.Chats.RecordPreviewCapture(scope.Chat, scope.Branch, scope.SID, shot.Image)
		}
		return result, err
	}
	return nil, &preview.Error{Code: "unknown_action", Message: "Unknown Browser Preview action."}
}

func writePreviewError(w http.ResponseWriter, err error) {
	switch code := preview.ErrorCode(err); code {
	case "":
		fail(w, err, http.StatusBadRequest)
	case "approval_missing", "preview_missing":
		writeErrorCode(w, http.StatusNotFound, err.Error(), code)
	case "controlled", "not_ready", "stopping", "launch_changed", "preview_limit", "denied", "approval_expired":
		writeErrorCode(w, http.StatusConflict, err.Error(), code)
	case "permission", "forbidden_origin", "project_required":
		writeErrorCode(w, http.StatusForbidden, err.Error(), code)
	case "worker_missing", "runtime_missing", "preview_unavailable":
		writeErrorCode(w, http.StatusServiceUnavailable, err.Error(), code)
	default:
		writeErrorCode(w, statusOf(err, http.StatusBadRequest), err.Error(), code)
	}
}

func (s *Server) previewMCP(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	prefix, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(prefix, "bearer") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	caller, ok := s.App.Chats.ResolveToken(strings.TrimSpace(token))
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var rq struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Name            string         `json:"name"`
			Arguments       map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&rq); err != nil {
		http.Error(w, "invalid Preview MCP request", http.StatusBadRequest)
		return
	}
	if rq.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": rq.ID}
	switch rq.Method {
	case "initialize":
		resp["result"] = map[string]any{"protocolVersion": rq.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "preview", "version": "1.0.0"}}
	case "ping":
		resp["result"] = map[string]any{}
	case "tools/list":
		scope, _, err := s.previewScope(caller.Chat, caller.Branch, caller.SID)
		available := []preview.Tool{}
		if err == nil && scope.Kind == caller.Kind {
			available = preview.Tools()
			names := make([]string, 0, len(available))
			for _, t := range available {
				names = append(names, t.Name)
			}
			markPreviewSeen(scope, names...)
		}
		resp["result"] = map[string]any{"tools": available}
	case "tools/call":
		bits, err := s.previewMCPCall(r.Context(), caller, rq.Params.Name, rq.Params.Arguments)
		if err != nil {
			bits = []map[string]any{{"type": "text", "text": err.Error()}}
		}
		resp["result"] = map[string]any{"content": bits, "isError": err != nil}
	default:
		resp["error"] = map[string]any{"code": -32601, "message": "method not found"}
	}
	writeJSON(w, resp)
}

func (s *Server) previewMCPCall(ctx context.Context, caller chats.Caller, name string, args map[string]any) ([]map[string]any, error) {
	action := preview.ToolAction(name)
	if action == "" {
		return nil, errors.New("unknown Browser Preview tool")
	}
	scope, subject, err := s.previewScope(caller.Chat, caller.Branch, caller.SID)
	if err != nil {
		return nil, err
	}
	if scope.Kind != caller.Kind || !subject.Active {
		return nil, errors.New("this agent session no longer owns the preview")
	}
	result, err := s.callPreview(ctx, scope, subject, action, "", args)
	markPreviewSeen(scope, name) // the agent reached the tool, whatever it returned
	if err != nil {
		return nil, err
	}
	if a, ok := result.(preview.Approval); ok {
		result = approvalResponse(a)
	}
	if shot, ok := result.(preview.Screenshot); ok {
		line := preview.ArtifactLine(shot.Image)
		if len(shot.Browser) != 0 {
			line += "\nBrowser settings " + string(shot.Browser)
		}
		if caller.Kind == model.Cursor {
			bytes, err := base64.StdEncoding.DecodeString(shot.Data)
			if err != nil {
				return nil, err
			}
			path, err := (agent.ImageFiles{Dir: s.Relay.ImageDir, MaxAge: s.Relay.ImageMaxAge}).Write(shot.Image.Type, bytes)
			if err != nil {
				return nil, err
			}
			return []map[string]any{{"type": "text", "text": line + "\n" + agent.ImageFileText(path, shot.Image.Type)}}, nil
		}
		return []map[string]any{{"type": "text", "text": line}, {"type": "image", "mimeType": shot.Image.Type, "data": shot.Data}}, nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return []map[string]any{{"type": "text", "text": string(raw)}}, nil
}

// PreviewScopeActive is used to close previews whose owning chat, branch, or worker ended.
func (s *Server) PreviewScopeActive(scope preview.Scope) bool {
	got, _, err := s.previewScope(scope.Chat, scope.Branch, scope.SID)
	return err == nil && got == scope
}
