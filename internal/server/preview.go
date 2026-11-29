package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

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
	scope.Workspace, scope.Kind = subject.Workspace, subject.Kind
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
	writeJSON(w, s.Preview.Overview(scope, r.Header.Get(ClientHeader), report(subject)))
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
	result, err := s.callPreview(scope, subject, action, r.Header.Get(ClientHeader), args)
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
	return map[string]any{"state": "approval_required", "approvalId": a.ID, "kind": a.Kind, "description": a.Description, "launch": a.Launch, "origin": a.Origin,
		"message": "Approve this request in the Tandem Preview pane, then check preview_list."}
}

func (s *Server) callPreview(scope preview.Scope, subject chats.PreviewSubject, action, client string, args map[string]any) (any, error) {
	m := s.Preview
	id := previewString(args, "previewId")
	switch action {
	case "list":
		return m.Overview(scope, client, report(subject)), nil
	case "tools":
		out := m.Overview(scope, client, report(subject))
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
			return m.Approve(scope, previewString(args, "approvalId"), action == "approve")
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
	case "controlled", "not_ready", "stopping", "launch_changed", "preview_limit":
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
		}
		resp["result"] = map[string]any{"tools": available}
	case "tools/call":
		bits, err := s.previewMCPCall(caller, rq.Params.Name, rq.Params.Arguments)
		if err != nil {
			bits = []map[string]any{{"type": "text", "text": err.Error()}}
		}
		resp["result"] = map[string]any{"content": bits, "isError": err != nil}
	default:
		resp["error"] = map[string]any{"code": -32601, "message": "method not found"}
	}
	writeJSON(w, resp)
}

func (s *Server) previewMCPCall(caller chats.Caller, name string, args map[string]any) ([]map[string]any, error) {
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
	result, err := s.callPreview(scope, subject, action, "", args)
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
