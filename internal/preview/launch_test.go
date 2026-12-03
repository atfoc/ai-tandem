package preview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLaunchFixture(t *testing.T, dir, data string) {
	t.Helper()
	file := filepath.Join(dir, launchFilename)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewLaunchFile(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "apps", "web")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "server.js"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeLaunchFixture(t, dir, `{
		// Port selection and explicit verification can be tested separately.
		"autoVerify": false,
		"configurations": [
			{
				"name": "web",
				"cwd": "${workspaceFolder}/apps/web",
				"program": "server.js",
				"args": ["--token", "test-cli-token", "--port=3001"],
				"port": 3001,
				"autoPort": true,
				"env": {"FOO_KEY":"test-env-secret"},
				"url": "http://localhost:3001/?token=test-query-secret",
			},
			/* This second server already runs. */
			{"name":"api","url":"https://api.example.test/check?literal=%2F%2A"},
			{"name":"broken","runtimeExecutable":"npm","port":65536},
		],
	}`)
	configs, err := FindConfigs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 3 || configs[0].Name != "web" || !configs[1].Attached || !strings.Contains(configs[2].Error, "port") {
		t.Fatalf("configurations = %+v", configs)
	}
	cfg, err := ResolveLaunch(dir, LaunchRequest{Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	canonicalProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Executable != "node" || cfg.Cwd != canonicalProject || cfg.Args[0] != filepath.Join(canonicalProject, "server.js") || cfg.AutoVerify == nil || *cfg.AutoVerify {
		t.Fatalf("resolved configuration = %+v", cfg)
	}
	data, err := json.Marshal(configs)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"test-cli-token", "test-env-secret", "test-query-secret"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("configuration leaked %q: %s", secret, data)
		}
	}
	key := cfg.Fingerprint()
	cfg.Env["FOO_KEY"] = "changed"
	if key == cfg.Fingerprint() {
		t.Fatal("the approval fingerprint must include the actual environment value")
	}
	_, err = ResolveLaunch(dir, LaunchRequest{})
	if err == nil || !strings.Contains(err.Error(), "web, api, broken") {
		t.Fatalf("ambiguous launch = %v", err)
	}
}

func TestPreviewLaunchConfinement(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if _, err := ResolveLaunch(root, LaunchRequest{Executable: "npm", Cwd: ".."}); err == nil {
		t.Fatal("a launch cwd may not escape the selected workspace")
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("could not create symlink: %v", err)
	}
	if _, err := ResolveLaunch(root, LaunchRequest{Executable: "npm", Cwd: "link"}); err == nil {
		t.Fatal("a launch cwd symlink may not escape the selected workspace")
	}
	if err := os.WriteFile(filepath.Join(outside, "run"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLaunch(root, LaunchRequest{Executable: "./link/run"}); err == nil {
		t.Fatal("an executable symlink may not escape the selected workspace")
	}
	if err := os.WriteFile(filepath.Join(outside, "launch.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	if _, err := FindConfigs(root); err == nil {
		t.Fatal("launch config cannot be read through a link to an outside folder")
	}
}

func TestPreviewLaunchAttach(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"file:///tmp/index.html", "http://alice:password@localhost/", "http://localhost:99999/"} {
		if _, err := ResolveLaunch(root, LaunchRequest{URL: bad}); err == nil {
			t.Errorf("accepted URL %q", bad)
		}
	}
	cfg, err := ResolveLaunch(root, LaunchRequest{URL: "https://localhost:8443/login#/projects/42?tab=a&token=abc"})
	if err != nil || !cfg.Attached() || cfg.Port != 8443 {
		t.Fatalf("attachment = %+v, %v", cfg, err)
	}
	if got := cfg.Describe().URL; strings.Contains(got, "abc") || !strings.Contains(got, "#/projects/42?tab=a&token=%5Bredacted%5D") {
		t.Fatalf("hash route or secret handled wrongly: %s", got)
	}
	for raw, want := range map[string]string{
		"http://localhost:1/#/login":                 "http://localhost:1/#/login",
		"http://localhost:1/#access_token=x&state=y": "http://localhost:1/#access_token=%5Bredacted%5D&state=y",
		"http://localhost:1/?token=x&tab=a":          "http://localhost:1/?token=%5Bredacted%5D&tab=a",
	} {
		if got := displayLaunchURL(raw); got != want {
			t.Errorf("displayLaunchURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestHashRouteSurvivesEverywhere(t *testing.T) {
	const raw = "http://localhost:5173/#/fixture?name=fight-boss"
	cfg, err := ResolveLaunch(t.TempDir(), LaunchRequest{URL: raw})
	if err != nil || cfg.URL != raw {
		t.Fatalf("resolved URL = %q, %v", cfg.URL, err)
	}
	if got := displayLaunchURL(raw); got != raw {
		t.Fatalf("display URL = %q", got)
	}
}
