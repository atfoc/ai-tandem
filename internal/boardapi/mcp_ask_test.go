package boardapi

import (
	"strings"
	"testing"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/chats"
	"ai-whiteboard/internal/model"
)

const askArgs = `{"questions":[{"header":"Color","question":"Which color?","options":[{"label":"red"},{"label":"blue"}]}]}`

// ask_user is listed to pi and Cursor, and to nobody else: Claude and Codex have a native ask tool.
func TestAskToolListedOnlyForPiAndCursor(t *testing.T) {
	e := newEnv(t)
	for _, kind := range []model.AgentKind{model.Claude, model.Codex, model.Cursor, model.Pi} {
		_, tok := e.createChat(kind)
		listed := false
		for _, n := range e.listNames(tok) {
			listed = listed || n == "ask_user"
		}
		if want := kind == model.Pi || kind == model.Cursor; listed != want {
			t.Errorf("%s: ask_user listed %v, want %v", kind, listed, want)
		}
		if kind == model.Claude || kind == model.Codex {
			if text, isErr, _ := e.toolsCall(tok, "ask_user", askArgs); !isErr || !strings.Contains(text, "unknown tool") {
				t.Errorf("%s calling ask_user: %q, %v", kind, text, isErr)
			}
		}
	}
}

func TestAskToolBadArguments(t *testing.T) {
	e := newEnv(t)
	_, tok := e.createChat(model.Pi)
	for _, args := range []string{`{}`, `{"questions":[]}`, `{"questions":[{"question":""}]}`,
		`{"questions":[{"question":"q","options":[{"label":"1"},{"label":"2"},{"label":"3"},{"label":"4"},{"label":"5"}]}]}`} {
		if text, isErr, _ := e.toolsCall(tok, "ask_user", args); !isErr || text == "" {
			t.Errorf("%s: %q, %v", args, text, isErr)
		}
	}
}

// A call waits for the person and returns the answers as text.
func TestAskToolBlocksUntilAnswered(t *testing.T) {
	e := newEnv(t)
	id, tok := e.createChat(model.Pi)
	type res struct {
		text  string
		isErr bool
	}
	out := make(chan res, 1)
	go func() {
		text, isErr, _ := e.toolsCall(tok, "ask_user", askArgs)
		out <- res{text, isErr}
	}()
	var card model.Item
	deadline := time.Now().Add(5 * time.Second)
	for card.RequestID == "" && time.Now().Before(deadline) {
		_, items, _, _ := e.relay.Chats.Items(id)
		for _, it := range items {
			if it.Kind == "ask" && it.Decided == "" {
				card = it
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if card.RequestID == "" {
		t.Fatal("no ask card")
	}
	select {
	case r := <-out:
		t.Fatalf("returned before an answer: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	if err := e.relay.Chats.AnswerAsk(id, "", "", card.RequestID, chats.AskReply{Answers: []agent.AskAnswer{{Picked: []string{"blue"}}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-out:
		if r.isErr || r.text != "Q: Which color?\nA: blue" {
			t.Fatalf("result %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no result after the answer")
	}
}
