package projectcontext

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
)

const (
	Legacy  = "legacy"
	Dynamic = "dynamic"
	Always  = "always"
)

type Scope struct {
	Scope   string `json:"scope"`
	OwnerID int64  `json:"owner_id,omitempty"`
}

func (s Source) scope() Scope { return Scope{s.Scope, s.Owner} }

type owner struct {
	Source
	Name        string
	WorkspaceID int64
}

func lookupOwner(ctx context.Context, tx *sql.Tx, key Scope) (owner, error) {
	o := owner{Source: Source{Scope: key.Scope, Owner: key.OwnerID}}
	var err error
	switch {
	case key.Scope == "global" && key.OwnerID == 0:
		o.Name = "Global"
		return o, nil
	case key.Scope == "workspace" && key.OwnerID > 0:
		err = tx.QueryRowContext(ctx, `SELECT w.name,c.generation FROM workspaces w JOIN workspace_context_owners c ON c.owner_id=w.id WHERE w.id=?`, key.OwnerID).Scan(&o.Name, &o.Generation)
	case key.Scope == "project" && key.OwnerID > 0:
		err = tx.QueryRowContext(ctx, `SELECT p.name,p.workspace_id,c.generation FROM projects p JOIN project_context_owners c ON c.owner_id=p.id WHERE p.id=?`, key.OwnerID).Scan(&o.Name, &o.WorkspaceID, &o.Generation)
	default:
		return owner{}, fmt.Errorf("%w: choose global or specify a workspace or project owner_id", ErrSelection)
	}
	if err != nil {
		return owner{}, err
	}
	return o, validateOwnerGeneration(o.Scope, o.Generation)
}

func parseSource(id string) (Source, error) {
	var s Source
	parts := strings.Split(id, "/")
	s.Scope = parts[0]
	switch {
	case s.Scope == "global":
		parts = parts[1:]
	case len(parts) >= 4 && (s.Scope == "workspace" || s.Scope == "project"):
		s.Owner, _ = strconv.ParseInt(parts[1], 10, 64)
		s.Generation = parts[2]
		if s.Owner <= 0 || validateOwnerGeneration(s.Scope, s.Generation) != nil {
			return Source{}, ErrSelection
		}
		parts = parts[3:]
	default:
		return Source{}, ErrSelection
	}
	if len(parts) == 1 && parts[0] == "memory" {
		s.Kind, s.Name = "memory", "memory.md"
	} else if len(parts) == 2 && parts[0] == "skill" && filepath.IsLocal(parts[1]) && parts[1] != "." {
		s.Kind, s.Name = "skill", parts[1]
	} else {
		return Source{}, ErrSelection
	}
	if s.ID() != id {
		return Source{}, ErrSelection
	}
	return s, nil
}

func sourceScope(id string) (Scope, error) {
	s, err := parseSource(id)
	return s.scope(), err
}

