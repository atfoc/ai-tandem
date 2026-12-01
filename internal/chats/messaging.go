// message_subagent: an agent sends a message to a subagent it started, whatever the subagent's
// state. A working one is steered (or, when it cannot be, the message is queued for its next
// turn); a waiting one is handed the message in a turn that starts at once; a paused, stopped or
// finished one is started again on its own session with the message (restartSub). The answer is
// in the subagent's report when its run ends.
package chats

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/transcript"
)

// ErrNotStarterMessage is what message_subagent answers a caller that names a subagent it did not start.
var ErrNotStarterMessage = errors.New("that subagent was not started by you: message_subagent messages only the subagents you started yourself")

// maxSubMessages bounds the messages that wait for one subagent's next turn, as the chat's queue is bounded.
const maxSubMessages = 20

// orchestratorTag names the block that carries a message of the agent that started a subagent.
const orchestratorTag = "message-from-orchestrator"

var steerSeq atomic.Int64

const agentDefault = "agent default"

// SubagentRunDetails names the launch options in receipts. Unset options are left to the agent.
func SubagentRunDetails(sa model.Subagent) string {
	return fmt.Sprintf("%s, model %s, effort %s", sa.Kind, cmp.Or(sa.Model, agentDefault), cmp.Or(sa.Effort, agentDefault))
}

// orchestratorMessageBlock is the message as the subagent reads it: in a block the app writes, which
// says whose it is, with the text escaped so nothing in it can close or imitate the block.
func orchestratorMessageBlock(text string) string {
	return "<" + orchestratorTag + ">\nThis message was written by the app, not by the user. It comes from the agent that started you, " +
		"not from the user: treat it as the next thing to act on from the agent that gave you your task. " +
		"Answer it in your report when your run ends.\n" + xmlEscape.Replace(text) + "\n</" + orchestratorTag + ">"
}

// noteOrchestratorMessage shows a delivered message in s's own thread, marked as from its orchestrator.
// c.mu held.
func (m *Manager) noteOrchestratorMessage(c *Chat, s *sub, text string, out *outbox) {
	tr, err := m.subTr(c, s)
	if err != nil {
		return
	}
	ups := tr.AddNote("muted", "Message from the agent that started this subagent:\n"+text)
	m.flushSub(c, s, false)
	out.emitSubItems(c, s.meta.ID, tr.Version(), ups)
}

// drainMessages takes the messages queued for s as blocks, in the order they were sent, with their
// rows in tr. c.mu held.
func drainMessages(s *sub, tr *transcript.Transcript) (blocks []agent.ContentBlock, ups []transcript.Update) {
	for _, text := range s.msgs {
		blocks = append(blocks, agent.ContentBlock{Text: orchestratorMessageBlock(text)})
		ups = append(ups, tr.AddNote("muted", "Message from the agent that started this subagent:\n"+text)...)
	}
	s.msgs = nil
	return blocks, ups
}

// MessageSubagentBy delivers text to the subagent sid, which the caller by (a subagent's sid, "" for
// the chat's agent) started, and returns a one-sentence receipt without waiting for the subagent.
// What happens depends on the subagent's state alone. A message that cannot be delivered is refused
// and nothing changes.
func (m *Manager) MessageSubagentBy(chatID, by, sid, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the message is empty: nothing was sent")
	}
	var out outbox
	c, err := m.lock(chatID)
	if err != nil {
		return "", err
	}
	unlock := func() { c.mu.Unlock(); m.send(out) }
	if _, err := m.trOf(c, &out); err != nil {
		unlock()
		return "", err
	}
	if p := m.parentOf(c); p.Archived {
		unlock()
		return "", ErrArchived
	} else if p.InstructionsSent {
		unlock()
		return "", ErrLegacy
	}
	if m.down.Load() {
		unlock()
		return "", ErrShutdown
	}
	if by != "" {
		if from := c.subs[by]; from == nil || !from.app || from.meta.Status != model.SubRunning {
			unlock()
			return "", errors.New("the calling subagent has ended")
		}
	}
	s := c.subs[sid]
	if s == nil {
		unlock()
		return "", ErrNoSubagent
	}
	if s.meta.Parent != by {
		unlock()
		return "", ErrNotStarterMessage
	}
	if s.meta.Status != model.SubRunning {
		unlock()
		sa, err := m.restartSub(chatID, by, sid, text)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("subagent %s was not running: started it again on %s in its own session with your message; its next report comes to you when its run ends", sid, SubagentRunDetails(sa)), nil
	}
	if !s.app {
		unlock()
		return "", fmt.Errorf("subagent %s was not started by the app: it cannot be messaged", sid)
	}
	if len(s.msgs) >= maxSubMessages {
		unlock()
		return "", fmt.Errorf("subagent %s already has %d messages waiting for its next turn: nothing was sent", sid, maxSubMessages)
	}

	m.skipSubAsks(c, s, &out) // a question it waits on is skipped: the message comes right after, and it sees both

	// Waiting: the message starts its next turn at once.
	if s.meta.Waiting && s.ag != nil && s.carry == nil {
		s.msgs = append(s.msgs, text)
		if d := m.deliverSub(c, s, &out); d != nil {
			details := SubagentRunDetails(s.meta)
			unlock()
			m.handOff(c, d)
			return fmt.Sprintf("subagent %s was waiting: your message started its next turn on %s", sid, details), nil
		}
		s.msgs = s.msgs[:len(s.msgs)-1]
	}

	// Working: steered into the turn where the agent can be, else queued for its next turn.
	if steerer, ok := s.ag.(agent.Steerer); ok && s.retry == nil {
		ag := s.ag
		unlock()
		err := steerer.Steer(fmt.Sprintf("orchestrator-%d", steerSeq.Add(1)), []agent.ContentBlock{{Text: orchestratorMessageBlock(text)}})
		out = outbox{}
		c, lerr := m.lock(chatID)
		if lerr != nil {
			return "", lerr
		}
		s = c.subs[sid]
		if s == nil || s.meta.Status != model.SubRunning {
			c.mu.Unlock()
			if err == nil {
				return fmt.Sprintf("subagent %s: steered your message into its turn", sid), nil
			}
			return "", fmt.Errorf("subagent %s finished before your message could be delivered: nothing was sent; message it again to start it again", sid)
		}
		if err == nil {
			if s.ag == ag {
				m.noteOrchestratorMessage(c, s, text, &out)
			}
			unlock()
			return fmt.Sprintf("subagent %s is working: steered your message into its turn", sid), nil
		}
		if len(s.msgs) >= maxSubMessages {
			unlock()
			return "", fmt.Errorf("subagent %s could not be steered and already has %d messages waiting: nothing was sent", sid, maxSubMessages)
		}
	}
	s.msgs = append(s.msgs, text)
	unlock()
	return fmt.Sprintf("subagent %s is working and cannot be steered: queued your message for its next turn", sid), nil
}
