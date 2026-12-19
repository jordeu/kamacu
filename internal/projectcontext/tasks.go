package projectcontext

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// Save preserves the legacy contract for historical backfill and old
// recurring series. Every new task must go through SaveNew.
func (f *Folders) Save(ctx context.Context, tx *sql.Tx, task, project int64, ids []string) error {
	selection, err := f.legacySelection(ctx, tx, project, ids)
	if err != nil {
		return err
	}
	return saveSelection(ctx, tx, task, selection, ids == nil, nil, nil)
}

func (f *Folders) legacySelection(ctx context.Context, tx *sql.Tx, project int64, ids []string) ([]Source, error) {
	if ids != nil && len(ids) == 0 {
		return []Source{}, nil
	}
	entries, err := f.Catalog(ctx, tx, project)
	if err != nil {
		return nil, err
	}
	return Resolve(entries, ids)
}

func saveSelection(ctx context.Context, tx *sql.Tx, task int64, selection []Source, defaults bool, decision *Decision, template []string) error {
	var saved, recurrence any
	if decision != nil {
		b, err := json.Marshal(decision)
		if err != nil {
			return err
		}
		saved = string(b)
	}
	if template != nil {
		b, err := json.Marshal(template)
		if err != nil {
			return err
		}
		recurrence = string(b)
	}
	data, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE tasks SET context_selection=?, context_uses_defaults=?,
		context_key=?, context_error='Context provisioning pending', context_decision=?, context_template=? WHERE id=?`, string(data), defaults, uuid.NewString(), saved, recurrence, task)
	return err
}

func (f *Folders) taskDir(id int64, key string) string {
	return filepath.Join(f.root, "tasks", fmt.Sprint(id), key, "context")
}

// ProvisioningState records the first setup outcome independently of the
// current warning. Subsequent repairs can clear the warning.
func ProvisioningState(warning *string, err error) string {
	if err != nil {
		return "failed"
	}
	if warning != nil {
		return "unavailable"
	}
	return "ready"
}

// PrepareTask returns the directory that can be used to launch the agent.
func (f *Folders) PrepareTask(ctx context.Context, db *sql.DB, id int64) (string, error) {
	dir, _, err := f.PrepareTaskWithWarning(ctx, db, id)
	return dir, err
}

// PrepareTaskWithWarning also returns the missing-source warning stored on the task.
// The write transaction serializes repair with deletion and the durable cleanup queue.
func (f *Folders) PrepareTaskWithWarning(ctx context.Context, db *sql.DB, id int64) (string, *string, error) {
	unlock, err := f.LockArchive()
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var project int64
	var key, selection sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT project_id,context_key,context_selection FROM tasks WHERE id=?", id).Scan(&project, &key, &selection); err != nil {
		return "", nil, err
	}
	if !selection.Valid {
		if err := f.Save(ctx, tx, id, project, nil); err != nil {
			return "", nil, err
		}
		if err := tx.QueryRowContext(ctx, "SELECT context_key,context_selection FROM tasks WHERE id=?", id).Scan(&key, &selection); err != nil {
			return "", nil, err
		}
	}
	var sources []Source
	if err := json.Unmarshal([]byte(selection.String), &sources); err != nil {
		return "", nil, err
	}
	if err := uuid.Validate(key.String); err != nil {
		return "", nil, fmt.Errorf("invalid task context generation: %w", err)
	}
	dir := f.taskDir(id, key.String)
	missing, provisionErr := f.repair(ctx, tx, dir, sources)
	var message *string
	if provisionErr != nil {
		detail := provisionErr.Error()
		message = &detail
	} else if len(missing) > 0 {
		detail := strings.Join(missing, "\n")
		message = &detail
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET context_error=?,
		context_decision=CASE WHEN context_decision IS NOT NULL AND context_error='Context provisioning pending'
			THEN json_set(context_decision,'$.initial_provisioning',?) ELSE context_decision END
		WHERE id=?`, message, ProvisioningState(message, provisionErr), id); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	if provisionErr != nil {
		return "", nil, provisionErr
	}
	if message != nil {
		slog.Warn("task context sources unavailable", "task", id, "warning", *message)
	}
	return dir, message, nil
}

