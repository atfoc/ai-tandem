package aliases_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"ai-whiteboard/internal/aliases"
	"ai-whiteboard/internal/container"
	"ai-whiteboard/internal/gitworker"
)

// Every account container has the pool of Git worker clones, which no account lists.
func TestEveryContainerMountsThePoolOfGitWorkerClones(t *testing.T) {
	e := newSvc(t)
	m := e.folder()
	v := e.add("Work", m)
	e.start(v)
	pool := gitworker.PoolDir(e.root)
	if got, _ := e.cont.Spec(v.ID); len(got.Mounts) != 2 || got.Mounts[1] != pool {
		t.Fatalf("container mounts %v, want the account's folder and %s", got.Mounts, pool)
	}
	if got := e.viewOf(v.ID); len(got.Mounts) != 1 || got.RestartNeeded {
		t.Fatalf("view mounts %v, restart needed %v: the pool is not one the person added", got.Mounts, got.RestartNeeded)
	}
	clone := filepath.Join(pool, "worker-1")
	if err := e.svc.CheckFolder(v.Kind, clone); err != nil {
		t.Errorf("CheckFolder of a clone: %v", err)
	}
	if _, err := e.svc.RunnerFor(v.Kind).Command(context.Background(), clone, nil, []string{"true"}); err != nil {
		t.Errorf("a command in a clone: %v", err)
	}
}

// A container made before the pool was mounted is refused a Git worker with the restart sentence
// and is shown as needing a restart.
func TestOldContainerNeedsARestartForAGitWorker(t *testing.T) {
	root := t.TempDir()
	st, err := aliases.OpenStore(root, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	e := newSvc(t, func(o *aliases.Options) { o.Root, o.Store = root, st })
	e.root = root
	m := e.folder()
	v := e.add("Work", m)
	a, _ := st.Get(v.ID)
	a.Applied = &aliases.Applied{Image: container.DefaultImage(), Default: true, Mounts: []string{m}}
	if err := st.Put(a); err != nil {
		t.Fatal(err)
	}
	old := a.Spec(root)
	old.Mounts = []string{m}
	e.cont.SetState(v.ID, container.StateRunning, old)

	// A command in the account's own folder finds the container running.
	if _, err := e.svc.RunnerFor(v.Kind).Command(context.Background(), m, nil, []string{"true"}); err != nil {
		t.Fatalf("Command: %v", err)
	}
	clone := filepath.Join(gitworker.PoolDir(root), "worker-1")
	err = e.svc.CheckFolder(v.Kind, clone)
	var me *aliases.MountError
	if !errors.As(err, &me) || !me.Pending || me.Error() != "Restart Work to use this folder" {
		t.Fatalf("CheckFolder of a clone = %v, want the restart sentence", err)
	}
	if _, err := e.svc.RunnerFor(v.Kind).Command(context.Background(), clone, nil, []string{"true"}); !errors.As(err, &me) || !me.Pending {
		t.Fatalf("a command in a clone: %v", err)
	}
	if got := e.viewOf(v.ID); !got.RestartNeeded {
		t.Fatal("the account does not show that it needs a restart")
	}
}
