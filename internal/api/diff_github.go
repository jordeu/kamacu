package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"kamacu/internal/diff"
	"kamacu/internal/github"
)

// Only send the repository identity and the selected destination. A remote
// URL can include credentials, and the task's local branch can be private.
type diffGitHub struct {
	Repository    string            `json:"repository"`
	Branch        string            `json:"branch,omitempty"`
	DefaultBranch string            `json:"defaultBranch,omitempty"`
	PRNumber      int64             `json:"prNumber,omitempty"`
	PRFiles       map[string]string `json:"prFiles,omitempty"`
	Missing       map[string]bool   `json:"missing,omitempty"`
}

func githubRemoteRepo(raw string) string {
	// A bare owner/name is valid in project settings but is a local path
	// when read from git remote. Require a GitHub host here.
	raw = strings.TrimSuffix(raw, "/")
	if !strings.HasPrefix(raw, "git@github.com:") {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "ssh" && u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "git") {
			return ""
		}
		if !strings.EqualFold(u.Hostname(), "github.com") && !(u.Scheme == "ssh" && strings.EqualFold(u.Hostname(), "ssh.github.com")) {
			return ""
		}
		raw = u.Path
	}
	repo, _ := github.ParseRepoRef(raw)
	return repo
}

// These optional lookups must not trigger a network fetch in a partial clone.
func diffGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

// Like Diff's unpushed markers, use this checkout's tracking refs. Opening
// the tab never contacts a remote to discover a branch or requires gh.
func (h *diffHandlers) githubForDiff(ctx context.Context, id int64, d *diff.Diff) *diffGitHub {
	var configured string
	var review int64
	if err := h.db.QueryRowContext(ctx, `SELECT COALESCE(p.github_repo,''), COALESCE(t.pr_number,0)
		FROM tasks t JOIN projects p ON p.id=t.project_id WHERE t.id=?`, id).Scan(&configured, &review); err != nil {
		return nil
	}
	configured, _ = github.ParseRepoRef(configured)
	type remote struct{ name, repo string }
	var remotes []remote
	list, _ := diffGit(ctx, d.WorktreePath, "remote", "-v")
	for line := range strings.SplitSeq(list, "\n") {
		name, raw, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		raw, _, fetch := strings.Cut(raw, " (fetch)")
		if repo := githubRemoteRepo(raw); fetch && repo != "" {
			remotes = append(remotes, remote{name, repo})
			if name == "origin" {
				last := len(remotes) - 1
				remotes[0], remotes[last] = remotes[last], remotes[0]
			}
		}
	}
	// A fork may have the pushed task branch even when the project is
	// linked to upstream. Prefer origin, then the other GitHub remotes.
	target := &diffGitHub{Repository: configured}
	if len(remotes) > 0 {
		if target.Repository == "" {
			target.Repository = remotes[0].repo
		}
		args := []string{"for-each-ref", "--format=%(refname)%00%(symref)"}
		for _, r := range remotes {
			prefix := "refs/remotes/" + r.name + "/"
			args = append(args, prefix+"HEAD")
			if d.Branch != "" {
				args = append(args, prefix+d.Branch)
			}
		}
		out, _ := diffGit(ctx, d.WorktreePath, args...)
		refs := map[string]string{}
		for line := range strings.SplitSeq(out, "\n") {
			ref, symref, _ := strings.Cut(line, "\x00")
			refs[ref] = symref
		}
		for _, r := range remotes {
			prefix := "refs/remotes/" + r.name + "/"
			if _, pushed := refs[prefix+d.Branch]; d.Branch != "" && pushed {
				target.Repository, target.Branch = r.repo, d.Branch
				target.Missing = missingOnBranch(ctx, d, prefix+d.Branch)
				return target
			}
			if strings.EqualFold(r.repo, target.Repository) && target.DefaultBranch == "" {
				if head, ok := strings.CutPrefix(refs[prefix+"HEAD"], prefix); ok {
					target.DefaultBranch = head
				}
			}
		}
	}
	if target.Repository == "" {
		return nil
	}
	if review == 0 {
		// Incidental mentions and links to unrelated repositories are not
		// evidence that this diff is part of the PR.
		_ = h.db.QueryRowContext(ctx, `SELECT number FROM task_pr_links
			WHERE task_id=? AND repository=? COLLATE NOCASE AND role='implementation'
			ORDER BY corrected DESC, linked_at DESC, observed_at DESC, number DESC LIMIT 1`,
			id, target.Repository).Scan(&review)
	}
	if review > 0 {
		target.PRNumber = review
		target.PRFiles = make(map[string]string, len(d.Files))
		// The Files changed page anchors each path by its SHA-256, with
		// separate L/R line suffixes. This also works for fork PRs.
		for _, f := range d.Files {
			target.PRFiles[f.Path] = fmt.Sprintf("%x", sha256.Sum256([]byte(f.Path)))
		}
	}
	return target
}

// Avoid linking to a 404 for a local addition or a rename since the last
// push. Query only candidate paths in bounded batches, never once per file.
func missingOnBranch(ctx context.Context, d *diff.Diff, ref string) map[string]bool {
	missing := map[string]bool{}
	var paths []string
	for _, file := range d.Files {
		if file.Status == "new" || file.Status == "renamed" {
			paths = append(paths, file.Path)
		}
	}
	for len(paths) > 0 {
		batch := paths[:min(len(paths), 100)]
		paths = paths[len(batch):]
		args := []string{"--literal-pathspecs", "ls-tree", "--name-only", "-z", ref, "--"}
		out, err := diffGit(ctx, d.WorktreePath, append(args, batch...)...)
		if err != nil {
			continue
		}
		for _, path := range batch {
			missing[path] = true
		}
		for path := range strings.SplitSeq(out, "\x00") {
			delete(missing, path)
		}
	}
	return missing
}
