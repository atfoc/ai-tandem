package gitworker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"ai-whiteboard/internal/model"
)

// Import brings the worker branches of the clone home: each branch of the clone that has commits
// the clone's starting commit does not have is written to the source repository as
// tandem/<sid>/<branch>, at its tip, and nothing else of the source is written. The clone is
// untrusted: Git never runs with the clone as its repository, so no configuration, hook, filter or
// helper the worker wrote is run. The clone's refs are read as files, and its objects are read
// through a staging repository of the app's own, whose only other input is the clone's index and
// exclude list, copied; Git then fetches from the staging repository into the source, the only
// step that writes there, under a refspec in tandem/<sid>/ (so a branch the source has checked out
// is refused, as a fetch into it always is).
//
// A problem with one branch is reported in the result, and the others are still imported. An
// error means nothing was imported: the clone is not the one recorded, or it could not be read.
// The result says whether the clone had uncommitted changes, which are never imported.
func Import(appRoot string, binding model.GitWorkspace, sid string) (model.GitImport, error) {
	if err := Validate(appRoot, binding); err != nil {
		return model.GitImport{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	gitDir := filepath.Join(binding.Path, ".git")
	base, err := startingCommit(gitDir, binding.Base)
	if err != nil {
		return model.GitImport{}, err
	}
	refs, problems, err := cloneRefs(gitDir)
	if err != nil {
		return model.GitImport{}, err
	}
	work, err := os.MkdirTemp(filepath.Dir(binding.Path), ".import-")
	if err != nil {
		return model.GitImport{}, err
	}
	defer os.RemoveAll(work)
	stage, err := stageRepo(ctx, work, gitDir)
	if err != nil {
		return model.GitImport{}, err
	}

	var out model.GitImport
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		branch := strings.TrimPrefix(name, "refs/heads/")
		sha := refs[name]
		target := "refs/heads/tandem/" + sid + "/" + branch
		if err := checkRefName(ctx, work, name); err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: %v", branch, err))
			continue
		}
		if err := checkRefName(ctx, work, target); err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: %v", branch, err))
			continue
		}
		if _, err := git(ctx, stage, "--git-dir="+stage, "update-ref", name, sha); err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: read its commit: %v", branch, err))
			continue
		}
		count, err := commitsSince(ctx, stage, base, sha)
		if err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: count its commits: %v", branch, err))
			continue
		}
		if count == 0 {
			continue // nothing the clone's starting commit does not have
		}
		if err := fetchBranch(ctx, binding.SourceRoot, stage, sid, branch); err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: %v", branch, err))
			continue
		}
		out.Branches = append(out.Branches, model.ImportedBranch{Name: "tandem/" + sid + "/" + branch, Tip: sha, Commits: count})
	}

	uncommitted, err := hasUncommitted(ctx, stage, binding.Path)
	if err != nil {
		problems = append(problems, fmt.Sprintf("check for uncommitted changes: %v", err))
	}
	out.Uncommitted = uncommitted
	out.Error = strings.Join(problems, "; ")
	return out, nil
}

// startingCommit is the commit the clone started at: recorded when it was made, else the commit of
// the clone's first reflog entry, which git clone writes ("clone: from ..."). "" when the repository
// had no commit then.
func startingCommit(gitDir, recorded string) (string, error) {
	if recorded != "" {
		if !isHash(recorded) {
			return "", fmt.Errorf("the recorded starting commit %q is not a commit", recorded)
		}
		return zeroIsNone(recorded), nil
	}
	raw, err := readRegular(filepath.Join(gitDir, "logs", "HEAD"))
	if err != nil {
		return "", fmt.Errorf("the clone's starting commit is not known: %w", err)
	}
	// "<old> <new> <who> <time> <zone>\tclone: from ...": the new value is the commit the clone started at.
	first, _, _ := strings.Cut(string(raw), "\n")
	fields := strings.Fields(first)
	if len(fields) < 2 || !isHash(fields[0]) || !isHash(fields[1]) {
		return "", errors.New("the clone's starting commit is not known: its reflog has no clone entry")
	}
	return zeroIsNone(fields[1]), nil
}

// zeroIsNone is the starting commit a clone of a repository with no commit records: the zero
// object name, which is no commit.
func zeroIsNone(sha string) string {
	if strings.Trim(sha, "0") == "" {
		return ""
	}
	return sha
}

