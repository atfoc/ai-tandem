package preview

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	launchFilename = ".claude/launch.json"
	maxLaunchBytes = 256 << 10
)

// LaunchRequest selects a launch.json entry, an existing URL, or an explicit
// command. An explicit command may name its working directory and preview URL.
type LaunchRequest struct {
	Name       string            `json:"name,omitempty"`
	URL        string            `json:"url,omitempty"`
	Executable string            `json:"executable,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Port       int               `json:"port,omitempty"`
	AutoPort   *bool             `json:"autoPort,omitempty"`
}

// LaunchConfig is the command and origin that a caller authorizes before
// starting a preview. Workspace and cwd are canonical absolute directories.
// An empty Executable attaches to an existing server.
type LaunchConfig struct {
	Workspace  string
	Name       string
	Cwd        string
	Executable string
	Args       []string
	Env        map[string]string
	URL        string
	Port       int
	AutoPort   *bool
	AutoVerify *bool
}

// LaunchDescription is the launch configuration that can safely appear in the
// tools list and the command approval card.
type LaunchDescription struct {
	Name       string   `json:"name"`
	URL        string   `json:"url,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Executable string   `json:"executable,omitempty"`
	Args       []string `json:"args,omitempty"`
	EnvKeys    []string `json:"envKeys,omitempty"`
	Port       int      `json:"port,omitempty"`
	AutoPort   *bool    `json:"autoPort,omitempty"`
	AutoVerify *bool    `json:"autoVerify,omitempty"`
	Attached   bool     `json:"attached"`
	Error      string   `json:"error,omitempty"`
}

type launchFile struct {
	AutoVerify     *bool         `json:"autoVerify"`
	Configurations []launchEntry `json:"configurations"`
}

type launchEntry struct {
	Name              string            `json:"name"`
	Cwd               string            `json:"cwd"`
	RuntimeExecutable string            `json:"runtimeExecutable"`
	RuntimeArgs       []string          `json:"runtimeArgs"`
	Program           string            `json:"program"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env"`
	Port              *int              `json:"port"`
	URL               string            `json:"url"`
	AutoPort          *bool             `json:"autoPort"`
}

func (c LaunchConfig) Attached() bool { return c.Executable == "" }

// Fingerprint distinguishes the actual launch configuration (including
// environment values) from the redacted description shown for approval.
func (c LaunchConfig) Fingerprint() string {
	rel := c
	rel.Workspace = ""
	rel.Cwd = c.relative(c.Cwd)
	rel.Args = make([]string, len(c.Args))
	for i, arg := range c.Args {
		rel.Args[i] = c.relative(arg)
	}
	rel.Executable = c.relative(c.Executable)
	data, _ := json.Marshal(rel) // The fields are all JSON-native values.
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// relative makes paths inside the workspace workspace-relative so a Git worker
// clone or linked worktree fingerprints like the source checkout.
func (c LaunchConfig) relative(value string) string {
	if c.Workspace == "" || !filepath.IsAbs(value) {
		return value
	}
	if rel, err := filepath.Rel(c.Workspace, value); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "." + string(os.PathSeparator) + rel
	}
	return value
}

