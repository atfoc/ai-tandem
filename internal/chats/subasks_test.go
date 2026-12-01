package chats

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

// A subagent's ask is for its orchestrator (questions goal 3.5): these tests drive the whole path.

func askInput(t *testing.T) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(askQs)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// subAsk raises a native ask of the subagent process k.
func (e *env) subAsk(k *fakeAgent, id string) {
	e.t.Helper()
	k.emit(e.t, agent.Event{Kind: agent.EvAskRequest, PermID: id, ToolName: "AskUserQuestion", Input: askInput(e.t)})
}

func itemsOfKind(items []model.Item, kind string) (n int) {
	for _, it := range items {
		if it.Kind == kind {
			n++
		}
	}
	return n
}

// hasBlock reports whether one of the messages the agent was sent holds a <subagent-question>
// block naming sid and ask.
func hasBlock(sends [][]agent.ContentBlock, sid, ask string) bool {
	for _, bs := range sends {
		for _, b := range bs {
			if strings.HasPrefix(b.Text, "<"+subQuestionTag+">") && strings.Contains(b.Text, "<sid>"+sid+"</sid>") && strings.Contains(b.Text, "<ask-id>"+ask+"</ask-id>") {
				return true
			}
		}
	}
	return false
}

var bothAnswers = AskReply{Answers: []agent.AskAnswer{{Picked: []string{"red"}}, {Picked: []string{"a", "b"}, Own: "c"}}}

// An idle orchestrator is handed the question in a turn the block starts; nothing shows in front
// of the person; the answer reaches the subagent as a person's answer would, and closes the card
// in the subagent's thread.
func TestSubAskIdleOrchestratorAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent := e.idleParent()
	n := e.claude.count()
	k := e.spawn(id, SpawnSubRequest{Prompt: "go", Description: "pick"})
	pk := waitChild(t, e.claude, n+1)
	e.subAsk(pk, "r1")
	e.m.handoffs.Wait()

	if st := e.view(id).Status; st == model.StatusApproval || itemsOfKind(e.items(id), "ask") != 0 {
		t.Fatalf("a card or approval in front of the person: %q %s", st, kindsOf(e.items(id)))
	}
	sends := parent.sent()
	if len(sends) != 2 || !hasBlock(sends[1:], k.ID, "r1") {
		t.Fatalf("the orchestrator's messages: %v", sends)
	}
	b := sends[1][0].Text
	for _, want := range []string{"written by the app, not by the user", "answer_subagent", "<description>pick</description>", "<multiple-choice>true</multiple-choice>", "<label>red</label>", "waits for your answer", "ask the person first"} {
		if !strings.Contains(b, want) {
			t.Errorf("the block lacks %q:\n%s", want, b)
		}
	}
	if !e.sub(id, k.ID).AskWaiting {
		t.Fatal("the subagent's row does not say it waits")
	}
	var card model.Item
	for _, it := range e.subItems(id, k.ID) {
		if it.Kind == "ask" {
			card = it
		}
	}
	if card.RequestID != "r1" || card.Decided != "" {
		t.Fatalf("the card in the subagent's thread: %+v", card)
	}
	var noted bool
	for _, it := range e.items(id) {
		noted = noted || (it.Kind == "note" && strings.Contains(it.Text, "Question from subagent pick"))
	}
	if !noted {
		t.Fatalf("the orchestrator's thread shows no question: %s", kindsOf(e.items(id)))
	}

	// Only the one that started it answers; an unknown ask is an error.
	if _, err := e.m.AnswerSubagentBy(id, "other", k.ID, "r1", bothAnswers); err == nil {
		t.Fatal("a caller that is no subagent answered")
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "nope", bothAnswers); err != ErrNoSubAsk {
		t.Fatalf("unknown ask: %v", err)
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "r1", AskReply{Answers: bothAnswers.Answers[:1]}); err == nil {
		t.Fatal("one answer for two questions was taken")
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "r1", bothAnswers); err != nil {
		t.Fatal(err)
	}
	got := pk.replies()
	if len(got) != 1 || got[0].id != "r1" || got[0].skip != agent.SkipNone || len(got[0].answers) != 2 || got[0].answers[1].Own != "c" {
		t.Fatalf("the subagent's replies: %+v", got)
	}
	for _, it := range e.subItems(id, k.ID) {
		if it.Kind == "ask" && (it.Decided != "answered" || len(it.Answers) != 2) {
			t.Fatalf("the card after the answer: %+v", it)
		}
	}
	if e.sub(id, k.ID).AskWaiting {
		t.Fatal("the row still waits")
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "r1", bothAnswers); err != ErrNoSubAsk {
		t.Fatalf("answering twice: %v", err)
	}
	e.finish(pk, "done")
}

