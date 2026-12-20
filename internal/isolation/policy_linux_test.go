package isolation

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInheritance(t *testing.T) {
	m, _ := fixture(t)
	ctx := t.Context()
	s, err := ReadSettings(ctx, m.db)
	if err != nil || s.Revision != 1 || s.Enabled || len(s.Projects) != 1 || s.Projects[0].Enabled != nil || s.Workspaces[0].Enabled != nil {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	rev := s.Revision
	save := func(scope string, id int64, val *bool) {
		t.Helper()
		if err := Save(ctx, m.db, Change{Revision: rev, Scope: scope, ID: id, Enabled: val}); err != nil {
			t.Fatal(err)
		}
		rev++
	}
	on, off := true, false
	for _, g := range []*bool{&off, &on} {
		save("global", 0, g)
		for _, w := range []*bool{nil, &on, &off} {
			save("workspace", s.Projects[0].Workspace, w)
			for _, p := range []*bool{nil, &on, &off} {
				save("project", 1, p)
				want := *g
				if w != nil {
					want = *w
				}
				if p != nil {
					want = *p
				}
				plan, err := Resolve(ctx, m.db, 1)
				if err != nil || plan.Enabled != want {
					t.Fatalf("revision %d: want enabled=%t, got %t %v", rev, want, plan.Enabled, err)
				}
			}
		}
	}
	if !errors.Is(Save(ctx, m.db, Change{Revision: 1, Scope: "global", Enabled: &on}), ErrStale) {
		t.Fatal("stale write accepted")
	}
	if err := Save(ctx, m.db, Change{Revision: rev, Scope: "global"}); err == nil {
		t.Fatal("global inherit accepted")
	}
	if s, err = ReadSettings(ctx, m.db); err != nil || s.Revision != rev {
		t.Fatal("failed writes changed revision")
	}
	if _, err = m.db.Exec("DELETE FROM isolation_settings"); err != nil {
		t.Fatal(err)
	}
	if _, err = Resolve(ctx, m.db, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing policy allowed a launch")
	}
}

func TestReferenceNeedsIndependentConsent(t *testing.T) {
	m, repo := fixture(t)
	ctx := t.Context()
	on := true
	if _, err := m.db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(2,'reference',?)", repo+"-other"); err != nil {
		t.Fatal(err)
	}
	c := Change{Scope: "project", ID: 1, Revision: 1, Enabled: &on, Access: Access{Reference: 2}}
	if Save(ctx, m.db, c) == nil {
		t.Fatal("shared without source consent")
	}
	ref := Change{Scope: "project", ID: 2, Revision: 1, Access: Access{Share: true, Rules: []Rule{{"conf", "none"}}}}
	if err := Save(ctx, m.db, ref); err != nil {
		t.Fatal(err)
	}
	c.Revision++
	if err := Save(ctx, m.db, c); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(ctx, m.db, 1)
	if err != nil || !p.referenceAllowed() || p.ReferenceAccess.permission("conf/private") != "none" {
		t.Fatalf("reference policy: %v", err)
	}
	ref.Revision = 3
	ref.Access.Share = false
	if err := Save(ctx, m.db, ref); err != nil {
		t.Fatal(err)
	}
	q, err := Resolve(ctx, m.db, 1)
	if err != nil || q.referenceAllowed() || p.fingerprint() == q.fingerprint() {
		t.Fatalf("revocation not reflected: %v", err)
	}
	if _, err = m.Launch(ctx, q, false, false); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("reference revocation did not block launch: %v", err)
	}
	if _, err = m.Info(ctx, 1); err != nil {
		t.Fatal("cannot inspect revoked VM", err)
	}
}

func TestFilePermissions(t *testing.T) {
	a := Access{ReadOnly: true, Rules: []Rule{{"src", "edit"}, {"src/docs", "read"}, {"src/private", "none"}, {"src/private/sub", "edit"}, {"src/.aws", "edit"}}}
	for path, want := range map[string]string{
		"src/app.go": "edit", "src/docs/how.md": "read", "src/docs-extra/help": "edit", "src2/f": "read", "src/private/sub/f": "none",
		"src/.aws/config": "none", "src/id_rsa": "none", "src/.Env.local": "none", "src/config/KEY.PEM": "none",
		"src/test.db.isolation/connections/1.json": "none", "src/nested/.git/index": "none",
		"src/sub/.npmrc": "none", "src/.codex/auth.json": "none", "src/.claude/settings.json": "none",
	} {
		if got := a.permission(path); got != want {
			t.Errorf("%q %s, want %s", path, got, want)
		}
	}
	a.OnlySelected = true
	if a.permission("unknown/file") != "none" || a.permission("src/src.go") != "edit" || a.permission("src/docs/a.md") != "read" {
		t.Fatal("default-exclude did not preserve the explicit selection")
	}
	for _, path := range []string{"", ".", "..", "/home", "../key", "src/../path", "src//secrets", "x\\y", "a\x00b", "a\u202eb", "a\nb", "bad/"} {
		if validPath(path) || a.permission(path) != "none" || (Access{Rules: []Rule{{path, "edit"}}}).validate() == nil {
			t.Errorf("accepted %q", path)
		}
	}
	if (Access{Rules: []Rule{{"a", "edit"}, {"a", "none"}}}).validate() == nil {
		t.Error("duplicates accepted")
	}
	for _, text := range []string{"a\u202eb", "a\x1b[2J", "a\x00b", string([]byte{0xff}), strings.Repeat("x", maxReview+1)} {
		if _, err := textContent([]byte(text)); err == nil {
			t.Error("allowed unsafe file for review")
		}
	}
}

func TestSnapshotBoundary(t *testing.T) {
	m, repo := fixture(t)
	ctx := t.Context()
	for _, path := range []string{".gitignore", "ignored", "untracked"} {
		if err := os.WriteFile(filepath.Join(repo, path), []byte("ignored\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(other, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, repo, "add", "link", ".gitignore"); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(ctx, m.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	p.Access = Access{Rules: []Rule{{"forbidden", "none"}}}
	dest := t.TempDir()
	manifest, err := stage(ctx, repo, dest, repo, p.Access)
	if err != nil || len(manifest.Files) != 3 || manifest.Hidden != 3 {
		t.Fatalf("%v %v", manifest, err)
	}
	for _, name := range []string{".env", ".git", "ignored", "link", "forbidden", "untracked"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Errorf("staged %s", name)
		}
		if _, err := validateBase(ctx, p, manifest, name); err == nil {
			t.Errorf("export target accepted %s", name)
		}
	}
	if _, err := validateBase(ctx, p, manifest, "brand/new"); err != nil {
		t.Fatal(err)
	}
	if _, err := stage(ctx, repo, t.TempDir(), t.TempDir(), p.Access); err == nil {
		t.Fatal("foreign repo accepted")
	}
	// A tracked regular file cannot be swapped out for a symlink or hard link.
	for i, link := range []func(string, string) error{os.Symlink, os.Link} {
		path := filepath.Join(repo, "source.txt")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := link(other, path); err != nil {
			t.Fatal(err)
		}
		if _, err := stage(ctx, repo, t.TempDir(), repo, p.Access); err == nil {
			t.Error("followed link", i)
		}
		if _, err := validateBase(ctx, p, manifest, "source.txt"); err == nil {
			t.Error("link accepted", i)
		}
	}
}
