//go:build !windows

package preview

import "os/exec"

func hostPreviewCommand(cfg LaunchConfig) (*exec.Cmd, error) {
	return exec.Command(cfg.Executable, cfg.Args...), nil
}
