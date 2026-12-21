package api

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"kamacu/internal/store"
)

func TestGitHubRemoteRepo(t *testing.T) {
	for raw, want := range map[string]string{
		"git@github.com:Org/project.git":                  "Org/project",
		"ssh://git@github.com/Org/project.git":            "Org/project",
		"ssh://git@ssh.github.com:443/Org/project.git":    "Org/project",
		"https://user:secret@github.com/Org/project.git/": "Org/project",
		"git://github.com/Org/project":                    "Org/project",
		"git@gitlab.com:Org/project.git":                  "",
		"https://github.com.example.com/Org/project":      "",
		"https://github.com@elsewhere.test/Org/project":   "",
		"file:///tmp/project":                             "",
		"Org/project":                                     "",
		"../project":                                      "",
	} {
		if got := githubRemoteRepo(raw); got != want {
			t.Errorf("%s → %q, want %q", raw, got, want)
		}
	}
}

func TestDiffGitHub(t *testing.T) {
	srv, db, _ := newDiffServerDB(t)
	repo := gitRepoWithCommit(t)
	id, root := provisionTaskWithWorktree(t, srv, repo)
	load := func() map[string]any {
		t.Helper()
		code, body := doJSON(t, "GET", fmt.Sprintf("%s/api/tasks/%d/diff", srv.URL, id), nil)
		if code != 200 {
			t.Fatal(code, body)
		}
		target, _ := body["github"].(map[string]any)
		return target
	}
	if got := load(); got != nil {
		t.Fatalf("local project: %v", got)
	}
	// Use a non-origin remote so the existing diff base fetch stays offline.
	gitC(t, repo, "remote", "add", "upstream", "git@github.com:Org/project.git")
	gitC(t, repo, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	gitC(t, repo, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	if got := load(); got["repository"] != "Org/project" || got["defaultBranch"] != "trunk" || got["branch"] != nil {
		t.Fatalf("unpushed task: %v", got)
	}
	if _, err := db.Exec("UPDATE projects SET github_repo='Org/project'"); err != nil {
		t.Fatal(err)
	}
	gitC(t, repo, "remote", "remove", "upstream")
	if got := load(); got["repository"] != "Org/project" || got["branch"] != nil {
		t.Fatalf("project integration without a remote: %v", got)
	}
	link := func(project string, number int64, role string) {
		t.Helper()
		if err := store.PutPRLink(t.Context(), db, store.PRLink{
			TaskID: id, Repository: project, Number: number, Role: role,
			Source: "test", Evidence: "test", ObservedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	link("org/project", 7, "incidental")
	link("org/elsewhere", 8, "implementation")
	if got := load(); got["prNumber"] != nil {
		t.Fatalf("unrelated PR: %v", got)
	}
	const path = "src/file #1.ts"
	putGuidance(t, filepath.Join(root, path), "test\n")
	link("org/project", 42, "implementation")
	if got := load(); got["prNumber"] != float64(42) || got["prFiles"].(map[string]any)[path] != fmt.Sprintf("%x", sha256.Sum256([]byte(path))) {
		t.Fatalf("PR fallback: %v", got)
	}
	gitC(t, root, "remote", "add", "origin", "https://github.com/Fork/project.git")
	branch := gitC(t, root, "branch", "--show-current")
	ref := "refs/remotes/origin/" + branch
	gitC(t, root, "update-ref", ref, "HEAD")
	if got := load(); got["branch"] != branch || got["repository"] != "Fork/project" || got["prNumber"] != nil || got["missing"].(map[string]any)[path] != true {
		t.Fatalf("pushed task with a local-only file: %v", got)
	}
	gitC(t, root, "add", path)
	gitC(t, root, "commit", "-m", "New file")
	gitC(t, root, "update-ref", ref, "HEAD")
	if got := load(); got["branch"] != branch || got["missing"] != nil {
		t.Fatalf("published file: %v", got)
	}
	gitC(t, root, "checkout", "--detach")
	if _, err := db.Exec("UPDATE tasks SET source='github_pr',pr_number=19 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if got := load(); got["prNumber"] != float64(19) || got["branch"] != nil {
		t.Fatalf("detached PR review: %v", got)
	}
}
