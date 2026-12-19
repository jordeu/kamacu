package projectcontext

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
)

type Discovery struct {
	Mode           string   `json:"mode"`
	Revision       string   `json:"revision,omitempty"`
	AlwaysSkills   int      `json:"always_skills"`
	AlwaysMemories int      `json:"always_memories"`
	Items          []Entry  `json:"items"`
	Unavailable    []string `json:"unavailable,omitempty"`
}

type Choice struct {
	Legacy    []string
	Dynamic   []string
	Revision  string
	Route     string
	Automatic bool
	Recurring bool
}

// Decision is a snapshot. Inspection must not reclassify past selections when
// the policy, a project's parent or the set of available sources changes.
type Decision struct {
	Mode                string   `json:"mode"`
	Route               string   `json:"route"`
	Revision            string   `json:"revision,omitempty"`
	Reason              string   `json:"reason"`
	SelectionSupplied   bool     `json:"selection_supplied"`
	InitialProvisioning string   `json:"initial_provisioning,omitempty"`
	OptionCount         int      `json:"option_count"`
	AlwaysCount         int      `json:"always_count"`
	SelectedCount       int      `json:"selected_count"`
	SelectedIDs         []string `json:"selected_ids,omitempty"`
}

type SelectionRequired struct{ Discovery }

func (*SelectionRequired) Error() string {
	return "selection_required: choose dynamic_context IDs or [] and send context_revision"
}

func discovery(p Policy) (Discovery, error) {
	d := Discovery{Mode: Dynamic, Revision: p.Revision, Items: []Entry{}}
	if len(p.Missing) > 0 {
		return d, fmt.Errorf("%w: required source %q is unavailable, check Task context settings", ErrPolicy, p.Missing[0].SourceID)
	}
	for _, v := range p.Entries {
		switch {
		case !v.Available:
			d.Unavailable = append(d.Unavailable, v.ID)
		case !v.Default:
			continue
		case v.Inclusion == Dynamic:
			e := v.Entry
			e.Default = false
			d.Items = append(d.Items, e)
		case v.Kind == "memory":
			d.AlwaysMemories++
		default:
			d.AlwaysSkills++
		}
	}
	return d, nil
}

func (f *Folders) Discover(ctx context.Context, tx *sql.Tx, project int64) (Discovery, error) {
	key := Scope{"project", project}
	rules, _, err := f.readRules(key)
	if err != nil {
		return Discovery{}, err
	}
	if !rules.Enabled {
		if _, err := lookupOwner(ctx, tx, key); err != nil {
			return Discovery{}, err
		}
		return Discovery{Mode: Legacy, Items: []Entry{}}, nil
	}
	p, err := f.Policy(ctx, tx, key)
	if err != nil {
		return Discovery{}, err
	}
	return discovery(p)
}

// SaveNew is the creation boundary. Both accepted input and the resulting
// membership are determined in the same transaction as the new row.
func (f *Folders) SaveNew(ctx context.Context, tx *sql.Tx, task, project int64, c Choice) (Decision, error) {
	key := Scope{"project", project}
	rules, _, err := f.readRules(key)
	if err != nil {
		return Decision{}, err
	}
	if !rules.Enabled && !c.Recurring {
		if c.Dynamic != nil || c.Revision != "" {
			return Decision{}, fmt.Errorf("%w: project uses legacy context, refresh discovery", ErrSelection)
		}
		d := Decision{Mode: Legacy, Route: c.Route, Reason: "defaults", SelectionSupplied: c.Legacy != nil}
		if c.Legacy != nil {
			d.Reason = "exact"
		}
		selection, err := f.legacySelection(ctx, tx, project, c.Legacy)
		if err != nil {
			return Decision{}, err
		}
		d.SelectedCount = len(selection)
		return d, saveSelection(ctx, tx, task, selection, c.Legacy == nil, &d, nil)
	}
	if c.Legacy != nil {
		return Decision{}, fmt.Errorf("%w: this project uses dynamic_context, refresh discovery and omit context", ErrSelection)
	}
	p, err := f.Policy(ctx, tx, key)
	if err != nil {
		return Decision{}, err
	}
	d, err := discovery(p)
	if err != nil {
		return Decision{}, err
	}
	supplied := c.Dynamic != nil
	if c.Automatic && c.Dynamic == nil {
		c.Dynamic = []string{}
		c.Revision = d.Revision
	}
	if !c.Recurring {
		if c.Dynamic == nil {
			if c.Revision != "" {
				return Decision{}, fmt.Errorf("%w: context_revision requires dynamic_context", ErrSelection)
			}
			if len(d.Items) > 0 {
				slog.Info("task context selection omitted", "route", c.Route, "project_id", project, "revision", d.Revision, "option_count", len(d.Items))
				return Decision{}, &SelectionRequired{d}
			}
			c.Dynamic = []string{}
		} else if c.Revision == "" {
			return Decision{}, fmt.Errorf("%w: context_revision is required with dynamic_context", ErrSelection)
		} else if c.Revision != d.Revision {
			return Decision{}, ErrStale
		}
	}
	selection, selected, err := resolveDynamic(p, c.Dynamic, c.Recurring)
	if err != nil {
		return Decision{}, err
	}
	result := Decision{
		Mode: Dynamic, Route: c.Route, Reason: "selected", Revision: d.Revision,
		OptionCount: len(d.Items), AlwaysCount: d.AlwaysSkills + d.AlwaysMemories,
		SelectedCount: len(selected), SelectedIDs: selected, SelectionSupplied: supplied,
	}
	switch {
	case c.Recurring:
		result.Reason = "template"
	case c.Automatic:
		result.Reason = "automatic"
	case len(d.Items) == 0:
		result.Reason = "no_candidates"
	case len(selected) == 0:
		result.Reason = "none_selected"
	}
	return result, saveSelection(ctx, tx, task, selection, false, &result, c.Dynamic)
}