// Policy files stay with their owning folders. Additional requirements point
// to the exact inherited source so a project move cannot silently retarget one.
type inclusion struct {
	Version int               `yaml:"version" json:"version"`
	Enabled bool              `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Memory  string            `yaml:"memory,omitempty" json:"memory,omitempty"`
	Skills  map[string]string `yaml:"skills,omitempty" json:"skills,omitempty"`
	Require []string          `yaml:"require,omitempty" json:"require,omitempty"`
}

func (f *Folders) policyFile(s Scope) string {
	if s.Scope == "global" {
		return filepath.Join(f.root, "inclusion.yaml")
	}
	return filepath.Join(f.scopeDir(s.Scope, s.OwnerID), "inclusion.yaml")
}

const maxPolicyBytes = 1 << 20

func (f *Folders) readRules(key Scope) (inclusion, string, error) {
	path := f.policyFile(key)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return inclusion{Version: 1}, "", nil
	}
	if err != nil {
		return inclusion{}, "", err
	}
	bad := func(reason string) (inclusion, string, error) {
		return inclusion{}, "", fmt.Errorf("%w: %s %d inclusion.yaml: %s", ErrPolicy, key.Scope, key.OwnerID, reason)
	}
	if !info.Mode().IsRegular() || info.Size() > maxPolicyBytes {
		return bad("expected a regular file up to 1 MiB")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return inclusion{}, "", err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return inclusion{}, "", err
	}
	if !os.SameFile(info, actual) {
		return inclusion{}, "", ErrStale
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxPolicyBytes+1))
	if err != nil {
		return inclusion{}, "", err
	}
	if len(raw) > maxPolicyBytes {
		return bad("policy exceeds 1 MiB")
	}
	var rules inclusion
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&rules); err != nil || decoder.Decode(new(any)) != io.EOF {
		return bad("expected a single YAML document with version, enabled, memory, skills or require fields")
	}
	if rules.Version != 1 {
		return bad("expected version 1")
	}
	if rules.Enabled && key.Scope != "project" {
		return bad("only projects may enable dynamic task creation")
	}
	if rules.Memory != "" && rules.Memory != Always && rules.Memory != Dynamic {
		return bad("memory must be always or dynamic")
	}
	for name, mode := range rules.Skills {
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || (mode != Always && mode != Dynamic) {
			return bad("invalid skill name or inclusion mode")
		}
	}
	seen := map[string]bool{}
	for _, id := range rules.Require {
		scope, err := sourceScope(id)
		if err != nil || seen[id] || scope.Scope == "project" || scope.Scope == key.Scope || key.Scope == "global" {
			return bad("require must contain unique inherited source IDs")
		}
		seen[id] = true
	}
	return rules, fingerprint(raw), nil
}

type policyNode struct {
	owner
	Problem      string
	Rules        inclusion
	FileRevision string
	Items        []CatalogSource
}

// A library is short-lived, scoped to one database transaction. A project
// lookup reads just its ancestors. A review shares each scope scan across
// all descendant views, including workspaces without projects.
type library struct {
	f         *Folders
	ctx       context.Context
	tx        *sql.Tx
	nodes     map[Scope]*policyNode
	inventory bool
}

func (f *Folders) library(ctx context.Context, tx *sql.Tx) *library {
	return &library{f: f, ctx: ctx, tx: tx, nodes: map[Scope]*policyNode{}}
}

func (l *library) node(key Scope) (*policyNode, error) {
	if n := l.nodes[key]; n != nil {
		return n, nil
	}
	o, err := lookupOwner(l.ctx, l.tx, key)
	if err != nil {
		return nil, err
	}
	n := &policyNode{owner: o}
	n.Rules, n.FileRevision, err = l.f.readRules(key)
	// A reviewer may still inspect files elsewhere when one scope has a
	// malformed rule file. Never use a partial policy for edits or creation.
	if l.inventory && errors.Is(err, ErrPolicy) {
		n.Problem = err.Error()
		n.Rules = inclusion{Version: 1}
	} else if err != nil {
		return nil, err
	}
	n.Items, err = l.f.scanSources(o.Source, true)
	if err != nil {
		return nil, err
	}
	l.nodes[key] = n
	return n, nil
}

func (l *library) scopes(key Scope) ([]*policyNode, error) {
	n, err := l.node(key)
	if err != nil {
		return nil, err
	}
	if key.Scope == "global" {
		return []*policyNode{n}, nil
	}
	parent := Scope{"global", 0}
	if key.Scope == "project" {
		parent = Scope{"workspace", n.WorkspaceID}
	}
	base, err := l.scopes(parent)
	if err != nil {
		return nil, err
	}
	return append(base, n), nil
}

func (l *library) keys() ([]Scope, error) {
	rows, err := l.tx.QueryContext(l.ctx, `SELECT 'workspace',id FROM workspaces UNION ALL SELECT 'project',id FROM projects ORDER BY 1 DESC,2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []Scope{{"global", 0}}
	for rows.Next() {
		var k Scope
		if err := rows.Scan(&k.Scope, &k.OwnerID); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (l *library) projects(key Scope) ([]Scope, error) {
	if key.Scope == "project" {
		return []Scope{key}, nil
	}
	rows, err := l.tx.QueryContext(l.ctx, `SELECT id FROM projects WHERE ?=0 OR workspace_id=? ORDER BY id`, key.OwnerID, key.OwnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scope
	for rows.Next() {
		p := Scope{Scope: "project"}
		if err := rows.Scan(&p.OwnerID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type RuleEntry struct {
	CatalogSource
	Inclusion     string  `json:"inclusion"`
	RequiredBy    []Scope `json:"required_by,omitempty"`
	LocalRequired bool    `json:"local_required"`
	Locked        bool    `json:"locked"`
	OverriddenBy  string  `json:"overridden_by,omitempty"`
}

type MissingRule struct {
	Scope
	SourceID string `json:"source_id"`
}

type Policy struct {
	Scope
	Local    inclusion        `json:"local"`
	Name     string           `json:"name"`
	Mode     string           `json:"mode"`
	Revision string           `json:"revision"`
	Entries  []RuleEntry      `json:"entries"`
	Coverage []SourceCoverage `json:"coverage,omitempty"`
	Missing  []MissingRule    `json:"missing,omitempty"`
}

// Include configured sources whose files have vanished. An absent optional
// source is a review finding, while required ones also block creation.
func (n *policyNode) sources() []CatalogSource {
	if n.Rules.Memory == "" && len(n.Rules.Skills) == 0 {
		return n.Items
	}
	items := slices.Clone(n.Items)
	add := func(kind, name string) {
		s := n.Source
		s.Kind, s.Name = kind, name
		if slices.ContainsFunc(n.Items, func(v CatalogSource) bool { return v.Source == s }) {
			return
		}
		if kind == "memory" {
			name = n.Scope + " memory"
		}
		items = append(items, CatalogSource{Entry: Entry{Source: s, ID: s.ID(), DisplayName: name}, Problem: "Configured source unavailable"})
	}
	if n.Rules.Memory != "" {
		add("memory", "memory.md")
	}
	for _, name := range slices.Sorted(maps.Keys(n.Rules.Skills)) {
		add("skill", name)
	}
	return items
}

func (n *policyNode) always(s Source) bool {
	if s.Kind == "memory" {
		return n.Rules.Memory != Dynamic
	}
	if mode, ok := n.Rules.Skills[s.Name]; ok {
		return mode == Always
	}
	return s.Scope == "global" && (s.Name == "find-project" || s.Name == "new-task")
}

func slot(s Source) string {
	if s.Kind == "memory" {
		return s.ID()
	}
	return "skill/" + s.Name
}

func resolvePolicy(nodes []*policyNode) Policy {
	last := nodes[len(nodes)-1]
	key := last.Source.scope()
	p := Policy{Scope: key, Local: last.Rules, Name: last.Name, Mode: Legacy, Revision: fingerprint(nodes), Entries: []RuleEntry{}}
	if last.Rules.Enabled {
		p.Mode = Dynamic
	}
	// The closest available source wins. Requirements are additive across all
	// same-name versions. A missing configured source requires explicit repair.
	winners := map[string]string{}
	required := map[string][]Scope{}
	byID := map[string]Source{}
	for _, n := range nodes {
		local := n.Source.scope()
		for _, v := range n.Items {
			if !v.Available {
				continue
			}
			s := v.Source
			byID[v.ID] = s
			winners[slot(s)] = v.ID
			if n.always(s) && !slices.Contains(required[slot(s)], local) {
				required[slot(s)] = append(required[slot(s)], local)
			}
		}
		missing := func(id string) {
			p.Missing = append(p.Missing, MissingRule{local, id})
		}
		for name, mode := range n.Rules.Skills {
			s := n.Source
			s.Kind, s.Name = "skill", name
			if _, ok := byID[s.ID()]; !ok && mode == Always {
				missing(s.ID())
			}
		}
		if n.Rules.Memory == Always {
			s := n.Source
			s.Kind = "memory"
			if _, ok := byID[s.ID()]; !ok {
				missing(s.ID())
			}
		}
		for _, id := range n.Rules.Require {
			s, ok := byID[id]
			if !ok {
				missing(id)
				continue
			}
			if !slices.Contains(required[slot(s)], local) {
				required[slot(s)] = append(required[slot(s)], local)
			}
		}
	}
	slices.SortFunc(p.Missing, func(a, b MissingRule) int { return strings.Compare(a.SourceID, b.SourceID) })
	for i := len(nodes) - 1; i >= 0; i-- {
		for _, v := range nodes[i].sources() {
			k := slot(v.Source)
			e := RuleEntry{CatalogSource: v, Inclusion: Dynamic, RequiredBy: required[k]}
			if !v.Available && nodes[i].always(v.Source) {
				e.Inclusion = Always
			}
			e.Default = v.Available && winners[k] == v.ID
			if !e.Default {
				e.OverriddenBy = winners[k]
			}
			for _, r := range e.RequiredBy {
				e.Inclusion = Always
				if r == key {
					e.LocalRequired = true
				} else {
					e.Locked = true
				}
			}
			p.Entries = append(p.Entries, e)
		}
	}
	return p
}

func (l *library) policy(key Scope) (Policy, error) {
	nodes, err := l.scopes(key)
	if err != nil {
		return Policy{}, err
	}
	return resolvePolicy(nodes), nil
}

func (f *Folders) Policy(ctx context.Context, tx *sql.Tx, key Scope) (Policy, error) {
	return f.library(ctx, tx).policy(key)
}
