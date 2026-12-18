package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"kamacu/internal/settings"
)

type unregisteredFolder struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // missing_metadata | broken_link
}

var taskFolderName = regexp.MustCompile(`^[a-z0-9-]+-[1-9][0-9]*$`)

// Git can lose its worktree registration even when permissions prevented it
// from deleting all the files. Report possible leftovers separately from the
// Git inventory. Folder names alone never grant permission to remove them.
func (h *cleanupPanelHandlers) unregisteredFolders(ctx context.Context, groups []enumProject) []unregisteredFolder {
	raw, err := settings.Get(h.db, settings.KeyWorktreeBase)
	if err != nil {
		return nil
	}
	root := h.wt.Root
	if raw != settings.Defaults[settings.KeyWorktreeBase] {
		root, err = settings.ExpandHome(strings.TrimSpace(raw))
	}
	if err != nil || !filepath.IsAbs(root) {
		return nil
	}
	adopted, err := loadAdoptedDirectories(ctx, h.db)
	if err != nil {
		return nil
	}
	known := make(map[string]bool)
	projects := make(map[string]bool)
	for _, group := range groups {
		projects[filepath.Base(group.meta.repoPath)] = true
		known[filepath.Clean(group.meta.repoPath)] = true
		for _, wt := range group.worktrees {
			known[filepath.Clean(wt.path)] = true
		}
	}

	// Only inspect the two directory levels created by worktree.PathUnder.
	// A custom base may be shared with unrelated files (even the home
	// directory), so only visit known project folders there. Skip symlinks.
	var found []unregisteredFolder
	repos, _ := os.ReadDir(root)
	for _, repo := range repos {
		if !repo.IsDir() || (root != h.wt.Root && !projects[repo.Name()]) {
			continue
		}
		dir := filepath.Join(root, repo.Name())
		children, _ := os.ReadDir(dir)
		for _, child := range children {
			if ctx.Err() != nil {
				return found
			}
			path := filepath.Join(dir, child.Name())
			if !child.IsDir() || known[path] || adopted.protects(path) {
				continue
			}
			if reason := missingMetadata(path); reason != "" {
				found = append(found, unregisteredFolder{Path: path, Reason: reason})
			}
		}
	}
	return found
}

func missingMetadata(path string) string {
	link := filepath.Join(path, ".git")
	info, err := os.Lstat(link)
	if os.IsNotExist(err) && taskFolderName.MatchString(filepath.Base(path)) {
		return "missing_metadata"
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return ""
	}
	data, err := os.ReadFile(link)
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if err != nil || !ok || target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(path, target)
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		return "broken_link"
	}
	return ""
}
