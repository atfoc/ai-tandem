package chats

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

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
		answers, err = checkAnswers(qsOf(c, asker, requestID), r)
		if err != nil {
			return err
		}
	}
	if w := askWaiter(c, asker, requestID); w != nil {
		w <- askResultText(qsOf(c, asker, requestID), r.Answers, skip)
	} else if err := answerOn(permAgent(c, asker), requestID, r.Answers, skip); err != nil {
		return err
	}
	before := view(c)
	if m.permsClosed(c, before, tr.Answered(asker, requestID, decided, answers), &out) {
		d = m.deliver(c, &out)
	}
	return nil
}

// checkAnswers checks that r answers every question of qs and returns the answers as the card
// keeps them: a secret question's answer is hidden.
func checkAnswers(qs []agent.AskQuestion, r AskReply) ([]model.Answer, error) {
	if len(r.Answers) != len(qs) {
		return nil, errors.New("every question needs an answer")
	}
	var answers []model.Answer
	for i, a := range r.Answers {
		if len(a.Picked) == 0 && a.Own == "" {
			return nil, errors.New("every question needs an answer")
		}
		if qs[i].Secret {
			answers = append(answers, model.Answer{Hidden: true})
		} else {
			answers = append(answers, model.Answer{Picked: a.Picked, Own: a.Own})
		}
	}
	return answers, nil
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
		if w := askWaiter(c, "", it.RequestID); w != nil {
			w <- askResultText(nil, nil, agent.SkipReplied)
		} else {
			_ = answerOn(c.ag, it.RequestID, nil, agent.SkipReplied)
		}
		ups = append(ups, c.tr.Answered("", it.RequestID, "replied", nil)...)
	}
	m.permsClosed(c, before, ups, out)
}

// skipSubAsk answers an ask as skipped at once: one that cannot be held for an orchestrator (a
// native Task's, or one of a subagent that has ended) is never a card in front of the person. c.mu held.
func skipSubAsk(ag agent.Agent, requestID string) {
	_ = answerOn(ag, requestID, nil, agent.SkipSkipped)
}

// askWaiter takes the waiter of the chat's own agent's ask requestID, registered by AskByTool, out
// of c; nil when the ask is an agent's (answered through agent.Asker). c.mu held.
func askWaiter(c *Chat, asker, requestID string) chan string {
	if asker != "" {
		return nil
	}
	w := c.askWaits[requestID]
	delete(c.askWaits, requestID)
	return w
}

// qsOf is the questions of the open ask card. c.mu held.
func qsOf(c *Chat, asker, requestID string) []agent.AskQuestion {
	_, items := c.tr.Snapshot()
	var qs []agent.AskQuestion
	for _, x := range items {
		if x.Kind == "ask" && x.RequestID == requestID && x.Subagent == asker && x.Decided == "" {
			_ = json.Unmarshal(x.Input, &qs)
		}
	}
	return qs
}

// Texts the ask_user tool answers with. A skip or a reply in the chat is an answer, never an error.
const (
	askSkippedText = "The user did not answer the questions (skipped); go on with your best judgment."
	askRepliedText = "The user did not answer the questions: the user replied in the chat instead; go on and read their message."
	// AskClosedText is the error of an ask_user call whose ask closed with no answer.
	AskClosedText = "the ask was closed without an answer"
)

// askResultText is what ask_user returns to the agent: "Q: ...\nA: ..." for each question.
func askResultText(qs []agent.AskQuestion, answers []agent.AskAnswer, skip string) string {
	switch skip {
	case agent.SkipSkipped:
		return askSkippedText
	case agent.SkipReplied:
		return askRepliedText
	}
	var b strings.Builder
	for i, a := range answers {
		q := ""
		if i < len(qs) {
			q = qs[i].Question
		}
		parts := append([]string{}, a.Picked...)
		if a.Own != "" {
			parts = append(parts, a.Own)
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Q: " + q + "\nA: " + strings.Join(parts, ", "))
	}
	return b.String()
}

// askPoll is how often a waiting ask_user call looks whether its ask is still open.
var askPoll = 500 * time.Millisecond

// AskByTool is ask_user: it raises an ask card in the thread of chat chatID (a chat or branch
// object id) as an EvAskRequest of the chat's own agent would, and blocks until the person answers
// it. sid is the calling subagent, "" for the chat's agent. See AskByToolCtx.
func (m *Manager) AskByTool(chatID, sid string, qs []agent.AskQuestion) (string, error) {
	return m.AskByToolCtx(context.Background(), chatID, sid, qs)
}

// AskByToolCtx is AskByTool that also returns when ctx ends. The result is the answers as text, or
// a skip text; the error is for an ask that closed with no answer (the turn ended, the chat was
// stopped), and for one that could not be raised. A subagent's ask is for its orchestrator and
// never a card: see subAskByTool.
func (m *Manager) AskByToolCtx(ctx context.Context, chatID, sid string, qs []agent.AskQuestion) (string, error) {
	if len(qs) == 0 {
		return "", errors.New("questions is required")
	}
	if sid != "" {
		return m.subAskByTool(ctx, chatID, sid, qs)
	}
	input, err := json.Marshal(qs)
	if err != nil {
		return "", err
	}
	var out outbox
	c, err := m.lock(chatID)
	if err != nil {
		return "", err
	}
	tr, err := m.trOf(c, &out)
	if err != nil {
		c.mu.Unlock()
		m.send(out)
		return "", err
	}
	id := uuid()
	w := make(chan string, 1)
	if c.askWaits == nil {
		c.askWaits = map[string]chan string{}
	}
	c.askWaits[id] = w
	before := view(c)
	ups := tr.Apply(agent.Event{Kind: agent.EvAskRequest, PermID: id, ToolName: "ask_user", Input: input})
	m.permsClosed(c, before, ups, &out)
	c.mu.Unlock()
	m.send(out)

	forget := func() {
		c.mu.Lock()
		delete(c.askWaits, id)
		c.mu.Unlock()
	}
	tick := time.NewTicker(askPoll)
	defer tick.Stop()
	for {
		select {
		case text := <-w:
			return text, nil
		case <-ctx.Done():
			m.closeAsk(c, id)
			forget()
			return "", ctx.Err()
		case <-tick.C:
			c.mu.Lock()
			open := !c.deleted && c.tr != nil && c.tr.AskOpen("", id)
			c.mu.Unlock()
			if open {
				continue
			}
			select { // an answer that raced the close wins
			case text := <-w:
				return text, nil
			default:
			}
			forget()
			return "", errors.New(AskClosedText)
		}
	}
}

// closeAsk closes the card of a call that went away (its request context ended) so the person is
// not left with a card nobody waits on.
func (m *Manager) closeAsk(c *Chat, id string) {
	var out outbox
	c.mu.Lock()
	if c.tr != nil && !c.deleted && c.tr.AskOpen("", id) {
		before := view(c)
		m.permsClosed(c, before, c.tr.Answered("", id, "closed", nil), &out)
	}
	c.mu.Unlock()
	m.send(out)
}
