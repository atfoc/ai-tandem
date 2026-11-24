package preview

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPreviewDockerBrowserCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Claude account containers are unavailable on Windows")
	}
	dir := t.TempDir()
	for _, name := range []string{"Dockerfile", "seccomp.json", "worker.mjs", "origins.mjs", "package.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake := filepath.Join(t.TempDir(), "docker")
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("PREVIEW_TEST_DOCKER_LOG", log)
	t.Setenv("PREVIEW_TEST_DOCKER_RESTARTING", "")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$PREVIEW_TEST_DOCKER_LOG"
case "$1 $2" in
  'container inspect')
    started=before
    if [ -n "$PREVIEW_TEST_DOCKER_RESTARTING" ]; then
      if [ -e "$PREVIEW_TEST_DOCKER_LOG.restarted" ]; then
        started=after
      else
        : > "$PREVIEW_TEST_DOCKER_LOG.restarted"
      fi
    fi
    printf '%s true %s\n' aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa "$started"
    ;;
  'image inspect') exit 1 ;;
  'build --tag'|'rm --force') exit 0 ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, cleanup, err := DockerBrowserCommand(context.Background(), fake, "aiwb-alias-fixture", dir)
	if err != nil {
		t.Fatal(err)
	}
	args := cmd.Args
	for _, arg := range []string{
		"container:" + strings.Repeat("a", 64), "--read-only", "--interactive",
		"seccomp=" + filepath.Join(dir, "seccomp.json"),
	} {
		if !slices.Contains(args, arg) {
			t.Errorf("browser command missing %q: %v", arg, args)
		}
	}
	for _, arg := range []string{"--publish", "--mount", "--volume", "--privileged"} {
		if slices.Contains(args, arg) {
			t.Errorf("browser command shares resources through %q: %v", arg, args)
		}
	}
	cleanup()
	cleanup()
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	name := args[slices.Index(args, "--name")+1]
	if !strings.Contains(string(calls), "build --tag aiwb/preview:") || strings.Count(string(calls), "rm --force -- "+name) != 1 {
		t.Fatalf("unexpected Docker calls: %s", calls)
	}

	t.Setenv("PREVIEW_TEST_DOCKER_RESTARTING", "yes")
	_, _, err = DockerBrowserCommand(context.Background(), fake, "aiwb-alias-fixture", dir)
	if err == nil || !strings.Contains(err.Error(), "restarted") {
		t.Fatalf("Docker account restarted during preparation: %v", err)
	}
}
