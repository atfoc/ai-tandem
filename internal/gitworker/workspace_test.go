package gitworker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
)

// A clone's path must not match the app-folder guard, which refuses any call naming the app
// folder's base name.
func TestCloneIsInAPoolThatDoesNotLookLikeTheAppFolder(t *testing.T) {
	f := newFixture(t)
	base := filepath.Base(f.appRoot)
	if strings.Contains(f.worker.Path, base) {
		t.Fatalf("clone %q contains the app folder's name %q", f.worker.Path, base)
	}
	if filepath.Dir(f.worker.Path) != PoolDir(f.appRoot) {
		t.Fatalf("clone %q is not in the pool %q", f.worker.Path, PoolDir(f.appRoot))
	}
	input := []byte(`{"command":"cat ` + f.worker.Path + `/README"}`)
	if agent.TouchesAppDir(input, f.appRoot, "") {
		t.Fatal("the app-folder guard refuses the worker's own path")
	}
	// The guard still refuses the app's folder itself.
	if !agent.TouchesAppDir([]byte(`{"command":"ls `+f.appRoot+`"}`), f.appRoot, "") {
		t.Fatal("the app-folder guard no longer refuses the app's folder")
	}
}

func TestProvisionRefusesAPoolThatMatchesTheAppFolderName(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(filepath.Dir(f.appRoot), "tandem")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(root, f.src); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("Provision with a state folder named like the pool: %v", err)
	}
}

// A clone made before the pool was renamed is still valid, and so is removable and importable.
func TestValidateAcceptsAClonePoolOfBeforeTheRename(t *testing.T) {
	f := newFixture(t)
	root, err := canonical(f.appRoot) // clones are recorded by their resolved path
	if err != nil {
		t.Fatal(err)
	}
	legacy := root + legacyPoolSuffix
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(legacy, "codex-1")
	if err := os.Rename(f.worker.Path, moved); err != nil {
		t.Fatal(err)
	}
	f.worker.Path = moved
	if err := Validate(f.appRoot, f.worker); err != nil {
		t.Fatalf("a clone of the old pool: %v", err)
	}
	other := filepath.Join(filepath.Dir(f.appRoot), "elsewhere")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	f.worker.Path = filepath.Join(other, "codex-1")
	if err := Validate(f.appRoot, f.worker); err == nil {
		t.Fatal("a clone outside every pool was accepted")
	}
}
