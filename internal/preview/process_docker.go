package preview

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const previewDockerCommandTimeout = 5 * time.Second

// DockerBrowserCommand prepares a browser worker in a separate container that
// shares only the account's network namespace. Its stdio is the control
// channel. cleanup removes this worker by its unique name when it is done.
// ctx bounds preparation, including an image build on first use, and is not
// tied to the worker's lifetime.
func DockerBrowserCommand(ctx context.Context, dockerBin, accountContainer, bundleDir string) (*exec.Cmd, func(), error) {
	if dockerBin == "" {
		dockerBin = "docker"
	}
	if accountContainer == "" {
		return nil, nil, errors.New("no running Docker account was selected for this preview")
	}
	image, seccomp, err := previewDockerImage(bundleDir)
	if err != nil {
		return nil, nil, err
	}
	accountID, err := previewDockerAccount(ctx, dockerBin, accountContainer)
	if err != nil {
		return nil, nil, err
	}
	if err := preparePreviewDockerImage(ctx, dockerBin, image, bundleDir); err != nil {
		return nil, nil, err
	}
	// The account may have been recreated while its browser image built.
	current, err := previewDockerAccount(ctx, dockerBin, accountContainer)
	if err != nil {
		return nil, nil, err
	}
	if accountID != current {
		return nil, nil, errors.New("the Claude account restarted while the browser image was preparing. Retry Preview")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	name := "aiwb-preview-" + strings.ToLower(rand.Text())
	cmd := exec.Command(dockerBin, "run",
		"--name", name, "--label", "ai-whiteboard.preview=true",
		"--rm", "--init", "--interactive", "--network", "container:"+accountID.id,
		"--read-only", "--tmpfs", "/tmp:rw,nosuid,nodev,mode=1777,size=512m",
		"--shm-size", "256m", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--security-opt", "seccomp="+seccomp,
		"--env", "HOME=/tmp", "--env", "XDG_CONFIG_HOME=/tmp", "--env", "XDG_CACHE_HOME=/tmp",
		"--", image,
	)
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), previewDockerCommandTimeout)
			defer cancel()
			_ = exec.CommandContext(ctx, dockerBin, "rm", "--force", "--", name).Run()
		})
	}
	return cmd, cleanup, nil
}

type previewAccountNetwork struct {
	id      string
	started string
}

func previewDockerAccount(ctx context.Context, bin, account string) (previewAccountNetwork, error) {
	ctx, cancel := context.WithTimeout(ctx, previewDockerCommandTimeout)
	defer cancel()
	result, err := boundedPreviewDocker(ctx, bin, "container", "inspect", "--format", "{{.Id}} {{.State.Running}} {{.State.StartedAt}}", "--", account)
	if err != nil {
		return previewAccountNetwork{}, fmt.Errorf("find Claude account network: %w", err)
	}
	fields := strings.Fields(result)
	if len(fields) != 3 || fields[1] != "true" {
		return previewAccountNetwork{}, errors.New("the Claude account container is not running")
	}
	n, err := hex.DecodeString(fields[0])
	if err != nil || len(n) != sha256.Size {
		return previewAccountNetwork{}, errors.New("Docker reported an invalid Claude account container ID")
	}
	return previewAccountNetwork{id: fields[0], started: fields[2]}, nil
}

func previewDockerImage(dir string) (image, seccomp string, err error) {
	var files = []string{"Dockerfile", "seccomp.json", "worker.mjs", "origins.mjs", "package.json"}
	for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json"} {
		if _, err := os.Stat(filepath.Join(dir, lock)); err == nil {
			files = append(files, lock)
		}
	}
	h := sha256.New()
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return "", "", fmt.Errorf("the Docker browser bundle is incomplete (%s): %w", name, err)
		}
		io.WriteString(h, name+"\x00")
		const maxWorkerFile = 16 << 20
		n, copyErr := io.Copy(h, io.LimitReader(f, maxWorkerFile+1))
		f.Close()
		if copyErr != nil {
			return "", "", fmt.Errorf("read Docker browser bundle %s: %w", name, copyErr)
		}
		if n > maxWorkerFile {
			return "", "", fmt.Errorf("Docker browser bundle file %s exceeds the size limit", name)
		}
		io.WriteString(h, "\x00")
	}
	seccomp, err = filepath.Abs(filepath.Join(dir, "seccomp.json"))
	if err != nil {
		return "", "", err
	}
	return "aiwb/preview:" + hex.EncodeToString(h.Sum(nil)[:12]), seccomp, nil
}

func preparePreviewDockerImage(ctx context.Context, bin, image, dir string) error {
	inspectCtx, cancel := context.WithTimeout(ctx, previewDockerCommandTimeout)
	_, err := boundedPreviewDocker(inspectCtx, bin, "image", "inspect", "--format", "{{.Id}}", "--", image)
	cancel()
	if err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := boundedPreviewDocker(ctx, bin, "build", "--tag", image, "--", dir); err != nil {
		return fmt.Errorf("prepare the Docker browser image: %w", err)
	}
	return nil
}

func boundedPreviewDocker(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = previewStopGrace
	var log processLog
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		output := strings.TrimSpace(log.String())
		if len(output) > 4<<10 {
			output = output[len(output)-(4<<10):]
		}
		if output == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, output)
	}
	return strings.TrimSpace(log.String()), nil
}
