package chats

import (
	"strings"
	"testing"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

// The wait for a plan limit (limitwait.go). The managers' clock stands still, and the timers run on
// the real one, so a reset 150 ms after "now" is a wait of 150 ms.

const limErr = "You've hit your limit"

func limFail() agent.Event {
	return agent.Event{Kind: agent.EvTurnEnd, Error: limErr, Temporary: agent.TempRate}
}

// limitIn makes the binding limit of every agent reset d after the managers' clock, with no margin.
func (e *env) limitIn(d time.Duration) {
	e.m.limitMargin = 0
	e.m.LimitReset = func(model.AgentKind) (time.Time, string) { return e.m.now().Add(d), "Current session" }
}

// limSubFail ends the turn of a subagent's process a at a plan limit.
func limSubFail(t *testing.T, a *fakeAgent) {
	t.Helper()
	select {
	case a.ch <- limFail():
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not take the failure")
	}
}

func TestChatWaitsOutAPlanLimitWithoutSpendingAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e) // an ordinary retry would wait an hour
	e.limitIn(150 * time.Millisecond)
	id, p1 := e.retryChat()
	p1.emit(t, limFail())

	v := e.view(id)
	if v.Status != model.StatusRetrying || !v.Retry.Limit || v.Retry.Kind != "rate_limit" || v.Retry.At != testNow+150 {
		t.Fatalf("view %+v", v)
	}
	if got := notes(e.items(id), "error"); len(got) != 1 || !strings.Contains(got[0], "Usage limit reached") || !strings.Contains(got[0], "Current session") {
		t.Fatalf("notes %q", got)
	}
	if s := e.rcState(id); s.attempt != 0 || !s.turnActive {
		t.Fatalf("state %+v: no attempt is spent", s)
	}
	closed(t, "the first process", p1)

	p2 := rcWaitProcess(t, e, 2)
	waitFor(t, "the carry-on message", func() bool { return len(p2.sent()) == 1 })
	if msg := p2.sent()[0]; !p2.opts.Resume || len(msg) == 0 || !strings.Contains(texts(msg)[len(msg)-1], "carry on") {
		t.Fatalf("message %q", texts(msg))
	}
	p2.emit(t, agent.Event{Kind: agent.EvText, Text: "back"})
	if s := e.rcState(id); s.retrying {
		t.Fatalf("still retrying after the reply: %+v", s)
	}
}

func TestChatLimitWaitAgainWhenTheLimitIsHitAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(80 * time.Millisecond)
	id, p1 := e.retryChat()
	p1.emit(t, limFail())
	p2 := rcWaitProcess(t, e, 2)
	waitFor(t, "the message", func() bool { return len(p2.sent()) == 1 })
	p2.emit(t, limFail()) // reset not really over: waits again, still no attempt spent
	p3 := rcWaitProcess(t, e, 3)
	waitFor(t, "the message", func() bool { return len(p3.sent()) == 1 })
	if s := e.rcState(id); s.attempt != 0 {
		t.Fatalf("attempts spent: %+v", s)
	}
}

func TestPlanLimitWithoutKnownResetIsRetriedAsToday(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.m.LimitReset = func(model.AgentKind) (time.Time, string) { return time.Time{}, "" }
	id, p1 := e.retryChat()
	p1.emit(t, limFail())
	v := e.view(id)
	if v.Status != model.StatusRetrying || v.Retry.Limit || v.Retry.Attempt != 1 || v.Retry.At != testNow+time.Hour.Milliseconds() {
		t.Fatalf("view %+v", v)
	}
}

func TestPlanLimitPastTheBoundEndsTheChatTurnNamingTheReset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(13 * time.Hour)
	id, p1 := e.retryChat()
	p1.emit(t, limFail())
	v := e.view(id)
	if v.Status == model.StatusRetrying || v.Retry.Attempt != 0 {
		t.Fatalf("view %+v", v)
	}
	got := notes(e.items(id), "error")
	if len(got) != 1 || !strings.Contains(got[0], limErr) || !strings.Contains(got[0], "resets at") || !strings.Contains(got[0], "too late") {
		t.Fatalf("notes %q", got)
	}
}

func TestSubagentWaitsOutAPlanLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(150 * time.Millisecond)
	id, _ := e.nested(2)
	l, pl := e.child(id, "", "lead")

	limSubFail(t, pl)
	got := e.rsWaitSub(id, l.ID, "the limit wait", func(s model.Subagent) bool { return s.Retry.Limit })
	if got.Status != model.SubRunning || got.Retry.At != testNow+150 || got.Retry.Kind != "rate_limit" {
		t.Fatalf("record %+v", got)
	}
	if f := e.subFile(id, l.ID); f.Retry != got.Retry {
		t.Fatalf("subagent.json %+v", f)
	}
	if w := e.rsWait(id, l.ID); w == nil || w.attempt != 0 {
		t.Fatalf("wait %+v", w)
	}
	n := waitChild(t, e.claude, 3)
	waitFor(t, "the message", func() bool { return len(n.sent()) == 1 })
	n.emit(t, agent.Event{Kind: agent.EvText, Text: "carrying on"})
	e.finish(n, "lead report")
	waitFor(t, "completion", func() bool { return e.sub(id, l.ID).Status == model.SubCompleted })
}

func TestSubagentPlanLimitPastTheBoundPausesNamingTheReset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(13 * time.Hour)
	id, _ := e.nested(2)
	l, pl := e.child(id, "", "lead")
	limSubFail(t, pl)
	got := e.rsWaitSub(id, l.ID, "the pause", func(s model.Subagent) bool { return s.Status == model.SubPaused })
	if got.Cause != model.CauseLimitTooLong || !strings.Contains(got.Error, "resets at") || got.Retry != (model.Retry{}) {
		t.Fatalf("record %+v", got)
	}
	if why := whyText(got); !strings.Contains(why, "too late") {
		t.Fatalf("why %q", why)
	}
}

func TestSubagentLimitWaitSurvivesARestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(time.Hour) // far off when the server stops
	id, _ := e.nested(2)
	l, pl := e.child(id, "", "lead")
	limSubFail(t, pl)
	e.rsWaitSub(id, l.ID, "the limit wait", func(s model.Subagent) bool { return s.Retry.Limit })

	e.m.Shutdown()
	if f := e.subFile(id, l.ID); f.Status != model.SubRunning || !f.Retry.Limit {
		t.Fatalf("subagent.json after Shutdown: %+v", f)
	}
	e.boot()
	e.clock.Store(testNow + 2*time.Hour.Milliseconds()) // the reset has passed when it comes up
	e.m.limitMargin = 0
	e.m.ResumeLimitWaits()
	n := waitChild(t, e.claude, 1)
	waitFor(t, "the retry's message", func() bool { return len(n.sent()) == 1 })
	if !n.opts.Resume || n.opts.SessionID != l.Session || l.Session == "" {
		t.Fatalf("the retry: %+v", n.opts)
	}
	if s := e.sub(id, l.ID); s.Status != model.SubRunning {
		t.Fatalf("record %+v", s)
	}
}

func TestChatLimitWaitSurvivesARestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(time.Hour)
	id, p1 := e.retryChat()
	p1.emit(t, limFail())
	e.m.Shutdown()
	e.boot()
	if v := e.view(id); v.Status != model.StatusRetrying || !v.Retry.Limit {
		t.Fatalf("before the load %+v", v)
	}
	e.clock.Store(testNow + 2*time.Hour.Milliseconds())
	e.m.ResumeLimitWaits()
	n := waitChild(t, e.claude, 1)
	waitFor(t, "the retry's message", func() bool { return len(n.sent()) == 1 })
	if !n.opts.Resume {
		t.Fatalf("the retry: %+v", n.opts)
	}
}

func TestRetryNowEndsALimitWaitAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(time.Hour)
	id, _ := e.nested(2)
	l, pl := e.child(id, "", "lead")
	limSubFail(t, pl)
	e.rsWaitSub(id, l.ID, "the limit wait", func(s model.Subagent) bool { return s.Retry.Limit })
	if err := e.m.RetryNow(id, "", l.ID); err != nil {
		t.Fatal(err)
	}
	n := waitChild(t, e.claude, 3)
	waitFor(t, "the message", func() bool { return len(n.sent()) == 1 })
	if err := e.m.RetryNow(id, "", l.ID); err == nil {
		t.Fatal("nothing waits any more")
	}
}

func TestStopCancelsALimitWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hourRetries(e)
	e.limitIn(200 * time.Millisecond)
	id, p1 := e.retryChat()
	p1.emit(t, limFail())
	if err := e.m.InterruptOf(id, ""); err != nil {
		t.Fatal(err)
	}
	e.rsNoSpawn(1)
	if s := e.rcState(id); s.retrying {
		t.Fatalf("still retrying: %+v", s)
	}
}