func (f *Folders) repair(ctx context.Context, tx *sql.Tx, dir string, sources []Source) ([]string, error) {
	if err := f.generatedDirectory(dir, true); err != nil {
		return nil, err
	}
	desired := map[string]map[string]string{"skills": {}, "memory": {}}
	var missing []string
	checked := map[string]bool{}
	for _, s := range sources {
		if s.Scope != "global" && !checked[s.Generation] {
			checked[s.Generation] = true
			if err := f.repairOwner(ctx, tx, s); err != nil {
				return nil, err
			}
		}
		target := f.target(s)
		path := target
		if s.Kind == "skill" {
			path = filepath.Join(target, "SKILL.md")
		}
		available, err := regularSourceFile(path)
		if err != nil {
			return nil, err
		}
		if !available {
			missing = append(missing, fmt.Sprintf("unavailable %s %d %s %q at %s", s.Scope, s.Owner, s.Kind, s.Name, path))
			continue
		}
		if s.Kind == "skill" {
			desired["skills"][s.Name] = target
		} else {
			desired["memory"][s.Scope+".md"] = target
		}
	}
	for _, part := range []string{"skills", "memory"} {
		sub := filepath.Join(dir, part)
		if err := os.MkdirAll(sub, 0700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(sub)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("expected a directory at %s", sub)
		}
		entries, err := os.ReadDir(sub)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			path := filepath.Join(sub, e.Name())
			want, keep := desired[part][e.Name()]
			if got, err := os.Readlink(path); keep && err == nil && got == want {
				continue
			}
			if err := os.Remove(path); err != nil {
				return nil, err
			}
		}
		for name, target := range desired[part] {
			if err := ensureLink(target, filepath.Join(sub, name)); err != nil {
				return nil, err
			}
		}
	}
	return missing, nil
}

// Backfill requires a snapshot for legacy tasks. A recurring successor with
// a recorded defaults choice can retry catalog discovery on launch.
func (f *Folders) Backfill(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "SELECT id FROM tasks WHERE context_selection IS NULL OR context_error IS NOT NULL")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := f.PrepareTask(ctx, db, id); err != nil {
			var canRetry bool
			check := db.QueryRowContext(ctx, `SELECT context_selection IS NOT NULL OR context_uses_defaults
				FROM tasks WHERE id=?`, id).Scan(&canRetry)
			if errors.Is(check, sql.ErrNoRows) {
				continue
			}
			if check != nil || !canRetry {
				return fmt.Errorf("backfill task %d: %w", id, errors.Join(err, check))
			}
			slog.Warn("backfilling task context", "task", id, "error", err)
		}
	}
	return f.Sweep(ctx, db)
}

func (f *Folders) Sweep(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT task_id,generation FROM discarded_task_contexts")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return err
		}
		if err := uuid.Validate(key); err != nil {
			return fmt.Errorf("invalid discarded task context generation: %w", err)
		}
		generation := filepath.Dir(f.taskDir(id, key))
		if err := f.generatedDirectory(filepath.Dir(generation), false); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := os.RemoveAll(generation); err != nil {
			return err
		}
		// The numeric parent may already hold a newer generation.
		_ = os.Remove(filepath.Dir(generation))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM discarded_task_contexts"); err != nil {
		return err
	}
	return tx.Commit()
}

// Never traverse links in the generated part of the tree, including a replaced
// numeric parent. Authored targets are only followed when checking readability.
func (f *Folders) generatedDirectory(dir string, create bool) error {
	if dir == f.root {
		return nil
	}
	if err := f.generatedDirectory(filepath.Dir(dir), create); err != nil {
		return err
	}
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a directory at %s", dir)
	}
	return nil
}
