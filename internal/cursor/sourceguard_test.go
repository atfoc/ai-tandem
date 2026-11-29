package cursor

import (
	"os/exec"
	"strings"
	"testing"

	"ai-whiteboard/internal/model"
)

// The Git worker hook refuses a call that names the source's Git folder, or its folder with a tool
// that is not a read, and decides nothing about any other call.
func TestSourceGuardHook(t *testing.T) {
	if _, ok := sourceGuard(model.GitWorkspace{}); ok {
		t.Fatal("a process that is no Git worker has a source guard")
	}
	ws := model.GitWorkspace{SourceRoot: "/home/me/proj", SourceGitDir: "/home/me/proj/.git", SourceCommonDir: "/home/me/proj/.git"}
	guard, ok := sourceGuard(ws)
	if !ok {
		t.Fatal("no source guard for a Git worker")
	}
	cases := []struct {
		name, payload string
		deny          bool
	}{
		{"write in the source", `{"tool_name":"Write","tool_input":{"path":"/home/me/proj/a.go"}}`, true},
		{"shell naming the source", `{"tool_name":"Shell","tool_input":{"command":"rm /home/me/proj/a.go"}}`, true},
		{"read of the Git folder", `{"tool_name":"Read","tool_input":{"path":"/home/me/proj/.git/config"}}`, true},
		{"read of a source file", `{"tool_name":"Read","tool_input":{"path":"/home/me/proj/a.go"}}`, false},
		{"the clone's own shell", `{"tool_name":"Shell","tool_input":{"command":"git commit -am x"},"workspace_roots":["/pool/worker-1"]}`, false},
	}
	for _, c := range cases {
		cmd := exec.Command("sh", "-c", guard)
		cmd.Stdin = strings.NewReader(c.payload)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Contains(string(out), `"deny"`); got != c.deny {
			t.Errorf("%s: output %s, deny = %v, want %v", c.name, out, got, c.deny)
		}
	}
}
