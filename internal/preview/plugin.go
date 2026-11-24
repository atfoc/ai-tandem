package preview

import (
	"embed"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

//go:embed all:claude-plugin
var claudePlugin embed.FS

// MaterializeClaudePlugin puts the shipped skills under the host or account
// configuration directory. The account root must already exist.
func MaterializeClaudePlugin(root string) (string, error) {
	const dir = "tandem-preview-plugin"
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	err = fs.WalkDir(claudePlugin, "claude-plugin", func(name string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative := dir + name[len("claude-plugin"):]
		if ent.IsDir() {
			return r.MkdirAll(filepath.FromSlash(relative), 0o700)
		}
		b, err := claudePlugin.ReadFile(name)
		if err != nil {
			return err
		}
		// The root owns these app files. Resolve the directory through Root so an
		// account-installed symlink cannot select an arbitrary destination.
		parent, err := r.OpenRoot(filepath.FromSlash(path.Dir(relative)))
		if err != nil {
			return err
		}
		defer parent.Close()
		target := path.Base(relative)
		if current, err := parent.ReadFile(target); err == nil && string(current) == string(b) {
			return nil
		}
		temp := ".preview-" + newID()
		f, err := parent.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer parent.Remove(temp)
		_, err = f.Write(b)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		return parent.Rename(temp, target)
	})
	if err != nil {
		return "", err
	}
	return filepath.Join(root, dir), nil
}
