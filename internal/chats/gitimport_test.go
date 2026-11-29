package chats

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/gitworker"
	"ai-whiteboard/internal/model"
)

// runGit runs git in dir with a fixed identity; a failure is fatal.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=Worker Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitWorker starts a Codex Git worker of an idle chat whose folder is a linked worktree of a
// repository with one commit, as the chat's folder is in use. It returns the chat, the parent's
// process, the worker's record and process, and the commit the clone starts at.
func gitWorker(t *testing.T, e *env) (id string, parent *fakeAgent, sa model.Subagent, child *fakeAgent, base string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required to provision a worker")
	}
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "Base")
	runGit(t, repo, "worktree", "add", "-q", "--detach", e.cwd)
	base = runGit(t, e.cwd, "rev-parse", "HEAD")
	codex := &fakeSpawner{}
	e.m.Spawners[model.Codex] = codex
	id, parent = e.idleParent()
	sa = e.spawn(id, SpawnSubRequest{Prompt: "make a commit", Kind: model.Codex, Git: true})
	child = waitChild(t, codex, 1)
	return id, parent, sa, child, base
}

// commitInClone makes a commit on a new branch of the worker's clone.
func commitInClone(t *testing.T, clone, branch, file string) string {
	t.Helper()
	runGit(t, clone, "switch", "-q", "-c", branch)
	if err := os.WriteFile(filepath.Join(clone, file), []byte(branch+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, clone, "add", "--", file)
	runGit(t, clone, "commit", "-q", "-m", "worker "+file)
	return runGit(t, clone, "rev-parse", "HEAD")
}

// resultBlock waits for the parent to be handed a message after n messages, and returns its block.
func resultBlock(t *testing.T, parent *fakeAgent, n int) string {
	t.Helper()
	waitFor(t, "the result to reach the parent", func() bool { return len(parent.sent()) > n })
	sent := parent.sent()
	if len(sent[n]) == 0 {
		t.Fatalf("empty delivery %+v", sent[n])
	}
	return sent[n][0].Text
}

func TestGitWorkerResultNamesItsBranchesNotItsClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, base := gitWorker(t, e)
	tip := commitInClone(t, sa.GitWorkspace.Path, "worker-branch", "worker.txt")
	before := len(parent.sent())
	e.finish(child, "committed")

	block := resultBlock(t, parent, before)
	for _, want := range []string{
		"<status>completed</status>", "<report>committed</report>",
		"<git-base>" + base + "</git-base>",
		"<name>tandem/" + sa.ID + "/worker-branch</name>",
		"<tip>" + tip + "</tip>", "<commits>1</commits>",
		"Its branches are in the source repository under the names above",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("block lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, sa.GitWorkspace.Path) || strings.Contains(block, "git-workspace") {
		t.Fatalf("the result gives the clone:\n%s", block)
	}
	rec := e.subFile(id, sa.ID)
	if rec.Import == nil || len(rec.Import.Branches) != 1 || rec.Import.Branches[0].Tip != tip {
		t.Fatalf("record import %+v", rec.Import)
	}
	if got := runGit(t, e.cwd, "rev-parse", "refs/heads/tandem/"+sa.ID+"/worker-branch"); got != tip {
		t.Fatalf("source branch at %s, want %s", got, tip)
	}
}

func TestGitWorkerResultWaitsForItsImport(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, _ := gitWorker(t, e)
	commitInClone(t, sa.GitWorkspace.Path, "held", "held.txt")

	entered := make(chan struct{})
	release := make(chan struct{})
	e.m.importClone = func(root string, b model.GitWorkspace, sid string) (model.GitImport, error) {
		close(entered)
		<-release
		return gitworker.Import(root, b, sid)
	}
	before := len(parent.sent())
	e.finish(child, "done")
	<-entered

	// The worker has ended, but its branches are not in the repository yet: its result waits, and
	// the parent is not told of it.
	if got := e.subFile(id, sa.ID).Status; got != model.SubCompleted {
		t.Fatalf("status %s while importing, want completed", got)
	}
	if n := len(parent.sent()); n != before {
		t.Fatalf("parent handed %d messages while the branches were being imported", n-before)
	}
	close(release)

	block := resultBlock(t, parent, before)
	if !strings.Contains(block, "<name>tandem/"+sa.ID+"/held</name>") {
		t.Fatalf("result does not name the imported branch:\n%s", block)
	}
}

func TestStoppedGitWorkerIsImportedWithoutAResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, _, _ := gitWorker(t, e)
	commitInClone(t, sa.GitWorkspace.Path, "stopped", "stopped.txt")
	before := len(parent.sent())
	if err := e.m.StopSubagent(id, sa.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the import of the stopped worker", func() bool {
		rec := e.subFile(id, sa.ID)
		return rec.Import != nil && len(rec.Import.Branches) == 1
	})
	if n := len(parent.sent()); n != before {
		t.Fatalf("a stop the parent asked for handed a result (%d messages)", n-before)
	}
	if got := e.subFile(id, sa.ID).Status; got != model.SubStopped {
		t.Fatalf("status %s, want stopped", got)
	}
}

