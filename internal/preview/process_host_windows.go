package preview

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func hostPreviewCommand(cfg LaunchConfig) (*exec.Cmd, error) {
	cmd := exec.Command(cfg.Executable, cfg.Args...)
	switch strings.ToLower(filepath.Ext(cmd.Path)) {
	case ".cmd", ".bat":
		if cmd.Err != nil {
			return nil, errors.New("the configured preview command could not be located")
		}
		windows := os.Getenv("SystemRoot")
		if !filepath.IsAbs(windows) {
			return nil, errors.New("Windows SystemRoot is required to run the preview command script")
		}
		interpreter := filepath.Join(windows, "System32", "cmd.exe")
		line, err := previewBatchCommandLine(interpreter, cmd.Path, cfg.Args)
		if err != nil {
			return nil, err
		}
		cmd = exec.Command(interpreter)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	}
	return cmd, nil
}