// Templates may contain a formerly optional source now supplied by policy.
// Its exact identity stays in the template in case it becomes optional again.
func resolveDynamic(p Policy, ids []string, template bool) ([]Source, []string, error) {
	wanted := map[string]bool{}
	for _, id := range ids {
		if wanted[id] {
			return nil, nil, fmt.Errorf("%w: duplicate ID %q", ErrSelection, id)
		}
		wanted[id] = true
	}
	selection := []Source{}
	var selected []string
	for _, e := range p.Entries {
		if !e.Default {
			continue
		}
		if e.Inclusion == Always {
			if wanted[e.ID] && !template {
				return nil, nil, fmt.Errorf("%w: %q is already included", ErrSelection, e.ID)
			}
		} else if wanted[e.ID] {
			selected = append(selected, e.ID)
		} else {
			continue
		}
		delete(wanted, e.ID)
		selection = append(selection, e.Source)
	}
	for id := range wanted {
		if template {
			return nil, nil, fmt.Errorf("%w: recurring source %q is unavailable, update future runs in the task Context tab", ErrStale, id)
		}
		return nil, nil, fmt.Errorf("%w: unknown or overridden dynamic source %q", ErrSelection, id)
	}
	return selection, selected, nil
}

func (f *Folders) SaveSuccessor(ctx context.Context, tx *sql.Tx, task, project int64, raw string) error {
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil || ids == nil {
		return fmt.Errorf("%w: invalid recurring context template", ErrPolicy)
	}
	_, err := f.SaveNew(ctx, tx, task, project, Choice{Dynamic: ids, Recurring: true, Route: "recurrence"})
	return err
}

type RecurrenceEdit struct {
	ExpectedRevision string   `json:"expected_template_revision"`
	Revision         string   `json:"context_revision"`
	Dynamic          []string `json:"dynamic_context"`
}

func templateRevision(key string, template sql.NullString) string {
	return fingerprint([]any{key, template})
}

// SetRecurrence changes only future runs, including an explicit opt-in for
// legacy pinned or follow-defaults series. Never rewrite the current snapshot.
func (f *Folders) SetRecurrence(ctx context.Context, tx *sql.Tx, task int64, edit RecurrenceEdit) error {
	var project int64
	var key, old sql.NullString
	var recurrent, spawned bool
	err := tx.QueryRowContext(ctx, "SELECT project_id,context_key,context_template,recurrent,recurrence_spawned FROM tasks WHERE id=?", task).Scan(&project, &key, &old, &recurrent, &spawned)
	if err != nil {
		return err
	}
	if !recurrent || spawned || !key.Valid {
		return fmt.Errorf("%w: this task has no editable future run", ErrStale)
	}
	if edit.Dynamic == nil || edit.Revision == "" || edit.ExpectedRevision == "" {
		return fmt.Errorf("%w: supply dynamic_context, context_revision and expected_template_revision", ErrSelection)
	}
	if templateRevision(key.String, old) != edit.ExpectedRevision {
		return ErrStale
	}
	p, err := f.Policy(ctx, tx, Scope{"project", project})
	if err != nil {
		return err
	}
	if p.Mode != Dynamic && !old.Valid {
		return fmt.Errorf("%w: enable dynamic creation for this project first", ErrSelection)
	}
	if p.Revision != edit.Revision {
		return ErrStale
	}
	if _, err := discovery(p); err != nil {
		return err
	}
	// A saved addition may have become Always. Accept that same ID again
	// when editing a template, but never let a caller add a new Always ID.
	var previous []string
	if old.Valid {
		if err := json.Unmarshal([]byte(old.String), &previous); err != nil {
			return err
		}
	}
	for _, e := range p.Entries {
		if e.Default && e.Inclusion == Always && slices.Contains(edit.Dynamic, e.ID) && !slices.Contains(previous, e.ID) {
			return fmt.Errorf("%w: %q is already included", ErrSelection, e.ID)
		}
	}
	if _, _, err := resolveDynamic(p, edit.Dynamic, true); err != nil {
		return err
	}
	b, err := json.Marshal(edit.Dynamic)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE tasks SET context_template=? WHERE id=?", string(b), task)
	return err
}
