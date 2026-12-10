package projectcontext

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// A temporary hard link identifies migrations that actually started here. If
// both names predate migration, even hard-linked files belong to the author.
func migrateMemory(root string) error {
	old, next := filepath.Join(root, "instructions.md"), filepath.Join(root, "memory.md")
	journal := filepath.Join(root, ".kamacu-migrating-instructions")
	info, err := os.Lstat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	staged, stageErr := os.Lstat(journal)
	if stageErr != nil && !errors.Is(stageErr, os.ErrNotExist) {
		return stageErr
	}
	if target, _ := os.Readlink(old); target == "memory.md" {
		if staged != nil {
			if current, err := os.Lstat(next); err == nil && os.SameFile(staged, current) {
				return os.Remove(journal)
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if staged != nil && !os.SameFile(info, staged) {
		return fmt.Errorf("conflicting memory migration journal at %s", journal)
	}
	other, err := os.Lstat(next)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if other != nil && (staged == nil || !os.SameFile(staged, other)) {
		slog.Warn("project has both instructions.md and memory.md; preserving both", "directory", root)
		return nil
	}
	if staged == nil {
		if err := os.Link(old, journal); err != nil {
			return err
		}
	}
	if other == nil {
		if err := os.Link(journal, next); err != nil {
			return err
		}
	}
	if err := replaceLink("memory.md", old); err != nil {
		return err
	}
	return os.Remove(journal)
}

func replaceLink(target, path string) error {
	temp := path + "." + uuid.NewString()
	if err := os.Symlink(target, temp); err != nil {
		return err
	}
	defer os.Remove(temp)
	return os.Rename(temp, path)
}

// Keep links usable on both sides of the rename. Internal absolute targets
// must move with the owner, while relative targets outside the context must
// continue to point to their original location. WalkDir leaves linked trees alone.
func prepareArchiveLinks(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		absolute := target
		if !filepath.IsAbs(target) {
			absolute = filepath.Join(filepath.Dir(path), target)
		}
		within, err := filepath.Rel(root, absolute)
		if err != nil {
			return err
		}
		if within == "." || filepath.IsLocal(within) {
			if !filepath.IsAbs(target) {
				return nil
			}
			target, err = filepath.Rel(filepath.Dir(path), absolute)
			if err != nil {
				return err
			}
		} else {
			if filepath.IsAbs(target) {
				return nil
			}
			target = absolute
		}
		return replaceLink(target, path)
	})
}

func (f *Folders) workspaceArchive(s Source) string {
	return filepath.Join(f.root, "archive", "workspaces", fmt.Sprint(s.Owner), s.Generation, "context")
}

// DeleteWorkspace stages authored files under their permanent archive path.
// The generation marker prevents stale links from crossing owners even during
// a crash. A surviving database owner restores its staged folder on recovery.
func (f *Folders) DeleteWorkspace(ctx context.Context, db *sql.DB, id int64) (sql.Result, error) {
	unlock, err := f.LockArchive()
	if err != nil {
		return nil, err
	}
	defer unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s := Source{Scope: "workspace", Owner: id}
	if err := tx.QueryRowContext(ctx, "SELECT generation FROM workspace_context_owners WHERE owner_id=?", id).Scan(&s.Generation); err != nil {
		return nil, err
	}
	root := f.scopeDir(s.Scope, id)
	archive := f.workspaceArchive(s)
	res, err := tx.ExecContext(ctx, "DELETE FROM workspaces WHERE id=? AND is_default=0", id)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return res, err
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return res, tx.Commit()
	} else if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(archive), 0700); err != nil {
		return nil, err
	}
	if err := prepareArchiveLinks(root); err != nil {
		return nil, err
	}
	if err := os.Rename(root, archive); err != nil {
		return nil, err
	}
	if err := repairManagedLink(archive, f.ownerLink(s)); err != nil {
		return nil, errors.Join(err, os.Rename(archive, root))
	}
	if err := tx.Commit(); err != nil {
		return nil, errors.Join(err, f.recoverWorkspaces(context.WithoutCancel(ctx), db))
	}
	return res, nil
}

func (f *Folders) recoverWorkspaces(ctx context.Context, db projectReader) error {
	paths, err := fs.Glob(os.DirFS(f.root), "archive/workspaces/*/*/context")
	if err != nil {
		return err
	}
	for _, path := range paths {
		archive := filepath.Join(f.root, path)
		genDir := filepath.Dir(archive)
		gen := filepath.Base(genDir)
		if _, err := uuid.Parse(gen); err != nil {
			continue
		} // Only generation directories are deletion journals.
		id := filepath.Base(filepath.Dir(genDir))
		var current string
		err := db.QueryRowContext(ctx, "SELECT generation FROM workspace_context_owners WHERE owner_id=?", id).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		parent := filepath.Join(f.root, "workspaces", id)
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
		target := archive
		if current == gen {
			target = filepath.Join("context", ".kamacu-"+gen)
		}
		link := filepath.Join(parent, gen)
		if err := repairManagedLink(target, link); err != nil {
			return err
		}
		// Keep the journal until its live alias has been restored.
		if current == gen {
			live := filepath.Join(parent, "context")
			if _, err := os.Lstat(live); err == nil {
				// The author recreated the live folder before restart. Keep both
				// copies and retire this journal so future deletes can use the key.
				saved := genDir + ".recovered-" + uuid.NewString()
				if err := os.Rename(genDir, saved); err != nil {
					return err
				}
				slog.Warn("workspace context recreated during deletion; previous files archived", "active", live, "archive", saved)
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Rename(archive, live); err != nil {
				return err
			}
		}
	}
	return nil
}
