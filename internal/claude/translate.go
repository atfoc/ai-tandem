package claude

import (
	"strings"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

// translate maps one Claude stream-json line (other than control lines) to agent events.
// It keeps per-message state on p and is only called from the read loop. Whatever the line
// was, the change of the process's background work it caused is reported as one EvBackground,
// ahead of the usage and the end of a turn that the same line gives, so that the manager sees the
// new state before it sees the turn end.
func (p *proc) translate(m map[string]any) []agent.Event {
	evs := p.translate1(m)
	// Reply frames and results can name all user messages consumed by a turn.
	if str(m["parent_tool_use_id"]) == "" {
		origin := obj(m["origin"])
		ids := []string{str(m["user_message_uuid"]), str(origin["user_message_uuid"])}
		for _, value := range append(list(m["user_message_uuids"]), list(origin["user_message_uuids"])...) {
			ids = append(ids, str(value))
		}
		seen := map[string]bool{}
		var consumed []agent.Event
		for _, id := range ids {
			if id != "" && !seen[id] {
				consumed = append(consumed, agent.Event{Kind: agent.EvSteerConsumed, MsgID: id})
				seen[id] = true
			}
		}
		evs = append(consumed, evs...)
	}
	s := p.bgState()
	if s == p.bgSent {
		return evs
	}
	p.bgSent = s
	ev := agent.Event{Kind: agent.EvBackground, Background: s}
	if n := len(evs); n >= 2 && evs[n-1].Kind == agent.EvTurnEnd && evs[n-2].Kind == agent.EvUsage {
		return append(evs[:n-2:n-2], append([]agent.Event{ev}, evs[n-2:]...)...)
	}
	return append(evs, ev)
}

// bgState is the background work of the process as the manager's rule reads it (agent.Background).
func (p *proc) bgState() agent.Background {
	return agent.Background{Running: len(p.bgLive), Unread: p.bgUnread}
}

// translate1 is translate without the report of the background work.
func (p *proc) translate1(m map[string]any) []agent.Event {
	p.initMaps()
	if m["type"] == "system" {
		switch m["subtype"] {
		case "task_started", "task_progress", "task_updated", "task_notification":
			return p.taskEvent(m)
		case "background_tasks_changed":
			// The CLI's level signal: the full set of live background tasks, replaced with each
			// payload. Ambient tasks are no activity, and native subagents have their own path.
			p.bgLive = map[string]bool{}
			for _, t := range list(m["tasks"]) {
				task := obj(t)
				id := str(task["task_id"])
				if id == "" || task["task_type"] == "local_agent" {
					continue
				}
				p.bgKnown[id] = true
				if ambient, _ := task["ambient"].(bool); !ambient {
					p.bgLive[id] = true
				}
			}
			return nil // the change event comes from translate
		case "init":
			p.model = str(m["model"])
			if p.previewEnabled {
				p.captureToolInventory(m)
			}
			return nil
		}
	}
	if pid := str(m["parent_tool_use_id"]); pid != "" {
		return p.subLine(pid, m)
	}
	switch m["type"] {
	case "system":
		switch m["subtype"] {
		case "status":
			if m["status"] == "requesting" {
				// A request to the model reads the notices that were queued: none is unread now.
				p.bgUnread = false
				return []agent.Event{{Kind: agent.EvThinking}}
			}
		case "permission_denied":
			return []agent.Event{{Kind: agent.EvToolDenied, ToolID: str(m["tool_use_id"])}}
		case "api_retry":
			// The CLI retries a class of error itself before it gives up; that it did is a statement
			// that the error could pass, even where the class is "unknown".
			p.apiRetried, p.apiRetryErr = true, str(m["error"])
			return nil
		}
	case "stream_event":
		return p.streamEvent(obj(m["event"]))
	case "assistant":
		p.point = str(m["uuid"])
		msg := obj(m["message"])
		id := str(msg["id"])
		// An API error is the CLI's own message, not text the model wrote: the errored result that
		// follows carries the same text. The CLI's mark decides, not the "<synthetic>" model name,
		// which its other locally written messages have too.
		apiErr, _ := m["is_api_error_message"].(bool)
		if apiErr {
			p.apiErr = str(m["error"])
		}
		var evs []agent.Event
		for _, c := range list(msg["content"]) {
			b := obj(c)
			switch b["type"] {
			case "tool_use":
				evs = append(evs, agent.Event{Kind: agent.EvToolInput, ToolID: str(b["id"]),
					ToolName: str(b["name"]), Input: rawJSON(b["input"])})
			case "text":
				if t := str(b["text"]); t != "" && !p.streamed[id] && !apiErr {
					evs = append(evs, agent.Event{Kind: agent.EvText, MsgID: id, Text: t})
				}
			}
		}
		return evs
	case "user":
		p.point = str(m["uuid"]) // also the "[Request interrupted by user]" line of a stopped turn
		var evs []agent.Event
		for _, c := range list(obj(m["message"])["content"]) {
			b := obj(c)
			if b["type"] != "tool_result" {
				continue
			}
			isErr, _ := b["is_error"].(bool)
			evs = append(evs, agent.Event{Kind: agent.EvToolResult, ToolID: str(b["tool_use_id"]),
				Result: resultText(b["content"]), IsError: isErr})
		}
		return evs
	case "result":
		// The turn's fork point is the uuid of its last session entry, never message.id or this
		// line's own uuid (neither names an entry).
		point := p.point
		p.point = ""
		class, retryClass, retried := p.apiErr, p.apiRetryErr, p.apiRetried
		p.apiErr, p.apiRetryErr, p.apiRetried = "", "", false
		// The empty result a resume or a fork sends for each task its session lost: marked by its
		// origin, or (a line without one) counted off against the notices. Any other result is a
		// turn's own, and ends the count.
		// A result with a text or an error is a turn's own even then: a turn that a notice began can
		// fail before its first request.
		isErr, _ := m["is_error"].(bool)
		if num(m["num_turns"]) == 0 && !isErr && str(m["result"]) == "" &&
			(p.orphans > 0 || str(obj(m["origin"])["kind"]) == "task-notification") {
			if p.orphans > 0 {
				p.orphans--
			}
			return nil
		}
		p.orphans = 0
		// The chat's window is the parent model's; 0 (unchanged) when that is unknown.
		usage := obj(m["modelUsage"])
		for id, u := range usage {
			if w := int(num(obj(u)["contextWindow"])); w > 0 {
				p.windows[id] = w
			}
		}
		win := int(num(obj(usage[p.model])["contextWindow"]))
		if win == 0 && len(usage) == 1 {
			for _, u := range usage {
				win = int(num(obj(u)["contextWindow"]))
			}
		}
		// "aborted_streaming" or "aborted_tools", by what the interrupt cut.
		aborted := strings.HasPrefix(str(m["terminal_reason"]), "aborted_")
		errText := ""
		if isErr && !aborted {
			errText = str(m["result"])
			if errText == "" {
				// A failed start (--resume of an unknown id) has no result text, only errors[]. A
				// line of the CLI's own diagnostics there says nothing to a reader.
				if e := str(first(m["errors"])); !strings.HasPrefix(e, "[ede_diagnostic]") {
					errText = e
				}
			}
			if errText == "" {
				reason := str(m["terminal_reason"])
				if reason == "" {
					reason = "unknown"
				}
				errText = "Error: " + reason
			}
		}
		temp := agent.Temporary("")
		if isErr && !aborted {
			temp = claudeTemporary(class, retryClass, retried)
		}
		// The raw numbers of the line: total_cost_usd and modelUsage are cumulative for the
		// process, num_turns and usage are this turn's.
		_, hasCost := m["total_cost_usd"].(float64)
		cumOut := 0
		var cum model.TokenCount
		hasTok := false // a model's entry carries a count: a line without one reports no tokens
		for _, u := range usage {
			mu := obj(u)
			cumOut += int(num(mu["outputTokens"]))
			for name, to := range map[string]*int64{"inputTokens": &cum.In, "outputTokens": &cum.Out,
				"cacheReadInputTokens": &cum.CacheRead, "cacheCreationInputTokens": &cum.CacheWrite} {
				if n, ok := mu[name].(float64); ok {
					*to += int64(n)
					hasTok = true
				}
			}
		}
		return []agent.Event{
			{Kind: agent.EvUsage, CtxWindow: win},
			{Kind: agent.EvTurnEnd, Aborted: aborted, Error: errText, Temporary: temp, Point: point, SelfBegun: selfBegun(m),
				CostUSD: num(m["total_cost_usd"]), HasCost: hasCost, NumTurns: int(num(m["num_turns"])),
				OutTokens: int(num(obj(m["usage"])["output_tokens"])), CumOutTokens: cumOut,
				CumTokens: cum, HasTokens: hasTok,
				Final: str(m["result"]), Background: p.bgState()},
		}
	}
	return nil
}

// claudeTemporary is the Temporary of an errored turn from its api-error class (the "error" of the
// assistant line, else the "error" of the last system/api_retry line) and whether the CLI retried the turn
// itself. The classes are those of Claude Code 2.1.309's enum of that field; the text of the error is
// never read. A class that is a statement about the request or the account is not temporary; one the CLI
// does not name is temporary only if it retried the turn itself.
func claudeTemporary(class, retryClass string, retried bool) agent.Temporary {
	if class == "" {
		class = retryClass
	}
	switch class {
	case "authentication_failed", "cloud_credential_error":
		return agent.TempLogin
	case "rate_limit":
		return agent.TempRate
	case "overloaded":
		return agent.TempOverloaded
	case "server_error":
		return agent.TempServer
	case "billing_error", "invalid_request", "model_not_found", "max_output_tokens",
		"oauth_org_not_allowed", "account_on_hold", "verification_required":
		return ""
	}
	if retried {
		return agent.TempRetried
	}
	return ""
}

// taskEvent maps a system/task_* line of a subagent (task_type local_agent) to EvSub. Lines of
// other task types (a subagent's Bash commands, local_bash) and of unknown tasks give nothing; those
// of background commands only keep the state of p.bgKnown and p.bgUnread.
func (p *proc) taskEvent(m map[string]any) []agent.Event {
	id := str(m["task_id"])
	if m["subtype"] == "task_started" {
		tool := str(m["tool_use_id"])
		if m["task_type"] != "local_agent" {
			if id != "" {
				p.bgKnown[id] = true
			}
			return nil
		}
		if id == "" || tool == "" {
			return nil
		}
		p.taskTool[id] = tool
		bg, _ := m["is_backgrounded"].(bool)
		return []agent.Event{{Kind: agent.EvSub, Sub: tool, SubInfo: &agent.SubInfo{
			ID: id, Type: str(m["subagent_type"]), Description: str(m["description"]),
			Prompt: str(m["prompt"]), Background: &bg, Status: model.SubRunning}}}
	}
	tool, ok := p.taskTool[id]
	if !ok {
		if m["subtype"] == "task_notification" && p.bgKnown[id] {
			// A background command of this process ended: the model has a notice to read, and the
			// turn that reads it comes by itself. Not a lost task, so no empty result follows.
			if ambient, _ := m["ambient"].(bool); !ambient {
				p.bgUnread = true
			}
			return nil
		}
		if m["subtype"] == "task_notification" && id != "" && (m["task_type"] == nil || m["task_type"] == "local_agent") {
			p.orphans++ // a task lost with an earlier process or left in the source, reported after --resume
		}
		return nil
	}
	info := &agent.SubInfo{Window: p.windowFor(p.subModel[tool])}
	switch m["subtype"] {
	case "task_progress":
		u := obj(m["usage"])
		info.Progress = str(m["summary"])
		info.Tokens, info.ToolUses = int(num(u["total_tokens"])), int(num(u["tool_uses"]))
	case "task_updated":
		patch := obj(m["patch"])
		info.Status, info.Error = claudeStatus(str(patch["status"])), str(patch["error"])
		if b, ok := patch["is_backgrounded"].(bool); ok {
			info.Background = &b
		}
	case "task_notification":
		u := obj(m["usage"])
		info.Status, info.Summary = claudeStatus(str(m["status"])), str(m["summary"])
		info.Tokens, info.ToolUses = int(num(u["total_tokens"])), int(num(u["tool_uses"]))
	}
	return []agent.Event{{Kind: agent.EvSub, Sub: tool, SubInfo: info}}
}

// claudeStatus maps a task status to a final SubStatus; "" for any other value (running, pending).
func claudeStatus(s string) model.SubStatus {
	switch s {
	case "completed":
		return model.SubCompleted
	case "failed":
		return model.SubFailed
	case "killed", "stopped":
		return model.SubStopped
	}
	return ""
}

// subLine maps a line of a subagent's own conversation (parent_tool_use_id = tool) to that
// subagent's events. Its messages come whole (never as stream_event), so text is EvText. Its first
// prompt (a user text message) is skipped: task_started carries it.
func (p *proc) subLine(tool string, m map[string]any) []agent.Event {
	switch m["type"] {
	case "assistant":
		msg := obj(m["message"])
		info := agent.SubInfo{}
		if mod := str(msg["model"]); mod != "" && mod != "<synthetic>" {
			p.subModel[tool], info.Model = mod, mod
		}
		if u, ok := msg["usage"].(map[string]any); ok { // output_tokens here is a first-chunk snapshot: not used
			info.Tokens = int(num(u["input_tokens"]) + num(u["cache_creation_input_tokens"]) + num(u["cache_read_input_tokens"]))
		}
		info.Window = p.windowFor(p.subModel[tool])
		var evs []agent.Event
		if info != (agent.SubInfo{}) {
			evs = append(evs, agent.Event{Kind: agent.EvSub, Sub: tool, SubInfo: &info})
		}
		id := str(msg["id"])
		for _, c := range list(msg["content"]) {
			b := obj(c)
			switch b["type"] {
			case "tool_use":
				evs = append(evs, agent.Event{Kind: agent.EvToolInput, Sub: tool, ToolID: str(b["id"]),
					ToolName: str(b["name"]), Input: rawJSON(b["input"])})
			case "text":
				if t := str(b["text"]); t != "" {
					evs = append(evs, agent.Event{Kind: agent.EvText, Sub: tool, MsgID: id, Text: t})
				}
			}
		}
		return evs
	case "user":
		var evs []agent.Event
		for _, c := range list(obj(m["message"])["content"]) {
			b := obj(c)
			if b["type"] == "tool_result" {
				isErr, _ := b["is_error"].(bool)
				evs = append(evs, agent.Event{Kind: agent.EvToolResult, Sub: tool, ToolID: str(b["tool_use_id"]),
					Result: resultText(b["content"]), IsError: isErr})
			}
		}
		return evs
	case "system":
		if m["subtype"] == "permission_denied" {
			return []agent.Event{{Kind: agent.EvToolDenied, Sub: tool, ToolID: str(m["tool_use_id"])}}
		}
	}
	return nil
}

// selfBegun reports whether m, a turn's result line, ends a turn the CLI began by itself: its
// origin (CLI 2.1.284 on) names something other than a message, as "task-notification" does for
// the turn a finished background command or task starts. A line without an origin says nothing,
// and counts as a message's turn.
func selfBegun(m map[string]any) bool {
	kind := str(obj(m["origin"])["kind"])
	return kind != "" && kind != "human"
}

// windowFor is a model's context window: from the last result's modelUsage, else from the built-in
// list by alias ("claude-haiku-4-5-…" contains "-haiku"), else 0.
func (p *proc) windowFor(id string) int {
	if id == "" {
		return 0
	}
	if w := p.windows[id]; w > 0 {
		return w
	}
	for _, c := range Catalog.Models {
		if strings.Contains(id, "-"+c.ID) {
			return c.ContextWindow
		}
	}
	return 0
}

// initMaps creates the translate state's maps that are still nil (tests build a bare &proc{}).
func (p *proc) initMaps() {
	if p.streamed == nil {
		p.streamed = map[string]bool{}
	}
	if p.blocks == nil {
		p.blocks = map[int]string{}
	}
	if p.taskTool == nil {
		p.taskTool = map[string]string{}
	}
	if p.subModel == nil {
		p.subModel = map[string]string{}
	}
	if p.windows == nil {
		p.windows = map[string]int{}
	}
	if p.bgLive == nil {
		p.bgLive = map[string]bool{}
	}
	if p.bgKnown == nil {
		p.bgKnown = map[string]bool{}
	}
}

func (p *proc) streamEvent(e map[string]any) []agent.Event {
	switch e["type"] {
	case "message_start":
		msg := obj(e["message"])
		p.curMsg = str(msg["id"])
		if p.curMsg != "" {
			p.streamed[p.curMsg] = true
		}
		p.blocks = map[int]string{}
		if u, ok := msg["usage"].(map[string]any); ok {
			in := num(u["input_tokens"]) + num(u["cache_creation_input_tokens"]) + num(u["cache_read_input_tokens"])
			return []agent.Event{{Kind: agent.EvUsage, CtxIn: int(in), CtxOut: int(num(u["output_tokens"]))}}
		}
	case "message_delta":
		if out := int(num(obj(e["usage"])["output_tokens"])); out != 0 {
			return []agent.Event{{Kind: agent.EvUsage, CtxOut: out}}
		}
	case "content_block_start":
		idx := int(num(e["index"]))
		b := obj(e["content_block"])
		switch b["type"] {
		case "text":
			p.blocks[idx] = "text"
			evs := []agent.Event{{Kind: agent.EvTextStart, MsgID: p.curMsg}}
			if t := str(b["text"]); t != "" {
				evs = append(evs, agent.Event{Kind: agent.EvTextDelta, Text: t})
			}
			return evs
		case "tool_use":
			id := str(b["id"])
			p.blocks[idx] = id
			return []agent.Event{{Kind: agent.EvToolStart, ToolID: id, ToolName: str(b["name"])}}
		case "thinking":
			return []agent.Event{{Kind: agent.EvThinking}}
		}
	case "content_block_delta":
		d := obj(e["delta"])
		switch d["type"] {
		case "text_delta":
			return []agent.Event{{Kind: agent.EvTextDelta, Text: str(d["text"])}}
		case "input_json_delta":
			id := p.blocks[int(num(e["index"]))]
			if id == "" || id == "text" {
				return nil
			}
			return []agent.Event{{Kind: agent.EvToolInputDelta, ToolID: id, Text: str(d["partial_json"])}}
		}
	}
	return nil
}

// resultText is a tool_result's content as text: a string, or the text parts of a block list.
func resultText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var sb strings.Builder
	for _, c := range list(v) {
		sb.WriteString(str(obj(c)["text"]))
	}
	return sb.String()
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func list(v any) []any         { l, _ := v.([]any); return l }
func str(v any) string         { s, _ := v.(string); return s }
func num(v any) float64        { f, _ := v.(float64); return f }

// first is the first element of a JSON list; nil for anything else.
func first(v any) any {
	if l := list(v); len(l) > 0 {
		return l[0]
	}
	return nil
}
