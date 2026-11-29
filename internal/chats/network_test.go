package chats

import (
	"errors"
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

func (e *env) networkSetting(v string) {
	e.t.Helper()
	if err := e.m.Store.Update(func(s *model.State) error { s.Settings.CodexWorkerNetwork = v; return nil }); err != nil {
		e.t.Fatal(err)
	}
}

// With the setting at never (the default) a request for network is refused and nothing starts; a
// subagent without the request is as before.
func TestSpawnNetworkRefusedWhileNever(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	codex := &fakeSpawner{}
	e.m.Spawners[model.Codex] = codex
	id, _ := e.idleParent()
	for _, v := range []string{"", model.NetworkNever} {
		e.networkSetting(v)
		_, err := e.m.SpawnSubagent(id, SpawnSubRequest{Prompt: "x", Kind: model.Codex, Network: true})
		if !errors.Is(err, ErrNetworkNever) || !strings.Contains(err.Error(), "Codex worker network") {
			t.Fatalf("setting %q: %v", v, err)
		}
	}
	if codex.count() != 0 || len(e.subs(id)) != 0 {
		t.Fatalf("a refused spawn left %d processes and %d records", codex.count(), len(e.subs(id)))
	}
	sa := e.spawn(id, SpawnSubRequest{Prompt: "x", Kind: model.Codex})
	if c := waitChild(t, codex, 1); c.opts.Network || sa.Network {
		t.Fatalf("a worker without the request has network: %+v", c.opts)
	}
}

// With "any host" the request is honoured, recorded, and the process is started with it; another
// worker of the same chat, without the request, is not.
func TestSpawnNetworkHonoured(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	codex := &fakeSpawner{}
	e.m.Spawners[model.Codex] = codex
	id, _ := e.idleParent()
	e.networkSetting(model.NetworkAny)
	sa := e.spawn(id, SpawnSubRequest{Prompt: "x", Description: "a", Kind: model.Codex, Network: true})
	e.spawn(id, SpawnSubRequest{Prompt: "y", Description: "b", Kind: model.Codex})
	waitFor(t, "both processes", func() bool { return codex.count() == 2 })
	codex.mu.Lock()
	a, b := codex.agents[0], codex.agents[1]
	codex.mu.Unlock()
	if !sa.Network || !a.opts.Network || b.opts.Network {
		t.Fatalf("network: record %v, with %v, without %v", sa.Network, a.opts.Network, b.opts.Network)
	}
	if got := e.sub(id, sa.ID); !got.Network || e.subFile(id, sa.ID) != got {
		t.Fatalf("the record: %+v", got)
	}
}

// network: true for an agent other than Codex is refused.
func TestSpawnNetworkRefusedForOtherAgents(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, _ := e.idleParent()
	e.networkSetting(model.NetworkAny)
	_, err := e.m.SpawnSubagent(id, SpawnSubRequest{Prompt: "x", Kind: model.Claude, Network: true})
	if err == nil || !strings.Contains(err.Error(), "only for Codex") {
		t.Fatalf("claude with network: %v", err)
	}
	if e.claude.count() != 1 || len(e.subs(id)) != 0 { // the chat's own process alone
		t.Fatal("a refused spawn started something")
	}
}

// The setting turned to never while a worker with network runs: it keeps running, its resume is
// refused, and a resume with the setting at any host keeps the network.
func TestNetworkResumeIsRecheckedAgainstTheSetting(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	codex := &fakeSpawner{}
	e.m.Spawners[model.Codex] = codex
	id, _ := e.idleParent()
	e.networkSetting(model.NetworkAny)
	sa := e.spawn(id, SpawnSubRequest{Prompt: "x", Kind: model.Codex, Network: true})
	w := waitChild(t, codex, 1)
	w.emit(t, agent.Event{Kind: agent.EvSession, SessionID: "thread-1"}) // Codex reports its session
	e.networkSetting(model.NetworkNever)
	if s := e.sub(id, sa.ID); s.Status != model.SubRunning {
		t.Fatalf("the running worker was touched: %+v", s)
	}
	if err := e.m.StopSubagent(id, sa.ID); err != nil {
		t.Fatal(err)
	}
	closed(t, "the worker", w)
	if _, err := e.m.ResumeSubagent(id, sa.ID); !errors.Is(err, ErrNetworkNever) {
		t.Fatalf("resume under never: %v", err)
	}
	if _, err := e.m.MessageSubagentBy(id, "", sa.ID, "go"); !errors.Is(err, ErrNetworkNever) {
		t.Fatalf("message under never: %v", err)
	}
	if s := e.sub(id, sa.ID); s.Status != model.SubStopped {
		t.Fatalf("a refused resume changed it: %+v", s)
	}
	e.networkSetting(model.NetworkAny)
	if _, err := e.m.ResumeSubagent(id, sa.ID); err != nil {
		t.Fatal(err)
	}
	n := waitChild(t, codex, 2)
	if !n.opts.Network {
		t.Fatalf("the resumed worker lost its network: %+v", n.opts)
	}
}
