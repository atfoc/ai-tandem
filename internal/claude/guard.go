package claude

import (
	_ "embed"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/headless"
	"ai-whiteboard/internal/model"
)

//go:embed guard.cjs
var guardScript string

// guardSettings passes session-scoped hooks inline. The command works in account containers,
// which have Node, and on the host with Node or the desktop bundle's Electron runtime.
func (s *Spawner) guardSettings(ws model.GitWorkspace) string {
	command := "node"
	if s.Runner == nil {
		if node, err := exec.LookPath("node"); err == nil {
			command = shellQuote(filepath.ToSlash(node))
		} else if rt, err := headless.FindRuntime(""); err == nil {
			command = shellQuote(filepath.ToSlash(rt.Path))
			if rt.Electron {
				command = "ELECTRON_RUN_AS_NODE=1 " + command
			}
		}
	}
	base := filepath.Base(filepath.Clean(s.AppRoot))
	if base == "." || base == string(filepath.Separator) {
		base = ""
	}
	command += " -e " + shellQuote(guardScript) + " --"
	for _, arg := range []string{s.AppRoot, base, ws.SourceRoot, ws.SourceGitDir, ws.SourceCommonDir, agent.AppDirDenied, agent.SourceDenied} {
		command += " " + shellQuote(arg)
	}
	settings, _ := json.Marshal(map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []any{map[string]any{
				"hooks": []any{map[string]string{"type": "command", "command": command}},
			}},
		},
	})
	return string(settings)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
