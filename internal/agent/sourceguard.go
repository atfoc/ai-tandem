package agent

import (
	"encoding/json"
	"strings"

	"ai-whiteboard/internal/model"
)

// SourceDenied is the refusal of a Git worker's tool call that reaches into the source repository.
const SourceDenied = "Tandem protects the source repository's files from Git worker writes and keeps its Git metadata private. Use your worker clone for shell commands and commits. Tandem imports your branches under tandem/<sid>/ when your run ends."

// readOnlyTools are tool names (lower case) that only read: a Git worker may name the source
// repository's files with them, as a Codex worker may read them.
var readOnlyTools = map[string]bool{
	"read": true, "grep": true, "glob": true, "find": true, "ls": true, "list": true,
	"view": true, "search": true, "readfile": true, "semanticsearch": true, "websearch": true,
}

// TouchesSource reports whether a Git worker's tool call must be refused to protect the source
// repository: a call that names the source's Git folder (any tool), or that names the source
// repository's own folder with a tool that is not known to only read. It is a check of what the
// call names, as TouchesAppDir is, not a wall around the process. A binding with no source
// is never touched.
func TouchesSource(toolName string, input json.RawMessage, ws model.GitWorkspace) bool {
	if len(input) == 0 || ws.SourceRoot == "" {
		return false
	}
	raw := string(input)
	texts := []string{raw, strings.ReplaceAll(raw, `\/`, "/")}
	for _, t := range texts {
		for _, g := range []string{ws.SourceGitDir, ws.SourceCommonDir} {
			if g != "" && namesPath(t, g) {
				return true
			}
		}
		if namesPath(t, ws.SourceRoot) && !readOnlyTools[strings.ToLower(toolName)] {
			return true
		}
	}
	return false
}

// namesPath reports whether text holds path as a whole path: not as the start of a longer name.
func namesPath(text, path string) bool {
	path = strings.TrimSuffix(path, "/")
	for from := 0; ; {
		i := strings.Index(text[from:], path)
		if i < 0 {
			return false
		}
		end := from + i + len(path)
		if end == len(text) || !isNameByte(text[end]) {
			return true
		}
		from = end
	}
}

func isNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_' || b == '.'
}
