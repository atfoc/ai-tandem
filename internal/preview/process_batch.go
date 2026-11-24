package preview

import (
	"errors"
	"strings"
)

// Batch launchers such as npm.cmd need cmd.exe. Restrict the arguments to
// values the interpreter can pass without expansion or shell operators.
func previewBatchCommandLine(interpreter, script string, args []string) (string, error) {
	words := append([]string{script}, args...)
	for i, word := range words {
		if strings.ContainsAny(word, "\x00\r\n\"%!^&|<>") || strings.HasSuffix(word, "\\") {
			return "", errors.New("this Windows command script needs a native executable or a Node program for arguments with shell characters")
		}
		words[i] = `"` + word + `"`
	}
	return `"` + interpreter + `" /d /v:off /s /c "` + strings.Join(words, " ") + `"`, nil
}
