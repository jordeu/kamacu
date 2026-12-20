// Package isolation prepares a private SmolVM for a Kamacu task.
// All resource decisions are made on the host. A terminal and its children
// share exactly the same authority as every other tab in that task.
package isolation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode"
)

type Rule struct {
	Path   string `json:"path"`
	Access string `json:"access"` // read, edit or none
}

// Access bounds the filtered snapshot and available host connections. A
// reference requires both the consumer's choice and the source's opt-in.
type Access struct {
	OnlySelected bool   `json:"onlySelected,omitempty"`
	ReadOnly     bool   `json:"readOnly,omitempty"`
	Rules        []Rule `json:"rules,omitempty"`
	Share        bool   `json:"share,omitempty"`
	Reference    int64  `json:"reference,omitempty"`
	Model        bool   `json:"model,omitempty"`
	GitHub       bool   `json:"github,omitempty"`
	AWS          bool   `json:"aws,omitempty"`
	Packages     bool   `json:"packages,omitempty"`
	Go           bool   `json:"go,omitempty"`
	Node         bool   `json:"node,omitempty"`
	Python       bool   `json:"python,omitempty"`
}

type Scope struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Connection string `json:"connection,omitempty"`
	Workspace  int64  `json:"workspace,omitempty"`
	Enabled    *bool  `json:"enabled"`
	Access     Access `json:"access"`
}
type Settings struct {
	Revision   int64   `json:"revision"`
	Enabled    bool    `json:"enabled"`
	Workspaces []Scope `json:"workspaces"`
	Projects   []Scope `json:"projects"`
}

type Change struct {
	Revision int64  `json:"revision"`
	Scope    string `json:"scope"`
	ID       int64  `json:"id"`
	Enabled  *bool  `json:"enabled"`
	Access   Access `json:"access"`
}

var ErrStale = errors.New("isolation settings changed, refresh before saving")

func ReadSettings(ctx context.Context, db *sql.DB) (Settings, error) {
	s := Settings{Workspaces: []Scope{}, Projects: []Scope{}}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "SELECT enabled,revision FROM isolation_settings WHERE id=1").Scan(&s.Enabled, &s.Revision); err != nil {
		return s, err
	}
	for i, q := range []string{
		`SELECT w.id,w.name,0,i.enabled,'{}','' FROM workspaces w LEFT JOIN isolation_workspaces i ON w.id=i.workspace_id ORDER BY w.name,w.id`,
		`SELECT p.id,p.name,p.workspace_id,i.enabled,COALESCE(i.access,'{}'),p.id || '-' || owner.generation || '.json' FROM projects p JOIN project_context_owners owner ON owner.owner_id=p.id LEFT JOIN isolation_projects i ON p.id=i.project_id ORDER BY p.name,p.id`,
	} {
		rows, err := tx.QueryContext(ctx, q)
		if err != nil {
			return s, err
		}
		for rows.Next() {
			var v Scope
			var data string
			if err = rows.Scan(&v.ID, &v.Name, &v.Workspace, &v.Enabled, &data, &v.Connection); err != nil {
				rows.Close()
				return s, err
			}
			if err = json.Unmarshal([]byte(data), &v.Access); err != nil {
				rows.Close()
				return s, err
			}
			if i == 0 {
				s.Workspaces = append(s.Workspaces, v)
			} else {
				s.Projects = append(s.Projects, v)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return s, err
		}
	}
	return s, tx.Commit()
}

func (a Access) validate() error {
	if len(a.Rules) > 64 || a.Reference < 0 {
		return errors.New("invalid number of rules or reference")
	}
	seen := map[string]bool{}
	for _, r := range a.Rules {
		if !validPath(r.Path) || seen[r.Path] || (r.Access != "read" && r.Access != "edit" && r.Access != "none") {
			return errors.New("use a unique relative file or folder and choose read, edit or none")
		}
		seen[r.Path] = true
	}
	return nil
}

func unsafeCharacter(c rune) bool {
	return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) || c == '\u2028' || c == '\u2029'
}

