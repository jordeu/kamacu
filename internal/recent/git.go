package recent

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"kamacu/internal/github"
)

// Checkout separates the exact working directory (possibly a subdirectory)
// from its worktree root and the main checkout used for project identity.
type Checkout struct {
	Root, RepoPath, Repo, Branch string
}

func (c Checkout) Identity() string {
	if c.Repo != "" {
		return strings.ToLower(c.Repo)
	}
	return c.RepoPath
}

// Keep credentials and unrelated hosts out of the project proposal.
func githubOrigin(origin string) string {
	var ref string
	if path, ok := strings.CutPrefix(origin, "git@github.com:"); ok {
		ref = path
	} else if u, err := url.Parse(origin); err == nil && strings.EqualFold(u.Hostname(), "github.com") {
		switch u.Scheme {
		case "ssh", "https", "http", "git":
			ref = u.Path
		}
	}
	repo, _ := github.ParseRepoRef(strings.TrimSuffix(ref, "/"))
	return repo
}

// Resolve never fetches or switches branches. Git's common directory groups
// linked worktrees even for repositories without an origin.
func Resolve(ctx context.Context, cwd string) (Checkout, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	git := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	if !filepath.IsAbs(cwd) || !directory(cwd) {
		return Checkout{}, false
	}
	root, common, ok := strings.Cut(git("rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir"), "\n")
	if !ok || !filepath.IsAbs(root) || !filepath.IsAbs(common) || strings.Contains(common, "\n") {
		return Checkout{}, false
	}
	c := Checkout{Root: root, RepoPath: root, Branch: git("symbolic-ref", "--quiet", "--short", "HEAD")}
	if filepath.Base(common) == ".git" {
		c.RepoPath = filepath.Dir(common)
	}
	c.Repo = githubOrigin(git("remote", "get-url", "origin"))
	return c, true
}