// A skip reaches the subagent as a skip, never as an error.
func TestSubAskSkip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, _ := e.idleParent()
	k, pk := e.child(id, "", "pick")
	e.subAsk(pk, "r1")
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "r1", AskReply{Skip: true}); err != nil {
		t.Fatal(err)
	}
	if got := pk.replies(); len(got) != 1 || got[0].skip != agent.SkipSkipped || len(got[0].answers) != 0 {
		t.Fatalf("replies %+v", got)
	}
	for _, it := range e.subItems(id, k.ID) {
		if it.Kind == "ask" && it.Decided != "skipped" {
			t.Fatalf("card %+v", it)
		}
	}
}

// ask_user of a subagent waits for its orchestrator and returns the answers as text; the
// subagent's work is the only thing held.
func TestSubAskToolAnswered(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent := e.idleParent()
	k, pk := e.child(id, "", "pick")
	res := make(chan askResult, 1)
	go func() {
		text, err := e.m.AskByTool(id, k.ID, askQs)
		res <- askResult{text, err}
	}()
	waitFor(t, "the block", func() bool { return len(parent.sent()) == 2 })
	e.m.handoffs.Wait()
	b := parent.sent()[1][0].Text
	ask := between(b, "<ask-id>", "</ask-id>")
	if ask == "" || !hasBlock(parent.sent(), k.ID, ask) {
		t.Fatalf("block %s", b)
	}
	select {
	case r := <-res:
		t.Fatalf("returned before an answer: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if st := e.view(id).Status; st == model.StatusApproval {
		t.Fatal("the chat waits for the person")
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, ask, bothAnswers); err != nil {
		t.Fatal(err)
	}
	if r := getAsk(t, res); r.err != nil || r.text != "Q: Which color?\nA: red\nQ: Which extras?\nA: a, b, c" {
		t.Fatalf("result %+v", r)
	}
	_ = pk
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	if j := strings.Index(s, b); j >= 0 {
		return s[:j]
	}
	return ""
}

// In a turn the orchestrator is steered the block; it is given once more in its next turn while
// the ask stays open, and no more after that.
func TestSubAskSteeredAndDeliveredOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.steerable()
	id, parent := e.startSpawnParent()
	k, pk := e.child(id, "", "pick")
	e.subAsk(pk, "r1")
	waitFor(t, "the steer", func() bool { return len(parent.steered()) == 1 })
	if st := parent.steered()[0]; len(st) != 1 || !hasBlock([][]agent.ContentBlock{st}, k.ID, "r1") {
		t.Fatalf("steered %v", parent.steered())
	}
	parent.emit(t, agent.Event{Kind: agent.EvTurnEnd})
	e.m.handoffs.Wait()
	if len(parent.sent()) != 1 {
		t.Fatalf("a delivered ask started a turn by itself: %d sends", len(parent.sent()))
	}
	e.send(id, "any news", "")
	if s := parent.sent(); len(s) != 2 || !hasBlock(s[1:], k.ID, "r1") {
		t.Fatalf("the next turn lacks the block again: %v", s)
	}
	parent.emit(t, agent.Event{Kind: agent.EvTurnEnd})
	e.send(id, "and now", "")
	if s := parent.sent(); len(s) != 3 || hasBlock(s[2:], k.ID, "r1") {
		t.Fatalf("a third delivery: %v", s)
	}
	if !e.sub(id, k.ID).AskWaiting {
		t.Fatal("the ask closed on its own")
	}
}

// An orchestrator that cannot be steered is handed the block when its turn ends.
func TestSubAskWaitsForTheTurnEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent := e.startSpawnParent()
	k, pk := e.child(id, "", "pick")
	e.subAsk(pk, "r1")
	if len(parent.sent()) != 1 {
		t.Fatalf("sends %d", len(parent.sent()))
	}
	parent.emit(t, agent.Event{Kind: agent.EvTurnEnd})
	e.m.handoffs.Wait()
	if s := parent.sent(); len(s) != 2 || !hasBlock(s[1:], k.ID, "r1") {
		t.Fatalf("sends %v", s)
	}
}