func (c LaunchConfig) Describe() LaunchDescription {
	r := launchRedactor(c)
	keys := make([]string, 0, len(c.Env))
	for key := range c.Env {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	args := make([]string, len(c.Args))
	for i, arg := range c.Args {
		args[i] = r.Replace(arg)
	}
	return LaunchDescription{
		Name: c.Name, Cwd: c.Cwd, Executable: r.Replace(c.Executable), Args: args,
		EnvKeys: keys, URL: displayLaunchURL(c.URL), Port: c.Port, AutoPort: c.AutoPort,
		AutoVerify: c.AutoVerify, Attached: c.Attached(),
	}
}

// FindConfigs lists the active checkout's launch entries. An invalid entry
// carries an error so the other named configurations can still be selected.
func FindConfigs(workspace string) ([]LaunchDescription, error) {
	root, err := previewWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	file, err := loadLaunchFile(root)
	if errors.Is(err, os.ErrNotExist) {
		return []LaunchDescription{}, nil
	}
	if err != nil {
		return nil, err
	}
	list := make([]LaunchDescription, 0, len(file.Configurations))
	for _, entry := range file.Configurations {
		cfg, err := resolveEntry(root, entry, file.AutoVerify)
		if err != nil {
			list = append(list, LaunchDescription{Name: entry.Name, Error: err.Error()})
		} else {
			list = append(list, cfg.Describe())
		}
	}
	return list, nil
}

func ResolveLaunch(workspace string, req LaunchRequest) (LaunchConfig, error) {
	root, err := previewWorkspace(workspace)
	if err != nil {
		return LaunchConfig{}, err
	}
	if req.URL != "" || req.Executable != "" {
		if req.Executable == "" && (req.Cwd != "" || len(req.Args) != 0 || len(req.Env) != 0 || req.Port != 0 || req.AutoPort != nil) {
			return LaunchConfig{}, errors.New("an attached preview accepts a URL and an optional name")
		}
		if req.Name == "" {
			req.Name = "Preview"
		}
		var port *int
		if req.Port != 0 {
			port = &req.Port
		}
		return resolveEntry(root, launchEntry{
			Name: req.Name, Cwd: req.Cwd, RuntimeExecutable: req.Executable, RuntimeArgs: req.Args,
			Env: req.Env, Port: port, URL: req.URL, AutoPort: req.AutoPort,
		}, nil)
	}
	if req.Cwd != "" || len(req.Args) != 0 || len(req.Env) != 0 || req.Port != 0 || req.AutoPort != nil {
		return LaunchConfig{}, errors.New("select a named configuration, supply an existing URL, or specify a preview executable")
	}
	file, err := loadLaunchFile(root)
	if errors.Is(err, os.ErrNotExist) {
		return LaunchConfig{}, fmt.Errorf("%s is missing from the selected workspace. Attach to a running URL or provide a launch command", launchFilename)
	}
	if err != nil {
		return LaunchConfig{}, err
	}
	if req.Name == "" && len(file.Configurations) == 1 {
		return resolveEntry(root, file.Configurations[0], file.AutoVerify)
	}
	names := make([]string, 0, len(file.Configurations))
	for _, entry := range file.Configurations {
		if entry.Name == req.Name {
			return resolveEntry(root, entry, file.AutoVerify)
		}
		names = append(names, entry.Name)
	}
	if len(names) == 0 {
		return LaunchConfig{}, fmt.Errorf("%s contains no launch configurations", launchFilename)
	}
	if req.Name == "" {
		return LaunchConfig{}, fmt.Errorf("%s has several launch configurations. Select one of %s", launchFilename, strings.Join(names, ", "))
	}
	return LaunchConfig{}, fmt.Errorf("%s has no launch configuration %q. Select one of %s", launchFilename, req.Name, strings.Join(names, ", "))
}

func previewWorkspace(path string) (string, error) {
	if path == "" {
		return "", errors.New("choose a workspace to use Browser Preview")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve preview workspace: %w", err)
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve preview workspace: %w", err)
	}
	fi, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("read preview workspace: %w", err)
	}
	if !fi.IsDir() {
		return "", errors.New("the preview workspace must be a directory")
	}
	return root, nil
}

func confinedPath(root, base, value string) (string, error) {
	name := strings.ReplaceAll(value, "${workspaceFolder}", root)
	if !filepath.IsAbs(name) {
		name = filepath.Join(base, name)
	}
	inside := func(path string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
	}
	if !inside(name) {
		return "", errors.New("path must stay inside the selected workspace")
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", err
	}
	if !inside(resolved) {
		return "", errors.New("path resolves outside the selected workspace")
	}
	return resolved, nil
}

func loadLaunchFile(root string) (launchFile, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return launchFile{}, fmt.Errorf("read %s: %w", launchFilename, err)
	}
	defer dir.Close()
	fi, err := dir.Stat(launchFilename)
	if err != nil {
		return launchFile{}, fmt.Errorf("read %s: %w", launchFilename, err)
	}
	if !fi.Mode().IsRegular() {
		return launchFile{}, fmt.Errorf("%s must be a regular file", launchFilename)
	}
	f, err := dir.Open(launchFilename)
	if err != nil {
		return launchFile{}, fmt.Errorf("read %s: %w", launchFilename, err)
	}
	defer f.Close()
	fi, err = f.Stat()
	if err != nil {
		return launchFile{}, fmt.Errorf("read %s: %w", launchFilename, err)
	}
	if !fi.Mode().IsRegular() {
		return launchFile{}, fmt.Errorf("%s must be a regular file", launchFilename)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLaunchBytes+1))
	if err != nil {
		return launchFile{}, fmt.Errorf("read %s: %w", launchFilename, err)
	}
	if len(data) > maxLaunchBytes {
		return launchFile{}, fmt.Errorf("%s exceeds %d KiB", launchFilename, maxLaunchBytes>>10)
	}
	clean, err := cleanJSONC(data)
	if err != nil {
		return launchFile{}, fmt.Errorf("parse %s: %w", launchFilename, err)
	}
	var file launchFile
	if err := json.Unmarshal(clean, &file); err != nil {
		return launchFile{}, fmt.Errorf("parse %s: %w", launchFilename, err)
	}
	seen := make(map[string]bool)
	for i, entry := range file.Configurations {
		if !validName(entry.Name) {
			return launchFile{}, fmt.Errorf("%s configuration %d needs a name of 1–128 printable characters", launchFilename, i+1)
		}
		if seen[entry.Name] {
			return launchFile{}, fmt.Errorf("%s repeats configuration %q", launchFilename, entry.Name)
		}
		seen[entry.Name] = true
	}
	return file, nil
}

