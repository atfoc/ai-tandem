package gitworker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ai-whiteboard/internal/model"
)

// fixture is a source repository with one commit, a Whiteboard state directory and a Git worker's
// clone of the source, made by Provision as the chats make it.
type fixture struct {
	t       *testing.T
	src     string
	appRoot string
	worker  model.GitWorkspace
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	root := t.TempDir()
	f := &fixture{t: t, src: filepath.Join(root, "repo"), appRoot: filepath.Join(root, "state")}
	if err := os.Mkdir(f.src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.appRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	f.git(f.src, "init", "-q", "-b", "main")
	f.git(f.src, "commit", "-q", "--allow-empty", "-m", "Base")
	binding, err := Provision(f.appRoot, f.src)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	f.worker = binding
	return f
}

// git runs git in dir with a fixed identity and returns its output; a failure is fatal.
func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.gitErr(dir, args...)
	if err != nil {
		f.t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func (f *fixture) gitErr(dir string, args ...string) (string, error) {
	full := append([]string{"-c", "user.name=Worker Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// commit makes a commit with file name in the clone, on whatever branch it has checked out.
func (f *fixture) commit(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.worker.Path, name), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.git(f.worker.Path, "add", "--", name)
	f.git(f.worker.Path, "commit", "-q", "-m", "worker "+name)
}

func (f *fixture) head(dir string) string { return f.git(dir, "rev-parse", "HEAD") }

// sourceRefs lists every ref of the source repository except the ones the app writes.
func (f *fixture) sourceRefs() string {
	return f.git(f.src, "for-each-ref", "--format=%(refname) %(objectname)", "--", "refs/heads", "refs/tags", "refs/remotes")
}

// importWorker runs Import for sid and fails the test on an error.
func (f *fixture) importWorker(sid string) model.GitImport {
	f.t.Helper()
	res, err := Import(f.appRoot, f.worker, sid)
	if err != nil {
		f.t.Fatalf("import %s: %v", sid, err)
	}
	return res
}

func branchNames(res model.GitImport) map[string]model.ImportedBranch {
	m := map[string]model.ImportedBranch{}
	for _, b := range res.Branches {
		m[b.Name] = b
	}
	return m
}

func TestImportBringsWorkerBranchHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := f.head(f.src)
	f.git(f.worker.Path, "switch", "-q", "-c", "whiteboard-smoke")
	f.commit("worker.txt", "one\n")
	f.commit("worker.txt", "two\n")
	tip := f.head(f.worker.Path)

	res := f.importWorker("s1")
	if res.Error != "" || res.Uncommitted {
		t.Fatalf("import reported %+v", res)
	}
	got := branchNames(res)
	b, ok := got["tandem/s1/whiteboard-smoke"]
	if !ok || b.Tip != tip || b.Commits != 2 {
		t.Fatalf("branches %+v, want tandem/s1/whiteboard-smoke at %s with 2 commits", res.Branches, tip)
	}
	if at := f.git(f.src, "rev-parse", "refs/heads/tandem/s1/whiteboard-smoke"); at != tip {
		t.Fatalf("source branch at %s, want %s", at, tip)
	}
	if got := f.git(f.src, "show", "refs/heads/tandem/s1/whiteboard-smoke:worker.txt"); got != "two" {
		t.Fatalf("imported content %q", got)
	}
	if f.head(f.src) != base {
		t.Fatalf("source checkout moved to %s", f.head(f.src))
	}
	if f.git(f.src, "for-each-ref", "--format=%(refname)", "refs/remotes") != "" || f.git(f.src, "tag") != "" {
		t.Fatalf("remote-tracking refs or tags were written")
	}
}

func TestImportSkipsBranchesWithoutNewCommits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "branch", "unchanged") // at the starting commit: no new commits
	f.git(f.worker.Path, "switch", "-q", "-c", "with-commit")
	f.commit("a.txt", "a\n")
	f.git(f.worker.Path, "switch", "-q", "main")
	f.commit("m.txt", "m\n") // the checked-out branch, with a commit of its own

	res := f.importWorker("s2")
	got := branchNames(res)
	if _, ok := got["tandem/s2/unchanged"]; ok {
		t.Fatalf("a branch with no new commits was imported: %+v", res.Branches)
	}
	if _, ok := got["tandem/s2/with-commit"]; !ok {
		t.Fatalf("with-commit not imported: %+v (error %q)", res.Branches, res.Error)
	}
	if _, ok := got["tandem/s2/main"]; !ok {
		t.Fatalf("the checked-out branch not imported: %+v", res.Branches)
	}
	if f.git(f.src, "for-each-ref", "--format=%(refname)", "refs/heads/tandem/s2/unchanged") != "" {
		t.Fatal("source has the branch with no new commits")
	}
}

func TestImportMovesBranchOnResume(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "work")
	f.commit("a.txt", "one\n")
	first := f.head(f.worker.Path)
	f.importWorker("s3") // the run ends (stopped) after one commit

	f.commit("b.txt", "two\n") // resumed, commits again, ends again
	second := f.head(f.worker.Path)
	res := f.importWorker("s3")
	b := branchNames(res)["tandem/s3/work"]
	if b.Tip != second || b.Commits != 2 {
		t.Fatalf("after resume, branch %+v; want tip %s with 2 commits (first was %s)", b, second, first)
	}
	if at := f.git(f.src, "rev-parse", "refs/heads/tandem/s3/work"); at != second {
		t.Fatalf("source branch at %s, want %s", at, second)
	}
}

