package projectcontext

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
)

// Ensure leaves authored skills and legacy links in place for running agents.
// New tasks link directly to the selected source.
func (f *Folders) Ensure(id int64) error {
	if err := os.MkdirAll(f.sharedSkills, 0700); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(f.Directory(id), "skills"), 0700)
}

func (f *Folders) EnsureWorkspace(id int64) error {
	return os.MkdirAll(filepath.Join(f.scopeDir("workspace", id), "skills"), 0700)
}

// PrepareExisting backfills projects created before context provisioning existed.
func (f *Folders) PrepareExisting(ctx context.Context, db *sql.DB) error {
	if err := f.seedDefaultSkills(); err != nil {
		return err
	}
	unlock, err := f.LockArchive()
	if err != nil {
		return err
	}
	defer unlock()
	rows, err := db.QueryContext(ctx, "SELECT id, 'project' FROM projects UNION ALL SELECT id, 'workspace' FROM workspaces")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var scope string
		if err := rows.Scan(&id, &scope); err != nil {
			return err
		}
		if scope == "workspace" {
			if err := f.EnsureWorkspace(id); err != nil {
				return err
			}
			continue
		}
		if err := migrateMemory(f.Directory(id)); err != nil {
			return err
		}
		if err := f.Ensure(id); err != nil {
			// Keep other projects usable. Launch retries and reports the specific error.
			slog.Warn("prepare project context", "project", id, "error", err)
		}
	}
	return rows.Err()
}
