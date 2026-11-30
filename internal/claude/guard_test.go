package claude

import (
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

func TestPreToolUseGuard(t *testing.T) {
	s := &Spawner{AppRoot: "/home/me/.ai-whiteboard", Home: "/home/me"}
	ws := model.GitWorkspace{SourceRoot: "/repos/O'Reilly", SourceGitDir: "/repos/O'Reilly/.git", SourceCommonDir: "/repos/common.git"}
	args := s.Args(agent.SpawnOptions{GitWorkspace: ws})

	var settings struct {
		Hooks struct {
			PreToolUse []struct {
				Hooks []struct{ Type, Command string }
			}
		}
	}
	found := false
	for i, arg := range args {
		if arg == "--settings" {
			found = true
			if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found || len(settings.Hooks.PreToolUse) != 1 || len(settings.Hooks.PreToolUse[0].Hooks) != 1 {
		t.Fatalf("missing PreToolUse hook in %q", args)
	}
	hook := settings.Hooks.PreToolUse[0].Hooks[0]
	if hook.Type != "command" || hook.Command == "" {
		t.Fatalf("invalid hook: %+v", hook)
	}
	if !strings.Contains(strings.Join(args, " "), "Bash(*.ai-whiteboard*)") {
		t.Fatal("missing app-folder deny backstop")
	}
	if runtime.GOOS == "windows" {
		t.Skip("hook execution test uses a POSIX shell")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("hook execution test requires Node")
	}
	for _, tc := range []struct{ name, tool, input, reason string }{
		{"app folder in compound command", "Bash", `{"command":"pwd && git fetch ~/.ai-whiteboard/worker main"}`, agent.AppDirDenied},
		{"absolute app path", "Read", `{"file_path":"/home/me/.ai-whiteboard/settings.json"}`, agent.AppDirDenied},
		{"escaped app path", "Read", `{"file_path":"/home/me/.ai-whiteboard/settings.json"}`, agent.AppDirDenied},
		{"source write", "Edit", `{"file_path":"/repos/O'Reilly/file"}`, agent.SourceDenied},
		{"source command", "Bash", `{"command":"git -C \"/repos/O'Reilly\" status"}`, agent.SourceDenied},
		{"source metadata", "Read", `{"file_path":"/repos/O'Reilly/.git/config"}`, agent.SourceDenied},
		{"common metadata", "Grep", `{"path":"/repos/common.git/refs"}`, agent.SourceDenied},
		{"common metadata write", "Write", `{"file_path":"/repos/common.git/config"}`, agent.SourceDenied},
		{"source read", "Read", `{"file_path":"/repos/O'Reilly/file"}`, ""},
		{"similar path", "Edit", `{"file_path":"/repos/O'Reilly-scratch/file"}`, ""},
		{"paths in file content", "Write", `{"file_path":"/repos/clone/README.md","content":"Notes on .ai-whiteboard and /repos/O'Reilly"}`, ""},
		{"worker command", "Bash", `{"command":"git status && ls"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", hook.Command)
			cmd.Stdin = strings.NewReader(`{"transcript_path":"/home/me/.ai-whiteboard/chat.jsonl","tool_name":"` +
				tc.tool + `","tool_input":` + tc.input + "}")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("hook failed: %v, %s", err, out)
			}
			if tc.reason == "" {
				if len(out) != 0 {
					t.Fatalf("expected no permission decision, got %s", out)
				}
				return
			}
			var result struct {
				HookSpecificOutput struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
			}
			if err := json.Unmarshal(out, &result); err != nil {
				t.Fatalf("invalid hook decision %q: %v", out, err)
			}
			got := result.HookSpecificOutput
			if got.HookEventName != "PreToolUse" || got.PermissionDecision != "deny" || got.PermissionDecisionReason != tc.reason {
				t.Fatalf("unexpected hook decision: %+v", got)
			}
		})
	}
}
