package diff

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Bound each side independently. Extra context, full file and Markdown
// views all share this limit, and the original patch remains accessible.
const maxContentBytes = 2 << 20

// ErrNotInDiff reports that the requested path is not part of the task's diff
// (unchanged, binary, or never tracked). The API layer maps it to a 404 — the
// viewer affordance only exists for files the diff GET listed, so reaching it
// means the diff changed between the two calls (or a hand-crafted request).
var ErrNotInDiff = errors.New("path not in diff")

// ErrTooLarge reports one of the texts exceeded maxContentBytes.
var ErrTooLarge = errors.New("file is too large to render")

// ErrContentChanged covers both stale requests and writes during the read.
var ErrContentChanged = errors.New("file changed since this diff was loaded, refresh the diff to read its context")

// FileContent is the full two-sided text of ONE file's diff — the payload of
// GET /api/tasks/{id}/diff/content (extra context and full-file views). The
// hunks in the main diff response carry only ±3 context lines, so the NEW
// document (and the OLD text of a between-hunks deletion) cannot be
// reconstructed client-side; this supplies both sides whole and lets the
// client map the hunks it already has onto them.
//
//	OldText = `git show <mb>:<oldPath ?? path>` — the diff's OLD side is the
//	          merge-base version by construction; nil for added files.
//	NewText = the worktree file on disk — the diff's NEW side (commits +
//	          staged + unstaged + untracked vs the merge-base is exactly the
//	          working tree); nil for deleted files.
type FileContent struct {
	Status     string  `json:"status"` // modified | new | deleted | renamed
	ReviewHash string  `json:"reviewHash"`
	MergeBase  string  `json:"mergeBase"`
	OldText    *string `json:"oldText"`
	NewText    *string `json:"newText"`
}

// Content returns the two full texts for one file in the worktree wt vs base
// (same base the diff GET resolves — callers share the resolution chain).
// The file's status/oldPath come from Compute itself — NOT a pathspec-limited
// single-file diff — because rename detection needs both sides of the tree:
// `git diff mb -- newpath` hides the old side and misreads a pure rename as a
// plain add, disagreeing with the diff the client is rendering. Running the
// same pipeline keeps the two endpoints byte-consistent (and is the same
// on-demand cost the diff GET already pays, D-61).
func Content(ctx context.Context, wt, base, path string) (*FileContent, error) {
	d, err := Compute(ctx, wt, base)
	if err != nil {
		return nil, err
	}
	var f *File
	for i := range d.Files {
		if d.Files[i].Path == path {
			f = &d.Files[i]
			break
		}
	}
	if f == nil || f.Binary {
		return nil, ErrNotInDiff
	}

	fc := &FileContent{Status: f.Status, ReviewHash: f.ReviewHash, MergeBase: d.MergeBase}

	// Old side: the merge-base blob of the old path for renames.
	if f.Status != "new" {
		oldPath := path
		if f.OldPath != nil {
			oldPath = *f.OldPath
		}
		rev := d.MergeBase + ":" + oldPath
		if objectExists(ctx, wt, rev) {
			size, err := run(ctx, wt, "cat-file", "-s", rev)
			if err != nil {
				return nil, err
			}
			if n, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || n > maxContentBytes {
				return nil, ErrTooLarge
			}
			s, err := run(ctx, wt, "cat-file", "blob", rev)
			if err != nil {
				return nil, err
			}
			if len(s) > maxContentBytes {
				return nil, ErrTooLarge
			}
			fc.OldText = &s
		}
	}

	if f.Status != "deleted" {
		s, err := worktreeText(wt, path)
		if err != nil {
			return nil, err
		}
		// The agent may write between git diff and our read. Only show lines
		// from the exact new blob that produced this patch.
		if !matchesBlob(f.metadata, s, fc.OldText) {
			return nil, ErrContentChanged
		}
		fc.NewText = &s
	}

	// Defensive: a diff file always has at least one side; neither means the
	// diff changed between the Compute above and the reads (or a hand-crafted
	// request that dodged the earlier checks).
	if fc.OldText == nil && fc.NewText == nil {
		return nil, ErrNotInDiff
	}

	return fc, nil
}

// Read the link text that Git diffs, never the target of a symlink.
func worktreeText(wt, path string) (string, error) {
	root, err := os.OpenRoot(wt)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if err != nil {
		return "", ErrContentChanged
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return root.Readlink(path)
	}
	if !info.Mode().IsRegular() {
		return "", ErrNotInDiff
	}
	if info.Size() > maxContentBytes {
		return "", ErrTooLarge
	}
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxContentBytes+1))
	if len(b) > maxContentBytes {
		return "", ErrTooLarge
	}
	return string(b), err
}

func matchesBlob(metadata, text string, old *string) bool {
	// Pure renames and mode-only changes have no index line.
	for line := range strings.SplitSeq(metadata, "\n") {
		if !strings.HasPrefix(line, "index ") {
			continue
		}
		_, next, _ := strings.Cut(line, "..")
		oid, _, _ := strings.Cut(next, " ")
		matches := func(s string) bool {
			h := sha1.New() // Git's default object format
			if len(oid) == sha256.Size*2 {
				h = sha256.New()
			}
			fmt.Fprintf(h, "blob %d\x00", len(s))
			io.WriteString(h, s)
			return fmt.Sprintf("%x", h.Sum(nil)) == oid
		}
		return matches(text) || strings.Contains(text, "\r\n") && matches(strings.ReplaceAll(text, "\r\n", "\n"))
	}
	return old != nil && (*old == text || *old == strings.ReplaceAll(text, "\r\n", "\n")) || old == nil && text == ""
}

// objectExists is a quiet, network-free check that rev (e.g. "<ref>:<path>")
// resolves to an object (cat-file -e exit 0). Non-zero exit means "absent",
// not an error — callers treat it as false. Same posture as refExists.
func objectExists(ctx context.Context, wt, rev string) bool {
	return exec.CommandContext(ctx, "git", "-C", wt, "cat-file", "-e", rev).Run() == nil
}