func TestImportKeepsBranchTheWorkerDeleted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "gone")
	f.commit("a.txt", "a\n")
	kept := f.head(f.worker.Path)
	f.importWorker("s4")

	f.git(f.worker.Path, "switch", "-q", "--detach")
	f.git(f.worker.Path, "branch", "-q", "-D", "gone")
	res := f.importWorker("s4")
	if res.Error != "" {
		t.Fatalf("import error %q", res.Error)
	}
	if at := f.git(f.src, "rev-parse", "refs/heads/tandem/s4/gone"); at != kept {
		t.Fatalf("deleted branch's import moved or vanished: at %s, want %s", at, kept)
	}
}

func TestImportReportsUncommittedChangesAndDoesNotImportThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "half")
	f.commit("a.txt", "committed\n")
	if err := os.WriteFile(filepath.Join(f.worker.Path, "a.txt"), []byte("edited, not committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.worker.Path, "new.txt"), []byte("untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := f.importWorker("s5")
	if !res.Uncommitted {
		t.Fatalf("uncommitted changes not reported: %+v", res)
	}
	if got := f.git(f.src, "show", "refs/heads/tandem/s5/half:a.txt"); got != "committed" {
		t.Fatalf("imported file %q: the uncommitted edit must not come home", got)
	}
}

func TestImportRunsNothingTheCloneConfigures(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "hostile")
	f.commit("a.txt", "a\n")

	sentinel := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "hook.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ran >> "+sentinel+"\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"core.fsmonitor", script},
		{"core.alternateRefsCommand", script},
		{"core.alternateRefsPrefixes", "refs/heads"},
		{"core.hooksPath", filepath.Dir(script)},
		{"uploadpack.packObjectsHook", script},
		{"core.pager", script},
		{"filter.evil.clean", script},
		{"filter.evil.smudge", script},
	} {
		f.git(f.worker.Path, "config", kv[0], kv[1])
	}
	if err := os.WriteFile(filepath.Join(f.worker.Path, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.worker.Path, "dirty.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	// A positive control: git run in the clone does run the program its configuration names (the
	// fsmonitor one), so the sentinel shows the probe works, and the import below is not vacuous.
	f.gitErr(f.worker.Path, "status", "--porcelain")
	if _, err := os.Stat(sentinel); err != nil {
		t.Skipf("the control did not run the configured program here, so the test would prove nothing: %v", err)
	}
	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	res := f.importWorker("s6")
	if res.Error != "" {
		t.Fatalf("import error %q", res.Error)
	}
	if _, ok := branchNames(res)["tandem/s6/hostile"]; !ok {
		t.Fatalf("hostile clone's branch not imported: %+v", res.Branches)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("something the clone configured ran: %v", err)
	}
}

func TestImportRefusesMovedClone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "moved")
	f.commit("a.txt", "a\n")
	before := f.sourceRefs()

	// The app imports with the binding it recorded: its path is where the clone was, and the
	// clone is no longer there.
	if err := os.Rename(f.worker.Path, filepath.Join(filepath.Dir(f.worker.Path), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(f.appRoot, f.worker, "s7"); err == nil {
		t.Fatal("import of a moved clone succeeded")
	}
	if got := f.sourceRefs(); got != before {
		t.Fatalf("source refs changed:\n%s\nwant\n%s", got, before)
	}
}

func TestImportLeavesSourceAloneApartFromItsNamespace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.src, "switch", "-q", "-c", "user-work")
	f.commit2(f.src, "user.txt", "user\n")
	f.git(f.src, "switch", "-q", "main")
	if err := os.WriteFile(filepath.Join(f.src, "dirty.txt"), []byte("user's own change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	statusBefore := f.git(f.src, "status", "--porcelain")
	headBefore := f.head(f.src)
	refsBefore := f.sourceRefs()
	indexBefore := readBytes(t, filepath.Join(f.src, ".git", "index"))
	dirtyBefore := readBytes(t, filepath.Join(f.src, "dirty.txt"))

	f.git(f.worker.Path, "switch", "-q", "-c", "feature")
	f.commit("feature.txt", "feature\n")
	f.importWorker("s8")

	if f.head(f.src) != headBefore {
		t.Fatalf("source HEAD moved")
	}
	if got := readBytes(t, filepath.Join(f.src, ".git", "index")); string(got) != string(indexBefore) {
		t.Fatal("source index bytes changed")
	}
	if got := readBytes(t, filepath.Join(f.src, "dirty.txt")); string(got) != string(dirtyBefore) {
		t.Fatal("source working tree file changed")
	}
	if got := f.git(f.src, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("source status changed: %q, want %q", got, statusBefore)
	}
	after := f.sourceRefs()
	for _, line := range strings.Split(refsBefore, "\n") {
		if !strings.Contains(after, line) {
			t.Fatalf("source ref %q changed or vanished", line)
		}
	}
	if !strings.Contains(after, "refs/heads/tandem/s8/feature") {
		t.Fatalf("worker branch missing from source refs:\n%s", after)
	}
}

// readBytes reads a file of the test; a failure is fatal.
func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// commit2 makes a commit with file name in dir (a repository other than the clone).
func (f *fixture) commit2(dir, name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.git(dir, "add", "--", name)
	f.git(dir, "commit", "-q", "-m", "commit "+name)
}

func TestImportRefusesBranchTheSourceHasCheckedOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.src, "switch", "-q", "-c", "tandem/s9/busy")
	busy := f.head(f.src)
	f.git(f.worker.Path, "switch", "-q", "-c", "busy")
	f.commit("a.txt", "a\n")
	f.git(f.worker.Path, "switch", "-q", "-c", "fine")
	f.commit("b.txt", "b\n")

	res := f.importWorker("s9")
	if res.Error == "" || !strings.Contains(res.Error, "busy") {
		t.Fatalf("checked-out branch not reported: %+v", res)
	}
	if _, ok := branchNames(res)["tandem/s9/fine"]; !ok {
		t.Fatalf("the other branch not imported: %+v", res.Branches)
	}
	if at := f.git(f.src, "rev-parse", "refs/heads/tandem/s9/busy"); at != busy {
		t.Fatalf("checked-out branch moved to %s", at)
	}
	if f.git(f.src, "symbolic-ref", "--short", "HEAD") != "tandem/s9/busy" {
		t.Fatal("source checkout changed")
	}
}