func TestGitWorkerFailedImportKeepsTheReportAndNotTheClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	commitInClone(t, clone, "lost", "lost.txt")
	// The clone is moved away: nothing can be imported from it, and the result must still come.
	if err := os.Rename(clone, clone+"-moved"); err != nil {
		t.Fatal(err)
	}
	before := len(parent.sent())
	e.finish(child, "wrote the file")

	block := resultBlock(t, parent, before)
	for _, want := range []string{"<report>wrote the file</report>", "<status>completed</status>", "did not fully succeed"} {
		if !strings.Contains(block, want) {
			t.Fatalf("block lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, clone) {
		t.Fatalf("the result gives the clone's path:\n%s", block)
	}
	rec := e.subFile(id, sa.ID)
	if rec.Import == nil || rec.Import.Error == "" {
		t.Fatalf("record does not say the import failed: %+v", rec.Import)
	}
}

func TestGitWorkerRunEndedByShutdownIsImported(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, _, sa, _, _ := gitWorker(t, e)
	tip := commitInClone(t, sa.GitWorkspace.Path, "cut", "cut.txt")
	e.m.Shutdown() // the run ends as the server stops; Shutdown waits for the import
	rec := e.subFile(id, sa.ID)
	if rec.Import == nil || len(rec.Import.Branches) != 1 || rec.Import.Branches[0].Tip != tip {
		t.Fatalf("record import after shutdown %+v", rec.Import)
	}
}

func TestResultBlockGivesNoCloneFolder(t *testing.T) {
	t.Parallel()
	sa := model.Subagent{
		ID: "abc123", Status: model.SubCompleted,
		GitWorkspace: model.GitWorkspace{Path: "/state-workers/codex-9", Base: "1111111111111111111111111111111111111111"},
		Import: &model.GitImport{
			Branches:    []model.ImportedBranch{{Name: "tandem/abc123/feature", Tip: "2222222222222222222222222222222222222222", Commits: 3}},
			Uncommitted: true,
			Error:       `branch "x": cannot lock ref "refs/heads/tandem/abc123/x"`,
		},
	}
	block := resultsBlock([]model.Subagent{sa}, 0, false, false)
	if strings.Contains(block, "codex-9") || strings.Contains(block, "git-workspace") {
		t.Fatalf("the block gives the clone:\n%s", block)
	}
	for _, want := range []string{
		"<git-base>1111111111111111111111111111111111111111</git-base>",
		"<name>tandem/abc123/feature</name>", "<commits>3</commits>",
		"left uncommitted changes", "did not fully succeed",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("block lacks %q:\n%s", want, block)
		}
	}
}