// cloneRefs reads the branches of the clone, as loose files and packed-refs, without running Git
// on the clone. A symbolic ref is not a branch; a branch that cannot be read is a problem, and the
// rest are still returned.
func cloneRefs(gitDir string) (refs map[string]string, problems []string, err error) {
	if _, err := os.Lstat(filepath.Join(gitDir, "reftable")); err == nil {
		return nil, nil, errors.New("the clone uses the reftable ref format, which the import does not read")
	}
	refs = map[string]string{}
	packed := filepath.Join(gitDir, "packed-refs")
	if _, err := os.Lstat(packed); err == nil {
		raw, err := readRegular(packed)
		if err != nil {
			problems = append(problems, fmt.Sprintf("packed-refs: %v", err))
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if line == "" || line[0] == '#' || line[0] == '^' {
				continue
			}
			sha, name, ok := strings.Cut(line, " ")
			if !ok || !strings.HasPrefix(name, "refs/heads/") || !isHash(sha) {
				continue
			}
			refs[name] = sha
		}
	}
	root := filepath.Join(gitDir, "refs", "heads")
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == root {
			return filepath.SkipDir
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(filepath.Join(gitDir, "refs"), path)
		name := "refs/" + filepath.ToSlash(rel)
		if strings.HasSuffix(name, ".lock") {
			return nil // a ref being written: git's own lock file
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			problems = append(problems, fmt.Sprintf("branch %q is not a plain ref file", strings.TrimPrefix(name, "refs/heads/")))
			return nil
		}
		raw, err := readRegular(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("branch %q: %v", strings.TrimPrefix(name, "refs/heads/"), err))
			return nil
		}
		value := strings.TrimSuffix(string(raw), "\n")
		if strings.HasPrefix(value, "ref:") {
			return nil // a symbolic ref names another branch: it is not one of its own
		}
		if !isHash(value) {
			problems = append(problems, fmt.Sprintf("branch %q does not hold a commit", strings.TrimPrefix(name, "refs/heads/")))
			return nil
		}
		refs[name] = value // a loose ref is newer than packed-refs
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("read the clone's branches: %w", err)
	}
	return refs, problems, nil
}

// stageRepo makes the staging repository the objects and the index are read from: its objects
// are the clone's, through an alternate, and its HEAD is the clone's. The clone's configuration is
// not read, and no hook or template is copied.
func stageRepo(ctx context.Context, work, gitDir string) (string, error) {
	stage := filepath.Join(work, "staging")
	if _, err := git(ctx, work, "init", "--bare", "--quiet", "--template=", stage); err != nil {
		return "", fmt.Errorf("make the import's staging repository: %w", err)
	}
	objects := filepath.Join(gitDir, "objects")
	if fi, err := os.Lstat(objects); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("the clone's object store %q is not a directory", objects)
	}
	if strings.ContainsAny(objects, "\r\n") {
		return "", errors.New("the clone's path has a line break: it cannot be read")
	}
	if err := os.WriteFile(filepath.Join(stage, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return "", err
	}
	head, err := readRegular(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", fmt.Errorf("read the clone's HEAD: %w", err)
	}
	value := strings.TrimSuffix(string(head), "\n")
	if target, ok := strings.CutPrefix(value, "ref: "); ok {
		if !strings.HasPrefix(target, "refs/heads/") {
			return "", fmt.Errorf("the clone's HEAD names %q, not a branch", target)
		}
		value = "ref: " + target
	} else if !isHash(value) {
		return "", errors.New("the clone's HEAD is neither a branch nor a commit")
	}
	if err := os.WriteFile(filepath.Join(stage, "HEAD"), []byte(value+"\n"), 0o600); err != nil {
		return "", err
	}
	for _, rel := range []string{"index", filepath.Join("info", "exclude")} {
		raw, err := readRegular(filepath.Join(gitDir, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read the clone's %s: %w", rel, err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(stage, rel)), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(stage, rel), raw, 0o600); err != nil {
			return "", err
		}
	}
	return stage, nil
}

// commitsSince counts the commits tip has that base does not; base "" counts all of them.
func commitsSince(ctx context.Context, stage, base, tip string) (int, error) {
	spec := tip
	if base != "" {
		spec = base + ".." + tip
	}
	raw, err := git(ctx, stage, "--git-dir="+stage, "rev-list", "--count", spec)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(raw)))
}

// fetchBranch writes the clone's branch into the source repository as tandem/<sid>/<branch>. It
// fetches from the staging repository, whose configuration is the app's own, with no tags, no
// FETCH_HEAD, no submodules and no maintenance; a ref locked by something else is retried.
func fetchBranch(ctx context.Context, sourceRoot, stage, sid, branch string) error {
	spec := "+refs/heads/" + branch + ":refs/heads/tandem/" + sid + "/" + branch
	var err error
	for wait := 50 * time.Millisecond; ; wait *= 2 {
		_, err = git(ctx, sourceRoot, "-c", "gc.auto=0", "-c", "maintenance.auto=false",
			"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--", stage, spec)
		if err == nil || !isLockError(err) || wait > time.Second || ctx.Err() != nil {
			return err
		}
		time.Sleep(wait)
	}
}

// hasUncommitted reports whether the clone's work tree differs from its HEAD or has files git does
// not track: git status on the staging repository, with the clone as its work tree and its index.
func hasUncommitted(ctx context.Context, stage, workTree string) (bool, error) {
	raw, err := git(ctx, stage, "--git-dir="+stage, "--work-tree="+workTree, "--no-optional-locks",
		"status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(raw)) != "", nil
}

// checkRefName reports whether name is a ref name git accepts.
func checkRefName(ctx context.Context, dir, name string) error {
	_, err := git(ctx, dir, "check-ref-format", name)
	if err != nil {
		return fmt.Errorf("%q is not a ref name", name)
	}
	return nil
}

// isLockError reports whether a git error is a ref or packed-refs that another process holds.
func isLockError(err error) bool {
	s := err.Error()
	return strings.Contains(s, ".lock") || strings.Contains(s, "cannot lock ref")
}

// isHash reports whether s is a full object name: 40 (SHA-1) or 64 (SHA-256) lowercase hex digits.
func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// readRegular reads a file that is a plain file: a symbolic link or anything else is an error.
func readRegular(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a plain file", path)
	}
	return os.ReadFile(path)
}