func TestImportReadsStartingCommitFromReflogWhenNotRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "old")
	f.commit("a.txt", "a\n")
	recorded := f.importWorker("s10")

	old := f.worker
	old.Base = "" // a record from before the starting commit was kept
	res, err := Import(f.appRoot, old, "s11")
	if err != nil {
		t.Fatal(err)
	}
	a, b := branchNames(recorded)["tandem/s10/old"], branchNames(res)["tandem/s11/old"]
	if a.Commits != 1 || b.Commits != 1 || a.Tip != b.Tip {
		t.Fatalf("reflog base differs: recorded %+v, reflog %+v", a, b)
	}
}

func TestImportReportsSymbolicLinkBranchAndImportsTheRest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "real")
	f.commit("a.txt", "a\n")
	linkTarget := filepath.Join(f.worker.Path, ".git", "refs", "heads", "real")
	if err := os.Symlink(linkTarget, filepath.Join(f.worker.Path, ".git", "refs", "heads", "link")); err != nil {
		t.Fatal(err)
	}
	res := f.importWorker("s12")
	if !strings.Contains(res.Error, `"link"`) {
		t.Fatalf("symbolic link branch not reported: %q", res.Error)
	}
	if _, ok := branchNames(res)["tandem/s12/real"]; !ok {
		t.Fatalf("the plain branch not imported: %+v", res.Branches)
	}
	if _, err := f.gitErr(f.src, "rev-parse", "--verify", "-q", "refs/heads/tandem/s12/link"); err == nil {
		t.Fatal("symbolic link branch was imported")
	}
}

func TestImportOfTwoWorkersAtOnceBothLand(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git(f.worker.Path, "switch", "-q", "-c", "same")
	f.commit("a.txt", "a\n")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, sid := range []string{"w1", "w2"} {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			res, err := Import(f.appRoot, f.worker, sid)
			if err == nil && res.Error != "" {
				err = errString(res.Error)
			}
			errs <- err
		}(sid)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent import: %v", err)
		}
	}
	for _, sid := range []string{"w1", "w2"} {
		f.git(f.src, "rev-parse", "--verify", "refs/heads/tandem/"+sid+"/same")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestRemoveTakesOnlyTheRecordedClone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	outside := t.TempDir()
	stray := model.GitWorkspace{Path: outside, SourceRoot: f.src, SourceGitDir: filepath.Join(f.src, ".git"), SourceCommonDir: filepath.Join(f.src, ".git")}
	if err := Remove(f.appRoot, stray); err == nil {
		t.Fatal("a folder outside the pool was accepted for removal")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the folder outside the pool went: %v", err)
	}
	if err := Remove(f.appRoot, f.worker); err != nil {
		t.Fatalf("the recorded clone was not removed: %v", err)
	}
	if _, err := os.Stat(f.worker.Path); !os.IsNotExist(err) {
		t.Fatalf("the recorded clone is still there: %v", err)
	}
}
