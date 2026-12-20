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
	"unicode/utf8"
)

// Unlike a task the assistant has no parent project. Global Always sources
// supply the initial defaults. Other owners are only ever included by ID.
type AssistantEntry struct {
	Entry
	OwnerName string `json:"owner_name"`
}

type AssistantContext struct {
	Items        []AssistantEntry `json:"items"`
	UseDefaults  bool             `json:"use_defaults"`
	Selected     []string         `json:"selected"`
	Unavailable  []string         `json:"unavailable,omitempty"`
	Instructions string           `json:"instructions"`
	Revision     string           `json:"revision"`
}

type AssistantEdit struct {
	ExpectedRevision string   `json:"expected_revision"`
	UseDefaults      bool     `json:"use_defaults"`
	Selected         []string `json:"selected"`
	Instructions     *string  `json:"instructions"`
}

func readAssistant(ctx context.Context, tx *sql.Tx) (AssistantContext, error) {
	var out AssistantContext
	var raw sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT selection, instructions FROM assistant_context WHERE id=1").Scan(&raw, &out.Instructions); err != nil {
		return out, err
	}
	out.UseDefaults = !raw.Valid
	out.Selected = []string{}
	if raw.Valid && (json.Unmarshal([]byte(raw.String), &out.Selected) != nil || out.Selected == nil) {
		return out, ErrSelection
	}
	return out, nil
}

// The settings editor sees the whole library. Launch only reads the global
// defaults or the specific sources the user chose, never unrelated projects.
func (l *library) assistantItems(settings *AssistantContext, keys []Scope) error {
	settings.Items = []AssistantEntry{}
	available := map[string]bool{}
	l.inventory = true
	for _, k := range keys {
		n, err := l.node(k)
		if err != nil {
			return err
		}
		if k.Scope == "global" && n.Problem != "" && settings.UseDefaults {
			return fmt.Errorf("%w: %s", ErrPolicy, n.Problem)
		}
		for _, v := range n.Items {
			if !v.Available {
				continue
			}
			e := v.Entry
			e.Default = k.Scope == "global" && n.Problem == "" && n.always(e.Source)
			if settings.UseDefaults && e.Default {
				settings.Selected = append(settings.Selected, e.ID)
			}
			available[e.ID] = true
			settings.Items = append(settings.Items, AssistantEntry{Entry: e, OwnerName: n.Name})
		}
	}
	for _, id := range settings.Selected {
		if !available[id] {
			settings.Unavailable = append(settings.Unavailable, id)
		}
	}
	settings.Revision = fingerprint(settings)
	return nil
}

// The task folder format has one skill per directory name and one memory
// per scope. Do not silently overwrite another selected version.
func assistantSources(ids []string) ([]Source, error) {
	out := make([]Source, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		s, err := parseSource(id)
		if err != nil {
			return nil, err
		}
		key := "skill/" + s.Name
		if s.Kind == "memory" {
			key = "memory/" + s.Scope
		}
		if seen[key] {
			return nil, fmt.Errorf("%w: select only one version of %s", ErrSelection, key)
		}
		seen[key] = true
		out = append(out, s)
	}
	return out, nil
}

// ConfigureAssistant runs under the same archive lock and transaction as
// catalog reads. A save changes future starts, never a live worker's links.
func (f *Folders) ConfigureAssistant(ctx context.Context, tx *sql.Tx, edit *AssistantEdit) (AssistantContext, error) {
	settings, err := readAssistant(ctx, tx)
	if err != nil {
		return settings, err
	}
	l := f.library(ctx, tx)
	keys, err := l.keys()
	if err != nil {
		return settings, err
	}
	if err := l.assistantItems(&settings, keys); err != nil || edit == nil {
		return settings, err
	}
	if edit.ExpectedRevision != settings.Revision {
		return settings, ErrStale
	}
	if edit.Selected == nil || edit.UseDefaults && len(edit.Selected) > 0 || edit.Instructions == nil ||
		utf8.RuneCountInString(*edit.Instructions) > 16384 || strings.ContainsRune(*edit.Instructions, 0) {
		return settings, fmt.Errorf("%w: supply a selection and up to 16384 characters of assistant instructions", ErrSelection)
	}
	var data any
	if !edit.UseDefaults {
		if _, err := assistantSources(edit.Selected); err != nil {
			return settings, err
		}
		b, err := json.Marshal(edit.Selected)
		if err != nil {
			return settings, err
		}
		data = string(b)
	}
	next := AssistantContext{UseDefaults: edit.UseDefaults, Selected: edit.Selected, Instructions: *edit.Instructions}
	if err := l.assistantItems(&next, keys); err != nil {
		return next, err
	}
	if len(next.Unavailable) > 0 {
		return next, fmt.Errorf("%w: unavailable source %q", ErrSelection, next.Unavailable[0])
	}
	_, err = tx.ExecContext(ctx, "UPDATE assistant_context SET selection=?, instructions=? WHERE id=1", data, next.Instructions)
	return next, err
}

func (f *Folders) PrepareAssistant(ctx context.Context, db *sql.DB) (string, error) {
	unlock, err := f.LockArchive()
	if err != nil {
		return "", err
	}
	defer unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	settings, err := readAssistant(ctx, tx)
	if err != nil {
		return "", err
	}
	if settings.UseDefaults {
		if err := f.library(ctx, tx).assistantItems(&settings, []Scope{{Scope: "global"}}); err != nil {
			return "", err
		}
	}
	sources, err := assistantSources(settings.Selected)
	if err != nil {
		return "", err
	}
	// A deleted owner must never turn into a different project or workspace
	// with a reused numeric ID, or grant access to an archive on a new start.
	live := sources[:0]
	for _, s := range sources {
		if s.Scope != "global" {
			generation, err := sourceGeneration(ctx, tx, s)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			if s.Generation != generation {
				slog.Warn("assistant context owner unavailable", "source", s.ID())
				continue
			}
		}
		live = append(live, s)
	}
	dir := filepath.Join(f.root, "assistant", "context")
	missing, err := f.repair(ctx, tx, dir, live)
	if err != nil {
		return "", err
	}
	if len(missing) > 0 {
		slog.Warn("assistant context sources unavailable", "missing", missing)
	}
	// repair has removed the previous generated notes. Never write through
	// a pre-existing link to an authored memory file.
	if settings.Instructions != "" {
		file, err := os.OpenFile(filepath.Join(dir, "memory", "assistant.md"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = file.WriteString(settings.Instructions)
		if err := errors.Join(err, file.Close()); err != nil {
			return "", err
		}
	}
	return dir, tx.Commit()
}