func TestMergeBranchesKeepsWhatWasImportedBefore(t *testing.T) {
	t.Parallel()
	prev := []model.ImportedBranch{{Name: "tandem/s/a", Tip: "1", Commits: 1}, {Name: "tandem/s/b", Tip: "2", Commits: 2}}
	got := mergeBranches(prev, []model.ImportedBranch{{Name: "tandem/s/b", Tip: "3", Commits: 4}, {Name: "tandem/s/c", Tip: "4", Commits: 1}})
	want := []model.ImportedBranch{
		{Name: "tandem/s/a", Tip: "1", Commits: 1}, // the worker deleted it later: still at its last import
		{Name: "tandem/s/b", Tip: "3", Commits: 4}, // moved to its new tip
		{Name: "tandem/s/c", Tip: "4", Commits: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("merged %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("merged[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if mergeBranches(nil, nil) != nil {
		t.Fatal("no branches should be nil")
	}
}

// setRemoveClones sets the switch of Settings that removes a deleted chat's worker clones.
func setRemoveClones(t *testing.T, e *env, on bool) {
	t.Helper()
	if err := e.st.Update(func(s *model.State) error {
		s.Settings.RemoveWorkerClones = on
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// clonePresent reports whether the clone folder is still there.
func clonePresent(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestDeletedChatRemovesItsClonesWhenSwitchIsOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	setRemoveClones(t, e, true)
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	tip := commitInClone(t, clone, "done", "done.txt")
	before := len(parent.sent())
	e.finish(child, "done")
	resultBlock(t, parent, before)

	if err := e.m.Delete(id); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if clonePresent(t, clone) {
		t.Fatal("the clone of a deleted chat is still there with the switch on")
	}
	if got := runGit(t, e.cwd, "rev-parse", "refs/heads/tandem/"+sa.ID+"/done"); got != tip {
		t.Fatalf("imported branch after removing the clone: %s, want %s", got, tip)
	}
}

func TestDeletedChatKeepsClonesWhenSwitchIsOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	commitInClone(t, clone, "kept", "kept.txt")
	before := len(parent.sent())
	e.finish(child, "done")
	resultBlock(t, parent, before)

	if err := e.m.Delete(id); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if !clonePresent(t, clone) {
		t.Fatal("the clone was removed with the switch off")
	}
}

func TestCloneWhoseLastImportFailedIsKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	setRemoveClones(t, e, true)
	e.m.importClone = func(string, model.GitWorkspace, string) (model.GitImport, error) {
		return model.GitImport{}, os.ErrPermission
	}
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	before := len(parent.sent())
	e.finish(child, "done")
	block := resultBlock(t, parent, before)
	if !strings.Contains(block, "did not fully succeed") {
		t.Fatalf("the failed import is not in the result:\n%s", block)
	}

	if err := e.m.Delete(id); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if !clonePresent(t, clone) {
		t.Fatal("a clone whose last import failed was removed")
	}
}

func TestWorkerRunningAtDeleteIsImportedThenItsCloneRemoved(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	setRemoveClones(t, e, true)
	id, _, sa, _, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	tip := commitInClone(t, clone, "running", "running.txt")

	if err := e.m.Delete(id); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if got := runGit(t, e.cwd, "rev-parse", "refs/heads/tandem/"+sa.ID+"/running"); got != tip {
		t.Fatalf("the run cut by the delete was not imported: %s, want %s", got, tip)
	}
	if clonePresent(t, clone) {
		t.Fatal("the clone of the deleted chat's running worker is still there")
	}
}

func TestCopyOwnsNoCloneAndDeletingItKeepsTheSourcesClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	setRemoveClones(t, e, true)
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	commitInClone(t, clone, "shared", "shared.txt")
	before := len(parent.sent())
	e.finish(child, "done")
	resultBlock(t, parent, before)
	parent.emit(t, agent.Event{Kind: agent.EvTurnEnd}) // the turn the result started is over: the chat is idle

	v := e.fork(id, len(e.items(id)))
	if rec := e.subFile(v.ID, sa.ID); rec.GitWorkspace.Path != "" {
		t.Fatalf("the copy's record still binds the source's clone %q", rec.GitWorkspace.Path)
	}
	if err := e.m.Delete(v.ID); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if !clonePresent(t, clone) {
		t.Fatal("deleting a copy removed the source's clone")
	}
}

func TestGitWorkerRunCutByACrashIsImportedAtLoad(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, _, sa, _, _ := gitWorker(t, e)
	tip := commitInClone(t, sa.GitWorkspace.Path, "crashed", "crashed.txt")
	// A crash: nothing is written as the run ends, so the record still says running when the server starts again.
	e.boot()
	e.items(id) // a chat is loaded when it is first asked for: its subagents are read then
	e.m.imports.Wait()
	rec := e.subFile(id, sa.ID)
	if rec.Status != model.SubStopped || rec.Cause != model.CauseRestart {
		t.Fatalf("the run cut by the restart is %s (%s)", rec.Status, rec.Cause)
	}
	if rec.Import == nil || len(rec.Import.Branches) != 1 || rec.Import.Branches[0].Tip != tip {
		t.Fatalf("record import after the restart %+v", rec.Import)
	}
}

func TestDeletingAnUnloadedChatRemovesItsClones(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	setRemoveClones(t, e, true)
	id, parent, sa, child, _ := gitWorker(t, e)
	clone := sa.GitWorkspace.Path
	commitInClone(t, clone, "unloaded", "unloaded.txt")
	before := len(parent.sent())
	e.finish(child, "done")
	resultBlock(t, parent, before)

	// A restart: the chat is not loaded again, so nothing of it is in memory when it is deleted.
	e.boot()
	if err := e.m.Delete(id); err != nil {
		t.Fatal(err)
	}
	e.m.imports.Wait()
	if clonePresent(t, clone) {
		t.Fatal("the clone of an unloaded chat's worker is still there after the chat was deleted")
	}
}

func TestCrashDuringGatedImportIsImportedAtLoad(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, _ := gitWorker(t, e)
	tip := commitInClone(t, sa.GitWorkspace.Path, "crashed", "crashed.txt")

	// The import of the owed result is under way when the server is killed: it never records.
	entered := make(chan struct{}, 4)
	release := make(chan struct{}) // never closed: the killed server's import stays blocked
	e.m.importClone = func(root string, b model.GitWorkspace, sid string) (model.GitImport, error) {
		entered <- struct{}{}
		<-release
		return gitworker.Import(root, b, sid)
	}
	before := len(parent.sent())
	e.finish(child, "done")
	<-entered
	if n := len(parent.sent()); n != before {
		t.Fatalf("the parent got %d messages before the import", n-before)
	}

	e.boot()
	e.items(id) // loading the chat is what reads its records and owes the import
	e.m.imports.Wait()
	rec := e.subFile(id, sa.ID)
	if rec.Import == nil || len(rec.Import.Branches) != 1 || rec.Import.Branches[0].Tip != tip {
		t.Fatalf("record import after the crash %+v", rec.Import)
	}
	if !rec.Delivery.Owed() {
		t.Fatalf("the owed result was lost in the crash: delivery %q", rec.Delivery)
	}
}

func TestResumeIsRefusedWhileItsResultIsBeingImported(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, parent, sa, child, _ := gitWorker(t, e)
	commitInClone(t, sa.GitWorkspace.Path, "held", "held.txt")

	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	e.m.importClone = func(root string, b model.GitWorkspace, sid string) (model.GitImport, error) {
		entered <- struct{}{}
		<-release
		return gitworker.Import(root, b, sid)
	}
	before := len(parent.sent())
	child.exit(t) // the process ends without an error: the run is stopped, and its result is owed
	<-entered

	// The stopped worker is resumable by status, but its result has not come yet.
	if _, err := e.m.ResumeSubagent(id, sa.ID); err == nil || !strings.Contains(err.Error(), "still having its branches imported") {
		t.Fatalf("resume during the import: %v", err)
	}
	close(release)
	block := resultBlock(t, parent, before)
	if !strings.Contains(block, "<name>tandem/"+sa.ID+"/held</name>") {
		t.Fatalf("the result of the stopped worker does not name its branch:\n%s", block)
	}
}

func TestCopyStillNamesTheStartingCommitOfItsResult(t *testing.T) {
	t.Parallel()
	sa := model.Subagent{
		ID: "cp1", Status: model.SubCompleted,
		GitWorkspace: model.GitWorkspace{Base: "3333333333333333333333333333333333333333"}, // a copy: no clone, but the starting commit
		Import:       &model.GitImport{Branches: []model.ImportedBranch{{Name: "tandem/cp1/x", Tip: "4444444444444444444444444444444444444444", Commits: 1}}},
	}
	block := resultsBlock([]model.Subagent{sa}, 0, false, false)
	for _, want := range []string{"<git-base>3333333333333333333333333333333333333333</git-base>", "<name>tandem/cp1/x</name>"} {
		if !strings.Contains(block, want) {
			t.Fatalf("a copy's result lacks %q:\n%s", want, block)
		}
	}
}

func TestResultNamesNoImportWhenNoneRecorded(t *testing.T) {
	t.Parallel()
	sa := model.Subagent{ID: "nr1", Status: model.SubStopped, GitWorkspace: model.GitWorkspace{Path: "/state-workers/codex-1"}}
	block := resultsBlock([]model.Subagent{sa}, 0, false, false)
	if !strings.Contains(block, "have not been imported") || strings.Contains(block, "made no branch") {
		t.Fatalf("an import that never ran is reported as none:\n%s", block)
	}
}