func validPath(path string) bool {
	return path != "." && len(path) <= 1024 && fs.ValidPath(path) && !strings.Contains(path, `\`) && strings.IndexFunc(path, unsafeCharacter) < 0
}

func (a Access) permission(path string) string {
	// The default is a private writable copy. A rule for a descendant can
	// grant edits inside a read-only project. An explicit exclusion wins.
	if !validPath(path) || sensitive(path) {
		return "none"
	}
	result := "edit"
	if a.OnlySelected {
		result = "none"
	} else if a.ReadOnly {
		result = "read"
	}
	longest := 0
	for _, r := range a.Rules {
		if path == r.Path || strings.HasPrefix(path, r.Path+"/") {
			if r.Access == "none" {
				return "none"
			}
			if len(r.Path) > longest {
				result = r.Access
				longest = len(r.Path)
			}
		}
	}
	return result
}

func Save(ctx context.Context, db *sql.DB, c Change) error {
	if err := c.Access.validate(); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	updated, err := tx.ExecContext(ctx, "UPDATE isolation_settings SET revision=revision+1 WHERE id=1 AND revision=?", c.Revision)
	if err != nil {
		return err
	}
	if count, _ := updated.RowsAffected(); count != 1 {
		return ErrStale
	}
	switch c.Scope {
	case "global":
		if c.ID != 0 || c.Enabled == nil {
			return errors.New("global isolation requires an explicit default")
		}
		_, err = tx.ExecContext(ctx, "UPDATE isolation_settings SET enabled=? WHERE id=1", *c.Enabled)
	case "workspace":
		if c.ID <= 0 {
			return errors.New("invalid workspace")
		}
		if c.Enabled == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM isolation_workspaces WHERE workspace_id=?", c.ID)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO isolation_workspaces(workspace_id,enabled) VALUES(?,?) ON CONFLICT(workspace_id) DO UPDATE SET enabled=excluded.enabled`, c.ID, *c.Enabled)
		}
	case "project":
		if c.ID <= 0 || c.Access.Reference == c.ID {
			return errors.New("invalid project reference")
		}
		if c.Access.Reference != 0 {
			var allowed bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM isolation_projects WHERE project_id=? AND json_extract(access,'$.share')=1)`, c.Access.Reference).Scan(&allowed)
			if err != nil {
				return err
			}
			if !allowed {
				return errors.New("the reference project must allow read-only sharing")
			}
		}
		data, _ := json.Marshal(c.Access)
		_, err = tx.ExecContext(ctx, `INSERT INTO isolation_projects(project_id,enabled,access) VALUES(?,?,?) ON CONFLICT(project_id) DO UPDATE SET enabled=excluded.enabled, access=excluded.access`, c.ID, c.Enabled, string(data))
	default:
		return errors.New("unknown isolation scope")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

type Plan struct {
	Task, Project, Workspace   int64
	Created, Dir, Repo, Engine string
	Generation                 string
	Enabled                    bool
	Access                     Access
	ReferenceRoot              string
	ReferenceAccess            Access
}

// Resolve in one statement, including the reference's independent policy.
// A missing policy singleton, invalid JSON or a failed read is a hard error.
func Resolve(ctx context.Context, db *sql.DB, id int64) (Plan, error) {
	var p Plan
	var data, ref string
	err := db.QueryRowContext(ctx, `SELECT t.id,p.id,p.workspace_id,t.created_at,COALESCE(t.working_dir,''),p.repo_path,a.engine,owner.generation,
 COALESCE(ip.enabled,iw.enabled,g.enabled), COALESCE(ip.access,'{}'), COALESCE(r.repo_path,''),COALESCE(ir.access,'{}')
 FROM tasks t JOIN projects p ON t.project_id=p.id
 JOIN project_context_owners owner ON owner.owner_id=p.id
 JOIN task_agents ta ON ta.task_id=t.id JOIN agents a ON ta.agent_id=a.id
 JOIN isolation_settings g ON g.id=1
 LEFT JOIN isolation_workspaces iw ON iw.workspace_id=p.workspace_id
 LEFT JOIN isolation_projects ip ON ip.project_id=p.id
 LEFT JOIN projects r ON r.id=json_extract(ip.access,'$.reference')
 LEFT JOIN isolation_projects ir ON ir.project_id=r.id
 WHERE t.id=?`, id).Scan(&p.Task, &p.Project, &p.Workspace, &p.Created, &p.Dir, &p.Repo, &p.Engine, &p.Generation, &p.Enabled, &data, &p.ReferenceRoot, &ref)
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal([]byte(data), &p.Access); err != nil {
		return p, err
	}
	if err = json.Unmarshal([]byte(ref), &p.ReferenceAccess); err != nil {
		return p, err
	}
	if err = p.Access.validate(); err != nil {
		return p, err
	}
	return p, p.ReferenceAccess.validate()
}

func (p Plan) referenceAllowed() bool {
	return p.Access.Reference == 0 || p.ReferenceRoot != "" && p.ReferenceAccess.Share && p.Access.Reference != p.Project
}

func (p Plan) fingerprint() string {
	// Changing mounted sockets and file visibility needs a new machine.
	p.Access.Share = false
	// A reference exposes filtered files only. Its model and other
	// connections are independent of this VM.
	p.ReferenceAccess = Access{Share: p.ReferenceAccess.Share, OnlySelected: p.ReferenceAccess.OnlySelected, Rules: p.ReferenceAccess.Rules}
	p.Enabled = false
	b, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
