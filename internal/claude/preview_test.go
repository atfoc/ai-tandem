package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/preview"
)

func TestPreviewClaudeToolsAndSkills(t *testing.T) {
	s := &Spawner{}
	o := agent.SpawnOptions{Preview: true, NoSpawn: true, MCP: &agent.BoardAccess{MCPURL: "http://localhost:6006/mcp", Token: "token"}}
	args := s.Args(o)
	found := slices.Index(args, "--allowedTools")
	if found < 0 || !slices.Contains(strings.Split(args[found+1], ","), "mcp__preview__browser_screenshot") {
		t.Fatalf("missing preview tool in %v", args)
	}
	if got := boardMCPConfig(o.MCP, true); !strings.Contains(got, `"url":"http://localhost:6006/mcp/preview"`) {
		t.Fatalf("missing Preview MCP in %s", got)
	}
	dir, err := preview.MaterializeClaudePlugin(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".claude-plugin/plugin.json", "skills/run/SKILL.md", "skills/verify/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Fatalf("plugin lacks %s: %v", name, err)
		}
	}
}
