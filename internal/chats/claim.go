package chats

import (
	"encoding/json"
	"log"
	"time"

	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/transcript"
)

// spawnClaimRetry is how long SpawnSubagent waits for a racing tool_use item before
// recording a pending link. Chat.mu is not held across this sleep.
const spawnClaimRetry = 20 * time.Millisecond

// spawnLinkWait is how long after its spawn a pending link is still tried against new tool items.
const spawnLinkWait = 5 * time.Second

// pendingSpawnLink is an app-spawned sub waiting for a matching spawn tool item in the thread of
// whoever spawned it (spawnThread).
type pendingSpawnLink struct {
	sid   string
	canon string
}

func isSpawnToolName(name string) bool {
	return name == "mcp__board__spawn_subagent" || name == "spawn_subagent"
}

func isPendingSpawnItem(it model.Item) bool {
	return it.Kind == "tool" && isSpawnToolName(it.Name) && it.Result == nil && !it.Denied && it.Subagent == ""
}

func isEmptyJSON(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && s == ""
}

// canonicalSpawnArgs is a stable JSON object of the spawn request fields that the claim
// matches against: prompt plus non-default optional arguments.
func canonicalSpawnArgs(req SpawnSubRequest) string {
	out := map[string]any{"prompt": req.Prompt}
	if req.Description != "" {
		out["description"] = req.Description
	}
	if req.Kind != "" {
		out["agent"] = string(req.Kind)
	}
	if req.Model != "" {
		out["model"] = req.Model
	}
	if req.Effort != "" {
		out["effort"] = req.Effort
	}
	if req.Git {
		out["git"] = true
	}
	if req.Network {
		out["network"] = true
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// canonicalToolInput is the same stable form of a tool item's Input. Empty optional
// fields are omitted so {"prompt":"x"} matches an item that also omitted description.
func canonicalToolInput(input json.RawMessage) string {
	var m map[string]any
	if len(input) == 0 || json.Unmarshal(input, &m) != nil {
		return ""
	}
	out := map[string]any{}
	if p, ok := m["prompt"]; ok && !isEmptyJSON(p) {
		out["prompt"] = p
	}
	for _, k := range []string{"description", "agent", "model", "effort"} {
		if v, ok := m[k]; ok && !isEmptyJSON(v) {
			out[k] = v
		}
	}
	if git, _ := m["git"].(bool); git {
		out["git"] = true
	}
	if network, _ := m["network"].(bool); network {
		out["network"] = true
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// spawnThread is the thread that holds the spawn call of s: the chat's own, or that of the
// subagent that spawned s, by whose sid a client knows it (parent; "" = the chat's). nil when
// there is none to look in. c.mu held.
func (m *Manager) spawnThread(c *Chat, s *sub) (tr *transcript.Transcript, parent string) {
	if s.meta.Parent == "" {
		return c.tr, ""
	}
	if p := c.subs[s.meta.Parent]; p != nil {
		if tr, err := m.subTr(c, p); err == nil {
			return tr, s.meta.Parent
		}
	}
	return nil, s.meta.Parent
}

// findOldestSpawnClaim returns the tool id of the oldest pending, unclaimed spawn item of the
// thread tr whose arguments canonically equal canon. c.mu held.
func findOldestSpawnClaim(tr *transcript.Transcript, canon string) string {
	if tr == nil || canon == "" {
		return ""
	}
	_, items := tr.Snapshot()
	for _, it := range items {
		if !isPendingSpawnItem(it) {
			continue
		}
		if canonicalToolInput(it.Input) != canon {
			continue
		}
		return it.ToolID
	}
	return ""
}

// tryClaim links sid to the oldest matching unclaimed spawn item of the thread its spawn call is
// in: the row of a subagent that a subagent spawned is linked from that one's thread. c.mu held.
func (m *Manager) tryClaim(c *Chat, sid, canon string, out *outbox) bool {
	s := c.subs[sid]
	if s == nil {
		return false
	}
	if s.meta.Tool != "" {
		return true
	}
	tr, parent := m.spawnThread(c, s)
	toolID := findOldestSpawnClaim(tr, canon)
	if toolID == "" {
		return false
	}
	s.meta.Tool = toolID
	if c.subByTool == nil {
		c.subByTool = map[string]string{}
	}
	c.subByTool[toolID] = sid
	m.link(c, tr, parent, toolID, sid, out)
	m.saveSub(c, s)
	out.emitSub(c, s.meta)
	return true
}

// retrySpawnClaim waits briefly then retries the claim. Chat.mu is not held across the
// sleep. If still missing, a pending link is recorded for later reconciliation.
// gone is true when the chat was deleted.
func (m *Manager) retrySpawnClaim(chatID, sid, canon string) (tool string, gone bool) {
	time.Sleep(spawnClaimRetry)
	c, err := m.lock(chatID)
	if err != nil {
		return "", true
	}
	var out outbox
	m.tryClaim(c, sid, canon, &out)
	s := c.subs[sid]
	if s != nil {
		tool = s.meta.Tool
		if tool == "" {
			c.pendingLinks = append(c.pendingLinks, pendingSpawnLink{sid: sid, canon: canon})
			log.Printf("chats: spawn %s/%s: no matching spawn tool item; running unlinked", chatID, sid)
		}
	}
	c.mu.Unlock()
	m.send(out)
	return tool, false
}

// reconcileSpawnLinks re-attempts FIFO matching of pending unlinked spawns against new
// spawn tool items in the thread of whoever spawned them: it is called when an item was added to
// the chat's thread or to a subagent's. A spawn is tried for spawnLinkWait after it was
// made, whether its subagent still runs or has ended: its item can be late by the race with the
// MCP call. After that, or when its subagent is gone, it is dropped unlinked, so that it does not
// take the item of a later spawn with the same arguments. Within the wait a late item cannot be
// told from the item of a second identical spawn. c.mu held.
func (m *Manager) reconcileSpawnLinks(c *Chat, out *outbox) {
	if c.tr == nil || len(c.pendingLinks) == 0 {
		return
	}
	keep := c.pendingLinks[:0]
	for _, p := range c.pendingLinks {
		if s := c.subs[p.sid]; s == nil || m.nowMs()-s.meta.Started > spawnLinkWait.Milliseconds() {
			continue
		}
		if m.tryClaim(c, p.sid, p.canon, out) {
			continue
		}
		keep = append(keep, p)
	}
	c.pendingLinks = keep
}