// cleanJSONC removes line and block comments and trailing commas without
// shifting JSON errors' offsets or disturbing strings containing URL syntax.
func cleanJSONC(data []byte) ([]byte, error) {
	data = bytes.Clone(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	inString := false
	for i := 0; i < len(data); i++ {
		switch {
		case inString:
			switch data[i] {
			case '\\':
				i++
			case '"':
				inString = false
			}
		case data[i] == '"':
			inString = true
		case data[i] == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				data[i] = ' '
				i++
			}
		case data[i] == '/' && i+1 < len(data) && data[i+1] == '*':
			start := i
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return nil, fmt.Errorf("unterminated block comment at byte %d", i+1)
			}
			i += end + 3
			for j := start; j <= i; j++ {
				if data[j] != '\n' && data[j] != '\r' {
					data[j] = ' '
				}
			}
		}
	}
	inString = false
	for i := 0; i < len(data); i++ {
		switch {
		case inString && data[i] == '\\':
			i++
		case data[i] == '"':
			inString = !inString
		case !inString && data[i] == ',':
			next := bytes.TrimLeft(data[i+1:], " \t\n\r")
			if len(next) > 0 && (next[0] == ']' || next[0] == '}') {
				data[i] = ' '
			}
		}
	}
	return data, nil
}

func validName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 128 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func resolveEntry(root string, entry launchEntry, autoVerify *bool) (LaunchConfig, error) {
	invalid := func(field string, err error) (LaunchConfig, error) {
		return LaunchConfig{}, fmt.Errorf("preview configuration %q, field %s: %w", entry.Name, field, err)
	}
	if !validName(entry.Name) {
		return invalid("name", errors.New("use 1–128 printable characters"))
	}
	cwd, err := confinedPath(root, root, entry.Cwd)
	if err != nil {
		return invalid("cwd", err)
	}
	fi, err := os.Stat(cwd)
	if err != nil {
		return invalid("cwd", err)
	}
	if !fi.IsDir() {
		return invalid("cwd", errors.New("the path must be a directory"))
	}
	cfg := LaunchConfig{Workspace: root, Name: entry.Name, Cwd: cwd, URL: entry.URL, Env: entry.Env, AutoPort: entry.AutoPort, AutoVerify: autoVerify}
	switch {
	case entry.Program != "" && entry.RuntimeExecutable != "":
		return invalid("program", errors.New("specify either program or runtimeExecutable"))
	case entry.Program != "":
		file, err := confinedPath(root, cwd, entry.Program)
		if err != nil {
			return invalid("program", err)
		}
		fi, err := os.Stat(file)
		if err != nil {
			return invalid("program", err)
		}
		if !fi.Mode().IsRegular() {
			return invalid("program", errors.New("the path must identify a regular file"))
		}
		cfg.Executable, cfg.Args = "node", append([]string{file}, entry.Args...)
	case entry.RuntimeExecutable != "":
		cfg.Executable = entry.RuntimeExecutable
		cfg.Args = slices.Clone(entry.RuntimeArgs)
		if strings.ContainsAny(cfg.Executable, "/\\") || filepath.VolumeName(cfg.Executable) != "" {
			cfg.Executable, err = confinedPath(root, cwd, cfg.Executable)
			if err != nil {
				return invalid("runtimeExecutable", err)
			}
		}
	default:
		if cfg.URL == "" {
			return invalid("url", errors.New("supply a URL or a launch executable"))
		}
	}
	if strings.IndexFunc(cfg.Executable, unicode.IsControl) >= 0 || strings.HasPrefix(cfg.Executable, "-") || strings.ContainsRune(cfg.Executable, '=') {
		return invalid("runtimeExecutable", errors.New("the command must name an executable"))
	}
	for _, arg := range cfg.Args {
		if strings.ContainsRune(arg, 0) {
			return invalid("arguments", errors.New("arguments cannot contain NUL bytes"))
		}
	}
	for key, value := range cfg.Env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.IndexFunc(key, unicode.IsControl) >= 0 || strings.ContainsRune(value, 0) {
			return invalid("env", errors.New("invalid environment variable name or value"))
		}
		switch upper := strings.ToUpper(key); {
		case strings.HasPrefix(upper, "AIWB_"), upper == "CLAUDE_CONFIG_DIR", upper == "CLAUDE_CODE_TMPDIR":
			return invalid("env", errors.New("the launch cannot set Tandem or Claude control variables"))
		}
	}
	if entry.Port != nil && (*entry.Port < 1 || *entry.Port > 65535) {
		return invalid("port", errors.New("use a number between 1 and 65535"))
	}
	if cfg.Attached() && (len(entry.RuntimeArgs) != 0 || len(entry.Args) != 0 || len(entry.Env) != 0 || entry.AutoPort != nil) {
		return invalid("url", errors.New("an attached preview cannot launch a command or set its environment"))
	}
	if entry.Port == nil {
		cfg.Port = 3000
	} else {
		cfg.Port = *entry.Port
	}
	if cfg.URL == "" {
		cfg.URL = "http://localhost:" + strconv.Itoa(cfg.Port)
	}
	u, err := launchURL(cfg.URL)
	if err != nil {
		return invalid("url", err)
	}
	if cfg.Attached() || entry.Port == nil && entry.URL != "" {
		cfg.Port = urlPort(u)
	} else if localPreviewHost(u.Hostname()) && cfg.Port != urlPort(u) {
		return invalid("url", errors.New("the URL port must match the launch port"))
	}
	cfg.URL = u.String()
	return cfg, nil
}

func launchURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return nil, errors.New("use a valid HTTP or HTTPS URL without credentials")
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("URL port must be between 1 and 65535")
		}
	}
	return u, nil
}

func urlPort(u *url.URL) int {
	if port, err := strconv.Atoi(u.Port()); err == nil {
		return port
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

func localPreviewHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback()
}

// displayLaunchURL is the stored/shown view of a URL: path, query and fragment
// are kept, and only values that look like secrets are replaced.
func displayLaunchURL(raw string) string {
	u, err := launchURL(raw)
	if err != nil {
		return ""
	}
	if u.RawQuery != "" {
		u.RawQuery = redactPairs(u.RawQuery)
	}
	if u.Fragment != "" {
		frag := u.EscapedFragment()
		if path, query, ok := strings.Cut(frag, "?"); ok && strings.HasPrefix(path, "/") {
			// Hash route such as #/projects/42?tab=a.
			frag = path + "?" + redactPairs(query)
		} else if strings.Contains(frag, "=") && !strings.HasPrefix(frag, "/") {
			// OAuth implicit flow: #access_token=...&state=...
			frag = redactPairs(frag)
		}
		u.Fragment = ""
		u.RawFragment = frag
		if decoded, err := url.PathUnescape(frag); err == nil {
			u.Fragment = decoded
		}
	}
	return u.String()
}

func redactPairs(query string) string {
	parts := strings.Split(query, "&")
	for i, part := range parts {
		key, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		if name, err := url.QueryUnescape(key); err == nil && secretURLKey(name) {
			parts[i] = key + "=%5Bredacted%5D"
		}
	}
	return strings.Join(parts, "&")
}

func secretURLKey(key string) bool {
	switch strings.ToLower(key) {
	case "code", "key", "sig", "signature", "auth", "state_token":
		return true
	}
	return sensitiveLaunchKey(key)
}

func launchRedactor(cfg LaunchConfig) *strings.Replacer {
	values := make([]string, 0, len(cfg.Env))
	for key, value := range cfg.Env {
		if value != "" && (len(value) >= 4 || sensitiveLaunchKey(key)) {
			values = append(values, value)
		}
	}
	if u, err := launchURL(cfg.URL); err == nil {
		for _, items := range u.Query() {
			for _, value := range items {
				if value != "" {
					values = append(values, value)
				}
			}
		}
	}
	for i, arg := range cfg.Args {
		key, value, assigned := strings.Cut(arg, "=")
		if !strings.HasPrefix(key, "-") || !sensitiveLaunchKey(key) {
			continue
		}
		if !assigned && i+1 < len(cfg.Args) && !strings.HasPrefix(cfg.Args[i+1], "-") {
			value = cfg.Args[i+1]
		}
		if value != "" {
			values = append(values, value)
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, len(values)*2)
	for _, value := range values {
		pairs = append(pairs, value, "[redacted]")
	}
	return strings.NewReplacer(pairs...)
}

func sensitiveLaunchKey(key string) bool {
	key = strings.ToLower(key)
	for _, word := range []string{"token", "secret", "password", "passphrase", "credential", "api-key", "api_key", "apikey", "auth"} {
		if strings.Contains(key, word) {
			return true
		}
	}
	return false
}
