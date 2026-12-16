package projectcontext

import (
	"os"
	"path/filepath"
	"strings"
)

// ClaudePlugin builds a private session plugin so only selected, described skills are discoverable.
// Claude otherwise uses the first body line as the description and can load
// unrelated plugin components (such as hooks) from the context root.
func ClaudePlugin(dir string) (string, func(), error) {
	if dir == "" {
		return "", nil, nil
	}
	skills, err := os.ReadDir(filepath.Join(dir, "skills"))
	if err != nil {
		return "", nil, err
	}
	var plugin string
	var cleanup func()
	for _, entry := range skills {
		source := filepath.Join(dir, "skills", entry.Name())
		meta, ok, err := metadata(filepath.Join(source, "SKILL.md"), true)
		if err != nil || !ok || !meta.validHeader || strings.TrimSpace(meta.Description) == "" {
			continue
		}
		if plugin == "" {
			root, err := os.MkdirTemp("", "kamacu-claude-*")
			if err != nil {
				return "", nil, err
			}
			cleanup = func() { _ = os.RemoveAll(root) }
			plugin = filepath.Join(root, "context")
			if err := os.MkdirAll(filepath.Join(plugin, "skills"), 0700); err != nil {
				cleanup()
				return "", nil, err
			}
		}
		if err := os.Symlink(source, filepath.Join(plugin, "skills", entry.Name())); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return plugin, cleanup, nil
}
