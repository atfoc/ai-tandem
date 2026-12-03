package preview

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Grant is a remembered approval, stored per project.
type Grant struct {
	Project     string `json:"project"`
	Kind        string `json:"kind"` // launch, attach, origin
	Key         string `json:"key"`  // launch: config name; attach/origin: origin key
	Fingerprint string `json:"fingerprint,omitempty"`
}

type grantStore struct {
	mu   sync.Mutex
	path string
	list []Grant
}

func loadGrants(path string) *grantStore {
	g := &grantStore{path: path}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &g.list)
		}
	}
	return g
}

func (g *grantStore) saveLocked() {
	if g.path == "" {
		return
	}
	data, err := json.MarshalIndent(g.list, "", "  ")
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(g.path), 0o700) != nil {
		return
	}
	tmp := g.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, g.path)
	}
}

func (g *grantStore) has(project, kind, key, fingerprint string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.ContainsFunc(g.list, func(x Grant) bool {
		return x.Project == project && x.Kind == kind && x.Key == key && x.Fingerprint == fingerprint
	})
}

// previous returns the fingerprint of an older launch grant with the same name.
func (g *grantStore) previous(project, kind, key string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, x := range g.list {
		if x.Project == project && x.Kind == kind && x.Key == key {
			return x.Fingerprint, true
		}
	}
	return "", false
}

func (g *grantStore) add(x Grant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// A launch grant for the same name is replaced when its command changes.
	g.list = slices.DeleteFunc(g.list, func(y Grant) bool {
		return y.Project == x.Project && y.Kind == x.Kind && y.Key == x.Key
	})
	g.list = append(g.list, x)
	g.saveLocked()
}

func (g *grantStore) revoke(x Grant) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.list)
	g.list = slices.DeleteFunc(g.list, func(y Grant) bool {
		return y.Project == x.Project && y.Kind == x.Kind && y.Key == x.Key && (x.Fingerprint == "" || y.Fingerprint == x.Fingerprint)
	})
	if len(g.list) != n {
		g.saveLocked()
		return true
	}
	return false
}

func (g *grantStore) forProject(project string) []Grant {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []Grant{}
	for _, x := range g.list {
		if x.Project == project {
			out = append(out, x)
		}
	}
	return out
}

// project is the key that owns a scope's grants.
func (m *Manager) project(scope Scope) string {
	if scope.Project != "" {
		return scope.Project
	}
	if m.options.Project != nil {
		if p := m.options.Project(scope); p != "" {
			return p
		}
	}
	return scope.Workspace
}

// Grants lists the remembered grants for the scope's project.
func (m *Manager) Grants(scope Scope) []Grant { return m.grants.forProject(m.project(scope)) }

// Revoke removes one remembered grant.
func (m *Manager) Revoke(scope Scope, kind, key string) bool {
	return m.grants.revoke(Grant{Project: m.project(scope), Kind: kind, Key: key})
}

// originKey makes localhost, 127.0.0.1 and [::1] on the same scheme and port one origin.
func originKey(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return origin
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "::1" || net.ParseIP(host).IsLoopback() {
		port := u.Port()
		if port == "" {
			return u.Scheme + "://loopback"
		}
		return u.Scheme + "://loopback:" + port
	}
	return origin
}

func containsOrigin(list []string, origin string) bool {
	key := originKey(origin)
	return slices.ContainsFunc(list, func(o string) bool { return originKey(o) == key })
}

// expandOrigin lists every spelling the browser and its proxy must accept.
func expandOrigin(origin string) []string {
	if originKey(origin) == origin {
		return []string{origin}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return []string{origin}
	}
	out := []string{}
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
		h := host
		if port := u.Port(); port != "" {
			h = host + ":" + port
		}
		out = append(out, u.Scheme+"://"+h)
	}
	return out
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && localPreviewHost(u.Hostname())
}
