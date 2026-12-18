package worktree

// Hermetic tests for the reaper's conservative-gate primitives (D-05 gates
// b/c). Real git in t.TempDir() repos, no network, no gh — mirroring the
// existing worktree_test.go git fixtures (makeRepo/makeWorktree/gitCmd).

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnpushedCount: rev-list <base>..HEAD. On a fresh worktree there are zero
// commits ahead of HEAD; after a LOCAL commit (invisible to porcelain — the
// whole reason this gate exists, Pitfall 1) the count against the pre-commit
// sha is >= 1.
func TestUnpushedCount(t *testing.T) {
	ctx := context.Background()
	repo := makeRepo(t)
	svc := NewService(t.TempDir())
	path, _ := makeWorktree(t, svc, repo, "unpushed", 1)

	// Clean worktree: base==HEAD -> 0 commits ahead.
	n, err := svc.UnpushedCount(ctx, path, "HEAD")
	if err != nil {
		t.Fatalf("UnpushedCount clean: %v", err)
	}
	if n != 0 {
		t.Errorf("UnpushedCount(HEAD) on a clean worktree = %d, want 0", n)
	}

	// Capture the pre-commit sha, then make a LOCAL commit in the worktree.
	preSha := gitCmd(t, path, "rev-parse", "HEAD")
	preSha = preSha[:len(preSha)-1] // strip the trailing newline gitCmd returns
	if err := os.WriteFile(filepath.Join(path, "fixup.txt"), []byte("local-only\n"), 0o644); err != nil {
		t.Fatalf("write fixup.txt: %v", err)
	}
	gitCmd(t, path, "add", "fixup.txt")
	gitCmd(t, path, "commit", "-m", "local fixup")

	// status --porcelain is CLEAN here (the committed fixup is invisible) — the
	// rev-list gate is the only thing that catches it.
	if dirty, err := svc.DirtyCount(ctx, path); err != nil || dirty != 0 {
		t.Fatalf("DirtyCount after local commit = %d (err=%v), want 0 (Pitfall 1 premise)", dirty, err)
	}
	n, err = svc.UnpushedCount(ctx, path, preSha)
	if err != nil {
		t.Fatalf("UnpushedCount after local commit: %v", err)
	}
	if n < 1 {
		t.Errorf("UnpushedCount(preSha) after a local commit = %d, want >= 1 (gate b)", n)
	}
}

func TestLocalCommitCount(t *testing.T) {
	repo := makeRepo(t)
	svc := NewService(t.TempDir())
	path, _ := makeWorktree(t, svc, repo, "topic", 1)
	check := func(want int) {
		t.Helper()
		if got, err := svc.LocalCommitCount(t.Context(), path, "main"); err != nil || got != want {
			t.Fatalf("local commits = %d, want %d, error %v", got, want, err)
		}
	}
	check(0) // Local repository, no tracking refs.
	gitCmd(t, path, "commit", "--allow-empty", "-m", "topic")
	check(1)
	// A second local branch and tag are not evidence of publication.
	gitCmd(t, path, "branch", "backup")
	gitCmd(t, path, "tag", "checkpoint")
	check(1)
	gitCmd(t, path, "update-ref", "refs/remotes/fork/published", "HEAD")
	check(0) // Pushed under a different name, with no configured upstream.
	gitCmd(t, path, "commit", "--allow-empty", "-m", "local fixup")
	check(1)
	if _, err := svc.LocalCommitCount(t.Context(), path, "file.txt"); err == nil {
		t.Fatal("a missing base was treated as a path filter")
	}
}

func TestCleanupProtectsIgnoredSubmoduleChanges(t *testing.T) {
	repo, sub := makeRepo(t), makeRepo(t)
	addSubmodule(t, repo, sub)
	svc := NewService(t.TempDir())
	path, _ := makeWorktree(t, svc, repo, "submodule", 1)
	if err := svc.EnsureSubmodules(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, path, "config", "submodule.sub.ignore", "all")
	file := filepath.Join(path, "sub", "unsaved.txt")
	if err := os.WriteFile(file, []byte("work in progress"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.DirtyCount(t.Context(), path); err != nil || n == 0 {
		t.Fatalf("dirty submodule count = %d, error %v", n, err)
	}
	if err := svc.Remove(t.Context(), repo, path, false); err == nil {
		t.Fatal("retried with --force despite a dirty submodule")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}

// TestStashCount: 0 with no stash, >= 1 after a tracked-file change is stashed.
func TestStashCount(t *testing.T) {
	ctx := context.Background()
	repo := makeRepo(t)
	svc := NewService(t.TempDir())
	path, _ := makeWorktree(t, svc, repo, "stash", 1)

	n, err := svc.StashCount(ctx, path)
	if err != nil {
		t.Fatalf("StashCount no stash: %v", err)
	}
	if n != 0 {
		t.Errorf("StashCount with no stash = %d, want 0", n)
	}

	// Modify a tracked file (file.txt exists from makeRepo) and stash it.
	if err := os.WriteFile(filepath.Join(path, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write file.txt: %v", err)
	}
	gitCmd(t, path, "stash", "push", "-m", "wip")

	n, err = svc.StashCount(ctx, path)
	if err != nil {
		t.Fatalf("StashCount after stash: %v", err)
	}
	if n < 1 {
		t.Errorf("StashCount after stashing a change = %d, want >= 1 (gate c)", n)
	}
}

func TestRemoveLockedWorktreeRequiresExplicitForce(t *testing.T) {
	ctx := context.Background()
	repo := makeRepo(t)
	svc := NewService(t.TempDir())
	path, branch := makeWorktree(t, svc, repo, "locked", 16)
	gitCmd(t, repo, "worktree", "lock", "--reason", "initializing", path)
	err := svc.Remove(ctx, repo, path, false)
	if err == nil || !strings.Contains(err.Error(), "git worktree unlock") || !strings.Contains(err.Error(), "initializing") {
		t.Fatalf("expected actionable lock error, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("non-force removal changed worktree: %v", err)
	}
	if err := svc.Remove(ctx, repo, path, true); err != nil {
		t.Fatalf("force remove locked tree: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
	gitCmd(t, repo, "rev-parse", "--verify", "refs/heads/"+branch)
}
