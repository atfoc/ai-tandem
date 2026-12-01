package chats

import (
	"strings"
	"testing"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

// askResult is what AskByTool returned.
type askResult struct {
	text string
	err  error
}

var askQs = []agent.AskQuestion{
	{Header: "Color", Question: "Which color?", Options: []agent.AskOption{{Label: "red"}, {Label: "blue"}}},
	{Header: "Extras", Question: "Which extras?", MultiSelect: true, Options: []agent.AskOption{{Label: "a"}, {Label: "b"}}},
}

// startAsk runs ask_user for the chat's agent in the background and waits for its card.
func startAsk(t *testing.T, e *env, id string) (chan askResult, model.Item) {
	t.Helper()
	res := make(chan askResult, 1)
	go func() {
		text, err := e.m.AskByTool(id, "", askQs)
		res <- askResult{text, err}
	}()
	var card model.Item
	waitFor(t, "the ask card", func() bool {
		for _, it := range e.items(id) {
			if it.Kind == "ask" && it.Decided == "" {
				card = it
				return true
			}
		}
		return false
	})
	return res, card
}

func getAsk(t *testing.T, res chan askResult) askResult {
	t.Helper()
	select {
	case r := <-res:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("ask_user did not return")
	}
	return askResult{}
}

func TestAskByToolAnswered(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	v := e.create(model.Claude, gOne, "")
	e.send(v.ID, "go", "")
	res, card := startAsk(t, e, v.ID)
	if st := e.view(v.ID).Status; st != model.StatusApproval {
		t.Fatalf("status with an open ask %q", st)
	}
	select {
	case r := <-res:
		t.Fatalf("returned before an answer: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	err := e.m.AnswerAsk(v.ID, "", "", card.RequestID, AskReply{Answers: []agent.AskAnswer{{Picked: []string{"red"}}, {Picked: []string{"a", "b"}, Own: "c"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := getAsk(t, res)
	want := "Q: Which color?\nA: red\nQ: Which extras?\nA: a, b, c"
	if r.err != nil || r.text != want {
		t.Fatalf("result %+v, want %q", r, want)
	}
	if st := e.view(v.ID).Status; st == model.StatusApproval {
		t.Fatal("still in approval after the answer")
	}
	if err := e.m.AnswerAsk(v.ID, "", "", card.RequestID, AskReply{Skip: true}); err != ErrNoRequest {
		t.Fatalf("answering twice: %v", err)
	}
}

func TestAskByToolSkipped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	v := e.create(model.Claude, gOne, "")
	e.send(v.ID, "go", "")
	res, card := startAsk(t, e, v.ID)
	if err := e.m.AnswerAsk(v.ID, "", "", card.RequestID, AskReply{Skip: true}); err != nil {
		t.Fatal(err)
	}
	if r := getAsk(t, res); r.err != nil || r.text != askSkippedText {
		t.Fatalf("result %+v", r)
	}
}

func TestAskByToolRepliedInChat(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	v := e.create(model.Claude, gOne, "")
	e.send(v.ID, "go", "")
	res, _ := startAsk(t, e, v.ID)
	if _, err := e.m.SubmitPrompt(v.ID, "", QueueDelivery, Message{Text: "never mind, do X"}); err != nil {
		t.Fatal(err)
	}
	r := getAsk(t, res)
	if r.err != nil || !strings.Contains(r.text, "replied in the chat") {
		t.Fatalf("result %+v", r)
	}
}

func TestAskByToolClosedWithTheTurn(t *testing.T) {
	old := askPoll
	askPoll = 10 * time.Millisecond
	defer func() { askPoll = old }()
	e := newEnv(t)
	v := e.create(model.Claude, gOne, "")
	e.send(v.ID, "go", "")
	a := e.claude.last(t)
	res, _ := startAsk(t, e, v.ID)
	a.emit(t, agent.Event{Kind: agent.EvTurnEnd})
	r := getAsk(t, res)
	if r.err == nil || r.err.Error() != AskClosedText {
		t.Fatalf("result %+v", r)
	}
}

func TestAskByToolSubagentNeedsARunningSubagent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	v := e.create(model.Claude, gOne, "")
	// No such subagent: the ask is not raised, and is no card in front of the person.
	if _, err := e.m.AskByTool(v.ID, "s1", askQs); err == nil || err.Error() != AskClosedText {
		t.Fatalf("%v", err)
	}
	if kinds := e.items(v.ID); len(kinds) != 0 {
		t.Fatalf("items %v", kinds)
	}
	if _, err := e.m.AskByTool(v.ID, "", nil); err == nil {
		t.Fatal("no questions accepted")
	}
}