// A subagent that started the asker is its orchestrator: the block goes to it, and only it answers.
func TestSubAskNestedOrchestrator(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent := e.nested(2)
	l, pl := e.child(id, "", "lead")
	k, pk := e.child(id, l.ID, "chunk")
	e.finish(pl, "")
	if s := e.sub(id, l.ID); !s.Waiting {
		t.Fatalf("the lead does not wait: %+v", s)
	}
	e.subAsk(pk, "r1")
	e.m.handoffs.Wait()
	if s := pl.sent(); len(s) != 2 || !hasBlock(s[1:], k.ID, "r1") {
		t.Fatalf("the lead's messages: %v", s)
	}
	if len(parent.sent()) != 1 || itemsOfKind(e.items(id), "ask") != 0 {
		t.Fatalf("the chat's agent was involved: %d sends", len(parent.sent()))
	}
	if _, err := e.m.AnswerSubagentBy(id, "", k.ID, "r1", bothAnswers); err != ErrNotStarterAnswer {
		t.Fatalf("the chat's agent answered a subagent it did not start: %v", err)
	}
	if _, err := e.m.AnswerSubagentBy(id, l.ID, k.ID, "r1", bothAnswers); err != nil {
		t.Fatal(err)
	}
	if got := pk.replies(); len(got) != 1 || got[0].id != "r1" {
		t.Fatalf("replies %+v", got)
	}
}

// The ask closes unanswered when its subagent is stopped: a later answer is an error, and a waiting
// ask_user call returns the closed error.
func TestSubAskClosedWithTheSubagent(t *testing.T) {
	old := askPoll
	askPoll = 10 * time.Millisecond
	defer func() { askPoll = old }()
	e := newEnv(t)
	id, parent := e.idleParent()
	k, pk := e.child(id, "", "pick")
	res := make(chan askResult, 1)
	go func() {
		text, err := e.m.AskByTool(id, k.ID, askQs)
		res <- askResult{text, err}
	}()
	waitFor(t, "the block", func() bool { return len(parent.sent()) == 2 })
	ask := between(parent.sent()[1][0].Text, "<ask-id>", "</ask-id>")
	e.subAsk(pk, "r2")
	if err := e.m.StopSubagentBy(id, "", k.ID); err != nil {
		t.Fatal(err)
	}
	if r := getAsk(t, res); r.err == nil || r.err.Error() != AskClosedText {
		t.Fatalf("result %+v", r)
	}
	for _, a := range []string{ask, "r2"} {
		if _, err := e.m.AnswerSubagentBy(id, "", k.ID, a, bothAnswers); err != ErrNoSubAsk {
			t.Fatalf("answer for %s after the stop: %v", a, err)
		}
	}
	for _, it := range e.subItems(id, k.ID) {
		if it.Kind == "ask" && it.Decided != "closed" {
			t.Fatalf("card %+v", it)
		}
	}
	e.m.handoffs.Wait()
}

// A message to a subagent with an open ask skips the ask, then delivers the message.
func TestSubAskSkippedByAMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.steerable()
	id, _ := e.idleParent()
	k, pk := e.child(id, "", "pick")
	e.subAsk(pk, "r1")
	e.m.handoffs.Wait()
	if _, err := e.m.MessageSubagentBy(id, "", k.ID, "use red"); err != nil {
		t.Fatal(err)
	}
	if got := pk.replies(); len(got) != 1 || got[0].skip != agent.SkipReplied {
		t.Fatalf("replies %+v", got)
	}
	if st := pk.steered(); len(st) != 1 || st[0][0].Text != orchestratorMessageBlock("use red") {
		t.Fatalf("steered %v", st)
	}
	for _, it := range e.subItems(id, k.ID) {
		if it.Kind == "ask" && it.Decided != "replied" {
			t.Fatalf("card %+v", it)
		}
	}
	if e.sub(id, k.ID).AskWaiting {
		t.Fatal("the row still waits")
	}
}

// answer_subagent text of ask_user's reply when a message skipped it.
func TestSubAskToolSkippedByAMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.steerable()
	id, parent := e.idleParent()
	k, _ := e.child(id, "", "pick")
	res := make(chan askResult, 1)
	go func() {
		text, err := e.m.AskByTool(id, k.ID, askQs)
		res <- askResult{text, err}
	}()
	waitFor(t, "the block", func() bool { return len(parent.sent()) == 2 })
	if _, err := e.m.MessageSubagentBy(id, "", k.ID, "use red"); err != nil {
		t.Fatal(err)
	}
	if r := getAsk(t, res); r.err != nil || r.text != askRepliedOrchText {
		t.Fatalf("result %+v", r)
	}
}
