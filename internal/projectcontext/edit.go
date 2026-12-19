package projectcontext

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// PolicyActor records the client and any Kamacu launch identity for the
// server audit log. Authentication is handled by the HTTP server.
type PolicyActor struct {
	Client    string `json:"client"`
	TaskID    int64  `json:"task_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type PolicyChange struct {
	SourceID string `json:"source_id"`
	Action   string `json:"action"`
}

type PolicyEdit struct {
	Scope
	ExpectedRevision string         `json:"expected_revision"`
	Enabled          *bool          `json:"enabled,omitempty"`
	Changes          []PolicyChange `json:"changes"`
	PreviewID        string         `json:"preview_id,omitempty"`
}

type Impact struct {
	ProjectID         int64    `json:"project_id"`
	Name              string   `json:"name"`
	BeforeMode        string   `json:"before_mode"`
	AfterMode         string   `json:"after_mode"`
	AddedAlways       []string `json:"added_always"`
	RemovedAlways     []string `json:"removed_always"`
	AddedDynamic      []string `json:"added_dynamic"`
	RemovedDynamic    []string `json:"removed_dynamic"`
	NewlyAutomatic    []string `json:"newly_automatic"`
	NoLongerAutomatic []string `json:"no_longer_automatic"`
	BeforeCount       int      `json:"before_count"`
	AfterCount        int      `json:"after_count"`
}

type UnchangedProject struct {
	ProjectID int64  `json:"project_id"`
	Name      string `json:"name"`
}

type PolicyPreview struct {
	Siblings  []UnchangedProject `json:"unchanged_siblings,omitempty"`
	PreviewID string             `json:"preview_id,omitempty"`
	ExpiresAt int64              `json:"expires_at,omitempty"`
	Policy    Policy             `json:"policy"`
	Affected  []Impact           `json:"affected"`
	Unchanged int                `json:"unchanged"`
}

func (n *policyNode) changed(p Policy, edit PolicyEdit) (*policyNode, error) {
	next := *n
	next.Rules.Skills = maps.Clone(n.Rules.Skills)
	if next.Rules.Skills == nil {
		next.Rules.Skills = map[string]string{}
	}
	next.Rules.Require = slices.Clone(n.Rules.Require)
	if edit.Enabled != nil {
		if n.Scope != "project" {
			return nil, fmt.Errorf("%w: enable dynamic creation on a project only", ErrSelection)
		}
		next.Rules.Enabled = *edit.Enabled
	}
	if len(edit.Changes) == 0 && edit.Enabled == nil {
		return nil, fmt.Errorf("%w: specify a change", ErrSelection)
	}
	seen := map[string]bool{}
	for _, change := range edit.Changes {
		id := change.SourceID
		if seen[id] {
			return nil, fmt.Errorf("%w: repeated source %q", ErrSelection, id)
		}
		seen[id] = true
		s, err := parseSource(id)
		if err != nil {
			return nil, err
		}
		local := s.scope() == p.Scope && s.Generation == n.Generation
		idx := slices.IndexFunc(p.Entries, func(e RuleEntry) bool { return e.ID == id && e.Default })
		missing := slices.Contains(p.Missing, MissingRule{p.Scope, id})
		if idx < 0 && !(change.Action == "clear_requirement" && (missing || slices.Contains(n.Rules.Require, id))) {
			return nil, fmt.Errorf("%w: source %q is unavailable or overridden", ErrSelection, id)
		}
		switch change.Action {
		case "require":
			if local {
				next.set(s, Always)
			} else if !slices.Contains(next.Rules.Require, id) {
				next.Rules.Require = append(next.Rules.Require, id)
			}
		case "dynamic", "clear_requirement":
			classify := change.Action == "dynamic"
			if classify && !local {
				return nil, fmt.Errorf("%w: only the source owner can classify it as dynamic", ErrSelection)
			}
			if classify && p.Entries[idx].Locked {
				return nil, fmt.Errorf("%w: required by %v", ErrSelection, p.Entries[idx].RequiredBy)
			}
			// A later same-name override can become the effective version of
			// an existing reference. Both actions must clear this scope's
			// requirement on the winning skill, without retargeting stale
			// references after a transfer.
			if !classify && idx >= 0 && !p.Entries[idx].LocalRequired {
				return nil, fmt.Errorf("%w: no local requirement for %q, check the owning scope", ErrSelection, id)
			}
			next.Rules.Require = slices.DeleteFunc(next.Rules.Require, func(ref string) bool {
				if ref == id {
					return true
				}
				return idx >= 0 && slices.ContainsFunc(p.Entries, func(e RuleEntry) bool {
					return e.ID == ref && e.Available && e.OverriddenBy == id
				})
			})
			if local && (classify || n.always(s)) {
				if missing {
					if s.Kind == "memory" {
						next.Rules.Memory = ""
					} else {
						delete(next.Rules.Skills, s.Name)
					}
				} else {
					next.set(s, Dynamic)
				}
			}
		default:
			return nil, fmt.Errorf("%w: use require, clear_requirement or dynamic", ErrSelection)
		}
	}
	slices.Sort(next.Rules.Require)
	return &next, nil
}

func (n *policyNode) set(s Source, mode string) {
	if s.Kind == "memory" {
		n.Rules.Memory = mode
	} else {
		n.Rules.Skills[s.Name] = mode
	}
}

func difference(a, b []string) []string {
	out := []string{}
	have := map[string]bool{}
	for _, id := range b {
		have[id] = true
	}
	for _, id := range a {
		if !have[id] {
			out = append(out, id)
		}
	}
	return out
}

func groups(p Policy) (always, dynamic []string) {
	for _, v := range p.Entries {
		if v.Default {
			if v.Inclusion == Always {
				always = append(always, v.ID)
			} else {
				dynamic = append(dynamic, v.ID)
			}
		}
	}
	return
}

func impact(before, after Policy) (Impact, bool) {
	a, b := groups(before)
	c, d := groups(after)
	i := Impact{
		ProjectID: after.OwnerID, Name: after.Name, BeforeMode: before.Mode, AfterMode: after.Mode,
		AddedAlways: difference(c, a), RemovedAlways: difference(a, c), AddedDynamic: difference(d, b), RemovedDynamic: difference(b, d),
	}
	changed := len(i.AddedAlways)+len(i.RemovedAlways)+len(i.AddedDynamic)+len(i.RemovedDynamic) > 0 || before.Mode != after.Mode || !slices.Equal(before.Missing, after.Missing)
	// In legacy mode all winners are the default, even when the owner
	// has already staged a different classification for a future rollout.
	if before.Mode == Legacy {
		a = append(a, b...)
	}
	if after.Mode == Legacy {
		c = append(c, d...)
	}
	i.BeforeCount, i.AfterCount = len(a), len(c)
	i.NewlyAutomatic = difference(c, a)
	i.NoLongerAutomatic = difference(a, c)
	return i, changed
}

// A preview is stateless and expires on restart or after ten minutes. Bind
// approval to the exact edit and to all projects that were in scope.
var previewSecret = []byte(rand.Text())

func approval(edit PolicyEdit, revisions []string, expires int64) string {
	edit.PreviewID = ""
	mac := hmac.New(sha256.New, previewSecret)
	mac.Write([]byte(fingerprint([]any{edit, revisions, expires})))
	return strconv.FormatInt(expires, 10) + "." + hex.EncodeToString(mac.Sum(nil))
}

// EditPolicy must run under LockArchive with a transaction covering all
// applicable owners. The only write is an atomic replacement of one policy.
func (f *Folders) EditPolicy(ctx context.Context, tx *sql.Tx, edit PolicyEdit, apply bool, actor PolicyActor) (PolicyPreview, error) {
	var out PolicyPreview
	l := f.library(ctx, tx)
	current, err := l.policy(edit.Scope)
	if err != nil {
		return out, err
	}
	if edit.ExpectedRevision == "" {
		return out, fmt.Errorf("%w: expected_revision is required", ErrSelection)
	}
	if current.Revision != edit.ExpectedRevision {
		return out, ErrStale
	}
	original := l.nodes[edit.Scope]
	next, err := original.changed(current, edit)
	if err != nil {
		return out, err
	}
	data, err := yaml.Marshal(next.Rules)
	if err != nil {
		return out, err
	}
	if len(data) > maxPolicyBytes {
		return out, fmt.Errorf("%w: policy exceeds 1 MiB", ErrSelection)
	}
	next.FileRevision = fingerprint(data)
	projects, err := l.projects(edit.Scope)
	if err != nil {
		return out, err
	}
	before := make([]Policy, len(projects))
	revisions := []string{f.root, current.Revision}
	for i, project := range projects {
		before[i], err = l.policy(project)
		if err != nil {
			return out, err
		}
		revisions = append(revisions, before[i].Revision)
	}
	l.nodes[edit.Scope] = next
	out.Policy, err = l.policy(edit.Scope)
	if err != nil {
		return out, err
	}
	if edit.Enabled != nil && *edit.Enabled && len(out.Policy.Missing) > 0 {
		return out, fmt.Errorf("%w: repair missing requirements before enabling dynamic creation", ErrPolicy)
	}
	out.Affected = []Impact{}
	for i, project := range projects {
		after, err := l.policy(project)
		if err != nil {
			return out, err
		}
		if delta, changed := impact(before[i], after); changed {
			out.Affected = append(out.Affected, delta)
		} else {
			out.Unchanged++
			out.Siblings = append(out.Siblings, UnchangedProject{project.OwnerID, after.Name})
		}
	}
	if edit.Scope.Scope == "project" {
		rows, err := tx.QueryContext(ctx, "SELECT id,name FROM projects WHERE workspace_id=? AND id<>? ORDER BY id", original.WorkspaceID, edit.OwnerID)
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			var sibling UnchangedProject
			if err := rows.Scan(&sibling.ProjectID, &sibling.Name); err != nil {
				return out, err
			}
			out.Siblings = append(out.Siblings, sibling)
		}
		if err := rows.Err(); err != nil {
			return out, err
		}
	}
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM projects").Scan(&total); err != nil {
		return out, err
	}
	out.Unchanged += total - len(projects)
	if !apply {
		out.ExpiresAt = time.Now().Add(10 * time.Minute).Unix()
		out.PreviewID = approval(edit, revisions, out.ExpiresAt)
		return out, nil
	}
	stamp, _, _ := strings.Cut(edit.PreviewID, ".")
	expires, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || time.Now().Unix() >= expires || !hmac.Equal([]byte(edit.PreviewID), []byte(approval(edit, revisions, expires))) {
		return out, fmt.Errorf("%w: a current preview of this exact edit is required", ErrStale)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := f.writeRules(edit.Scope, data, original.FileRevision); err != nil {
		return out, err
	}
	slog.Info("changed task context policy", "client", actor.Client, "task_id", actor.TaskID, "session_id", actor.SessionID, "scope", edit.Scope.Scope, "owner_id", edit.OwnerID, "previous", original.Rules, "current", next.Rules, "changes", edit.Changes)
	return out, nil
}

func (f *Folders) writeRules(key Scope, data []byte, previous string) error {
	path := f.policyFile(key)
	dir := filepath.Dir(path)
	if err := f.generatedDirectory(dir, true); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".inclusion-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	_, revision, err := f.readRules(key)
	if err != nil {
		return err
	}
	if revision != previous {
		return ErrStale
	}
	return os.Rename(tmp.Name(), path)
}
