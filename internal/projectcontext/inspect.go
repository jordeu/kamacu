package projectcontext

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

type TaskEntry struct {
	SourceID       string `json:"source_id"`
	Inclusion      string `json:"inclusion"`
	ID             string `json:"id"`
	Scope          string `json:"scope"`
	Kind           string `json:"kind"`
	Path           string `json:"path"`
	DisplayName    string `json:"display_name"`
	Description    string `json:"description"`
	Available      bool   `json:"available"`
	PreviewBlocked bool   `json:"preview_blocked,omitempty"`
}

type TaskView struct {
	Decision           *Decision   `json:"decision,omitempty"`
	TemplateRevision   string      `json:"template_revision,omitempty"`
	NextDynamicContext *[]string   `json:"next_dynamic_context,omitempty"`
	UsesDefaults       bool        `json:"uses_defaults"`
	Entries            []TaskEntry `json:"entries"`
	Warning            *string     `json:"warning,omitempty"`
}

type Preview struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type selection struct {
	dir        string
	generation string
	sources    []Source
	warning    *string
	decision   *Decision
	template   sql.NullString
	editable   bool
	defaults   bool
}

func (f *Folders) savedSelection(ctx context.Context, db *sql.DB, id int64) (selection, error) {
	var saved selection
	var key, data, decision sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT context_key,context_selection,context_error,context_decision,context_template,recurrent AND NOT recurrence_spawned,context_uses_defaults FROM tasks WHERE id=?", id).Scan(&key, &data, &saved.warning, &decision, &saved.template, &saved.editable, &saved.defaults); err != nil {
		return saved, err
	}
	if uuid.Validate(key.String) != nil || json.Unmarshal([]byte(data.String), &saved.sources) != nil || saved.sources == nil {
		return saved, ErrSelection
	}
	if decision.Valid {
		if err := json.Unmarshal([]byte(decision.String), &saved.decision); err != nil {
			return saved, err
		}
	}
	saved.generation = key.String
	saved.dir = f.taskDir(id, key.String)
	return saved, nil
}

// Inspect the provisioned link without repairing it. A missing link stays
// unavailable until Start or Resume, even if its source has been restored.
func (f *Folders) linkedFile(dir string, s Source) (string, string) {
	part, name := "memory", s.Scope+".md"
	if s.Kind == "skill" {
		part, name = "skills", s.Name
	}
	rel := filepath.Join(part, name)
	if s.Kind == "skill" {
		rel = filepath.Join(rel, "SKILL.md")
	}
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || f.generatedDirectory(filepath.Join(dir, part), false) != nil {
		return rel, ""
	}
	// Owner IDs can be reused after a workspace is archived. Reject a
	// redirected owner link rather than previewing the replacement's files.
	if s.Scope != "global" {
		owner, err := os.Readlink(f.ownerLink(s))
		live := filepath.Join("context", ".kamacu-"+s.Generation)
		if err != nil {
			return rel, ""
		}
		if owner == live {
			marker := filepath.Join(f.scopeDir(s.Scope, s.Owner), ".kamacu-"+s.Generation)
			if dest, err := os.Readlink(marker); err != nil || dest != "." {
				return rel, ""
			}
		} else if s.Scope != "workspace" || owner != f.workspaceArchive(s) {
			return rel, ""
		}
	}
	target := f.target(s)
	if link, err := os.Readlink(filepath.Join(dir, part, name)); err != nil || link != target {
		return rel, ""
	}
	if s.Kind == "skill" {
		target = filepath.Join(target, "SKILL.md")
	}
	return rel, target
}

func (f *Folders) InspectTask(ctx context.Context, db *sql.DB, id int64) (TaskView, error) {
	saved, err := f.savedSelection(ctx, db, id)
	if err != nil {
		return TaskView{}, err
	}
	view := TaskView{Entries: make([]TaskEntry, 0, len(saved.sources)), Warning: saved.warning, Decision: saved.decision, UsesDefaults: saved.defaults}
	if saved.editable {
		view.TemplateRevision = templateRevision(saved.generation, saved.template)
		if saved.template.Valid {
			if err := json.Unmarshal([]byte(saved.template.String), &view.NextDynamicContext); err != nil {
				return TaskView{}, err
			}
		}
	}
	for i, s := range saved.sources {
		rel, path := f.linkedFile(saved.dir, s)
		entry := TaskEntry{ID: fmt.Sprintf("%s/%d", saved.generation, i), Scope: s.Scope, Kind: s.Kind, Path: rel, DisplayName: s.Name}
		entry.SourceID = s.ID()
		entry.Inclusion = Legacy
		if saved.decision != nil && saved.decision.Mode == Dynamic {
			entry.Inclusion = Always
			if slices.Contains(saved.decision.SelectedIDs, entry.SourceID) {
				entry.Inclusion = Dynamic
			}
		}
		if file, err := openPreview(path); err == nil {
			meta, ok, err := readMetadata(file, s.Kind == "skill")
			file.Close()
			entry.Available = ok && err == nil
			entry.Description = meta.Description
			if meta.Name != "" {
				entry.DisplayName = meta.Name
			}
		} else if path != "" {
			// Authored file links may be readable by the agent even when
			// the browser cannot preview them.
			entry.Available, _ = regularSourceFile(path)
			entry.PreviewBlocked = entry.Available
		}
		view.Entries = append(view.Entries, entry)
	}
	return view, nil
}

// A task ID can be reused. Bind the index to the selection that the user
// opened, and derive the file path entirely from the saved source.
func (f *Folders) PreviewTaskEntry(ctx context.Context, db *sql.DB, id int64, generation string, index int) (Preview, error) {
	saved, err := f.savedSelection(ctx, db, id)
	if err != nil {
		return Preview{}, err
	}
	if saved.generation != generation || index < 0 || index >= len(saved.sources) {
		return Preview{}, os.ErrNotExist
	}
	_, path := f.linkedFile(saved.dir, saved.sources[index])
	file, err := openPreview(path)
	if err != nil {
		return Preview{}, err
	}
	defer file.Close()
	const limit = 256 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	return Preview{Text: string(data[:min(len(data), limit)]), Truncated: len(data) > limit}, err
}

func openPreview(path string) (*os.File, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	// Linked skill directories are supported. A file inside one must not
	// redirect the browser preview to an unrelated file on the server.
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, os.ErrNotExist
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(path), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, os.ErrNotExist
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, os.ErrNotExist
	}
	return file, nil
}
