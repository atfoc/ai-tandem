package chats

import (
	"os"
	"path/filepath"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

type PreviewSubject struct {
	Workspace string
	Kind      model.AgentKind
	Active    bool
	Tools     []agent.ToolStatus
	// Project is the repository that owns remembered grants: the source of a Git worker clone.
	Project string
	// Busy is true while the agent is in a turn (or the subagent is running).
	Busy bool
}

// PreviewSubject resolves live branch and worker identities without accepting a path from a tool.
func (m *Manager) PreviewSubject(chat, branch, sid string) (PreviewSubject, error) {
	if m.down.Load() {
		return PreviewSubject{}, ErrShutdown
	}
	c, err := m.branchObj(chat, branch)
	if err != nil {
		return PreviewSubject{}, err
	}
	c.mu.Lock()
	meta, running := c.meta, c.ag
	if c.deleted || c.gone.Load() {
		c.mu.Unlock()
		return PreviewSubject{}, ErrNotFound
	}
	workspace, kind := meta.Cwd, meta.Agent
	project, busy := "", busy(c)
	if sid != "" {
		s := c.subs[sid]
		if s == nil || !s.app || s.meta.Status != model.SubRunning {
			c.mu.Unlock()
			return PreviewSubject{}, ErrNoSubagent
		}
		kind, running = s.meta.Kind, s.ag
		busy = s.meta.Status == model.SubRunning
		if s.meta.GitWorkspace.Path != "" {
			workspace = s.meta.GitWorkspace.Path
			project = s.meta.GitWorkspace.SourceRoot
		}
	}
	c.mu.Unlock()
	meta, _ = m.callerMeta(c, meta)
	if meta.Archived {
		return PreviewSubject{}, ErrArchived
	}
	if meta.InstructionsSent {
		return PreviewSubject{}, ErrLegacy
	}
	if workspace == "" {
		return PreviewSubject{}, agent.ErrFolderMissing
	}
	resolved, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return PreviewSubject{}, agent.ErrFolderMissing
	}
	if fi, err := os.Stat(resolved); err != nil || !fi.IsDir() {
		return PreviewSubject{}, agent.ErrFolderMissing
	}
	if project != "" {
		if p, err := filepath.EvalSymlinks(project); err == nil {
			project = p
		}
	} else {
		project = resolved
	}
	out := PreviewSubject{Workspace: resolved, Kind: kind, Active: running != nil, Project: project, Busy: busy}
	if inv, ok := running.(agent.ToolInventory); ok {
		out.Tools = inv.ToolInventory()
	}
	return out, nil
}

// RecordPreviewCapture keeps a user-triggered capture in the thread without changing the turn.
func (m *Manager) RecordPreviewCapture(chat, branch, sid string, image model.Image) error {
	c, err := m.branchObj(chat, branch)
	if err != nil {
		return err
	}
	var out outbox
	c.mu.Lock()
	defer func() { c.mu.Unlock(); m.send(out) }()
	if c.deleted || c.gone.Load() {
		return ErrNotFound
	}
	tr, err := m.trOf(c, &out)
	if err != nil {
		return err
	}
	if sid == "" {
		out.emitItems(c, tr.AddPreviewCapture(image))
		return tr.Flush(false)
	}
	s := c.subs[sid]
	if s == nil {
		return ErrNoSubagent
	}
	sub, err := m.subTr(c, s)
	if err != nil {
		return err
	}
	out.emitSubItems(c, sid, sub.Version(), sub.AddPreviewCapture(image))
	return sub.Flush(false)
}
