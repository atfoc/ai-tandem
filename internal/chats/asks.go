package chats

import (
	"encoding/json"
	"errors"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/transcript"
)

// isRequest reports whether k is a request the agent holds until the person answers: a permission
// request or an ask.
func isRequest(k agent.EventKind) bool { return k == agent.EvPermRequest || k == agent.EvAskRequest }

// AskReply is the person's reply to an ask card: one answer per question, or a skip.
type AskReply struct {
	Answers []agent.AskAnswer
	Skip    bool
}

// AnswerAsk answers an ask card of the chat's current branch. asker is the subagent on the card,
// "" for the chat's own agent. It goes to the asker's process and to the card; ErrNoRequest when
// the ask is not open.
func (m *Manager) AnswerAsk(id, branch, asker, requestID string, r AskReply) error {
	var out outbox
	var d *carry
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	defer func() { c.mu.Unlock(); m.send(out); m.handOff(c, d) }()
	tr, err := m.trOf(c, &out)
	if err != nil {
		return err
	}
	if !tr.AskOpen(asker, requestID) {
		return ErrNoRequest
	}
	decided, skip := "answered", agent.SkipNone
	if r.Skip {
		decided, skip = "skipped", agent.SkipSkipped
	}
	var answers []model.Answer
	if !r.Skip {
		_, items := tr.Snapshot()
		var it model.Item
		for _, x := range items {
			if x.Kind == "ask" && x.RequestID == requestID && x.Subagent == asker && x.Decided == "" {
				it = x
			}
		}
		var qs []agent.AskQuestion
		_ = json.Unmarshal(it.Input, &qs)
		if len(r.Answers) != len(qs) {
			return errors.New("every question needs an answer")
		}
		for i, a := range r.Answers {
			if len(a.Picked) == 0 && a.Own == "" {
				return errors.New("every question needs an answer")
			}
			if qs[i].Secret {
				answers = append(answers, model.Answer{Hidden: true})
			} else {
				answers = append(answers, model.Answer{Picked: a.Picked, Own: a.Own})
			}
		}
	}
	if err := answerOn(permAgent(c, asker), requestID, r.Answers, skip); err != nil {
		return err
	}
	before := view(c)
	if m.permsClosed(c, before, tr.Answered(asker, requestID, decided, answers), &out) {
		d = m.deliver(c, &out)
	}
	return nil
}

func answerOn(ag agent.Agent, requestID string, answers []agent.AskAnswer, skip string) error {
	if ag == nil {
		return errors.New("the agent is not running")
	}
	a, ok := ag.(agent.Asker)
	if !ok {
		return errors.New("this agent cannot be answered")
	}
	return a.Answer(requestID, answers, skip)
}

// skipAsks answers as skipped every ask the chat's own agent has open, because the person wrote in
// the composer instead. c.mu held.
func (m *Manager) skipAsks(c *Chat, out *outbox) {
	if c.tr == nil {
		return
	}
	asks := c.tr.OpenAsks()
	if len(asks) == 0 {
		return
	}
	before := view(c)
	var ups []transcript.Update
	for _, it := range asks {
		_ = answerOn(c.ag, it.RequestID, nil, agent.SkipReplied)
		ups = append(ups, c.tr.Answered("", it.RequestID, "replied", nil)...)
	}
	m.permsClosed(c, before, ups, out)
}

// skipSubAsk answers an ask of a subagent as skipped at once: a subagent's ask is for its
// orchestrator, and never a card in front of the person. c.mu held.
func skipSubAsk(ag agent.Agent, requestID string) {
	_ = answerOn(ag, requestID, nil, agent.SkipSkipped)
}
