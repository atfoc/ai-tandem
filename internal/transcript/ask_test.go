package transcript

import (
	"path/filepath"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

func TestAskLifecycle(t *testing.T) {
	tr := New(filepath.Join(t.TempDir(), "items.jsonl"))
	tr.Apply(agent.Event{Kind: agent.EvAskRequest, PermID: "r1", Input: []byte(`[{"question":"Colour?"}]`)})
	if st, _ := tr.Status(); st != model.StatusApproval || !tr.AskOpen("", "r1") {
		t.Fatalf("ask should be open in approval, got %v", st)
	}
	if len(tr.OpenAsks()) != 1 {
		t.Fatal("OpenAsks")
	}
	tr.Answered("", "r1", "answered", []model.Answer{{Picked: []string{"Red"}}})
	if tr.AskOpen("", "r1") {
		t.Fatal("still open")
	}
	_, items := tr.Snapshot()
	if it := items[0]; it.Kind != "ask" || it.Decided != "answered" || it.Answers[0].Picked[0] != "Red" {
		t.Fatalf("item: %+v", it)
	}
	// a turn end closes an open ask
	tr.Apply(agent.Event{Kind: agent.EvAskRequest, PermID: "r2", Input: []byte(`[{"question":"Q"}]`)})
	tr.Apply(agent.Event{Kind: agent.EvTurnEnd})
	_, items = tr.Snapshot()
	if items[1].Decided != "closed" {
		t.Fatalf("want closed, got %q", items[1].Decided)
	}
}
