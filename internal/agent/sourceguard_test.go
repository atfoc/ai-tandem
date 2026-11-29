package agent

import (
	"encoding/json"
	"testing"

	"ai-whiteboard/internal/model"
)

func TestTouchesSource(t *testing.T) {
	ws := model.GitWorkspace{
		Path: "/pool/worker-1", SourceRoot: "/home/me/proj",
		SourceGitDir: "/home/me/proj/.git", SourceCommonDir: "/home/me/proj/.git",
	}
	cases := []struct {
		name, tool, input string
		want              bool
	}{
		{"read of a source file", "Read", `{"file_path":"/home/me/proj/main.go"}`, false},
		{"lower case read", "read", `{"path":"/home/me/proj/main.go"}`, false},
		{"write in the source", "Write", `{"file_path":"/home/me/proj/main.go"}`, true},
		{"edit in the source", "Edit", `{"file_path":"/home/me/proj/main.go"}`, true},
		{"shell naming the source", "Bash", `{"command":"touch /home/me/proj/x"}`, true},
		{"read of the Git folder", "Read", `{"file_path":"/home/me/proj/.git/config"}`, true},
		{"escaped slashes", "Bash", `{"command":"cat \/home\/me\/proj\/.git\/HEAD"}`, true},
		{"the clone's own files", "Write", `{"file_path":"/pool/worker-1/main.go"}`, false},
		{"the clone's own shell", "Bash", `{"command":"cd /pool/worker-1 && git commit -am x"}`, false},
		{"a longer name is not the source", "Write", `{"file_path":"/home/me/proj-other/x"}`, false},
	}
	for _, c := range cases {
		if got := TouchesSource(c.tool, json.RawMessage(c.input), ws); got != c.want {
			t.Errorf("%s: TouchesSource = %v, want %v", c.name, got, c.want)
		}
	}
	if TouchesSource("Write", json.RawMessage(`{"file_path":"/home/me/proj/x"}`), model.GitWorkspace{}) {
		t.Error("a process that is no Git worker has nothing to protect")
	}
}
