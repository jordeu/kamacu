package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kamacu/internal/github"
	"kamacu/internal/projectcontext"
)

func contextRequest[T any](t *testing.T, method, path string, body any, expect int) T {
	t.Helper()
	code, response := doJSON(t, method, path, body)
	if code != expect {
		t.Fatalf("%s %s got %d, want %d: %v", method, path, code, expect, response)
	}
	b, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func policyFor(t *testing.T, base, scope string, id int64) projectcontext.Policy {
	t.Helper()
	target := base + "/api/context/policy?scope=" + scope
	if id != 0 {
		target += fmt.Sprintf("&owner_id=%d", id)
	}
	return contextRequest[projectcontext.Policy](t, "GET", target, nil, 200)
}

func changePolicy(t *testing.T, base string, p projectcontext.Policy, enabled *bool, changes ...projectcontext.PolicyChange) projectcontext.PolicyPreview {
	t.Helper()
	edit := projectcontext.PolicyEdit{Scope: p.Scope, ExpectedRevision: p.Revision, Enabled: enabled, Changes: changes}
	api := base + "/api/context/policy"
	preview := contextRequest[projectcontext.PolicyPreview](t, "POST", api+"/preview", edit, 200)
	if preview.PreviewID == "" || policyFor(t, base, p.Scope.Scope, p.OwnerID).Revision != p.Revision {
		t.Fatal("preview was not read-only")
	}
	edit.PreviewID = preview.PreviewID
	saved := contextRequest[projectcontext.PolicyPreview](t, "PUT", api, edit, 200)
	if saved.Policy.Revision != preview.Policy.Revision || saved.Policy.Revision != policyFor(t, base, p.Scope.Scope, p.OwnerID).Revision {
		t.Fatal("saved rules differ from preview")
	}
	return saved
}

func contextRule(t *testing.T, p projectcontext.Policy, scope, name string) projectcontext.RuleEntry {
	t.Helper()
	for _, e := range p.Entries {
		if e.Scope == scope && e.Name == name {
			return e
		}
	}
	t.Fatalf("no %s %s in %v", scope, name, p)
	return projectcontext.RuleEntry{}
}

func TestDynamicContextCreation(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	project := f.Directory(pid)
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	options := func() projectcontext.Discovery {
		t.Helper()
		return contextRequest[projectcontext.Discovery](t, "GET", base+"/context?view=dynamic", nil, 200)
	}
	snapshot := func(id int64) projectcontext.TaskView {
		t.Helper()
		return contextRequest[projectcontext.TaskView](t, "GET", fmt.Sprintf("%s/api/tasks/%d/context", srv.URL, id), nil, 200)
	}
	post := func(req map[string]any, status int) map[string]any {
		t.Helper()
		if req["title"] == nil {
			req["title"] = "Dynamic example"
		}
		return contextRequest[map[string]any](t, "POST", base+"/tasks", req, status)
	}
	if d := options(); d.Mode != "legacy" || len(d.Items) != 0 {
		t.Fatal(d)
	}
	post(map[string]any{"dynamic_context": []string{}, "context_revision": "x"}, 400)
	old := taskID(t, post(map[string]any{"title": "Explicitly empty", "context": []string{}}, 201))
	on := true
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "project", pid), &on)
	if d := options(); d.Mode != "dynamic" || d.AlwaysSkills != 2 || d.Items == nil || len(d.Items) != 0 {
		t.Fatal(d)
	}
	noOptions := taskID(t, post(map[string]any{"title": "Automatic baseline"}, 201))
	if v := snapshot(noOptions); v.Decision.Reason != "no_candidates" || v.Decision.SelectionSupplied || v.Decision.InitialProvisioning != "ready" || len(v.Entries) != 2 {
		t.Fatal(v)
	}
	putGuidance(t, filepath.Join(home, "memory.md"), "# Global")
	putGuidance(t, filepath.Join(home, "skills", "db", "SKILL.md"), "older")
	skill := filepath.Join(project, "skills", "db", "SKILL.md")
	putGuidance(t, skill, "---\nname: Database\ndescription: Check storage\n---\n")
	putGuidance(t, filepath.Join(project, "memory.md"), "# Optional")
	p := policyFor(t, srv.URL, "project", pid)
	memory := contextRule(t, p, "project", "memory.md")
	changePolicy(t, srv.URL, p, nil, projectcontext.PolicyChange{SourceID: memory.ID, Action: "dynamic"})
	d := options()
	if len(d.Items) != 2 || d.AlwaysSkills != 2 || d.AlwaysMemories != 1 || d.Items[1].DisplayName != "Database" || d.Items[1].Default {
		t.Fatal(d)
	}
	id := d.Items[1].ID
	if b := post(map[string]any{}, 409); b["code"] != "selection_required" || b["context"] == nil {
		t.Fatal(b)
	}
	for _, args := range []map[string]any{
		{"dynamic_context": nil}, {"context": []string{}}, {"context": []string{}, "dynamic_context": []string{}, "context_revision": d.Revision},
		{"dynamic_context": []string{}}, {"context_revision": d.Revision}, {"dynamic_context": []string{}, "context_revision": nil},
		{"dynamic_context": []string{id, id}, "context_revision": d.Revision}, {"dynamic_context": []string{"global/skill/new-task"}, "context_revision": d.Revision},
		{"dynamic_context": []string{"global/skill/db"}, "context_revision": d.Revision}, {"dynamic_context": []string{"unknown"}, "context_revision": d.Revision},
	} {
		post(args, 400)
	}
	putGuidance(t, skill, "---\nname: Database\ndescription: Changed\n---\n")
	post(map[string]any{"dynamic_context": []string{}, "context_revision": d.Revision}, 409)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM tasks").Scan(&n); err != nil || n != 2 {
		t.Fatal("invalid selection wrote a task", n, err)
	}
	d = options()
	empty := taskID(t, post(map[string]any{"title": "No extras", "dynamic_context": []string{}, "context_revision": d.Revision}, 201))
	with := post(map[string]any{"title": "With extras", "dynamic_context": []string{memory.ID, id}, "context_revision": d.Revision}, 201)
	if with["context_summary"].(map[string]any)["selected_count"] != float64(2) {
		t.Fatal(with)
	}
	chosen := taskID(t, with)
	if v := snapshot(old); len(v.Entries) != 0 || v.Decision.Reason != "exact" {
		t.Fatal(v)
	}
	if v := snapshot(empty); len(v.Entries) != 3 || v.Decision.Reason != "none_selected" || !v.Decision.SelectionSupplied {
		t.Fatal(v)
	}
	if v := snapshot(chosen); len(v.Entries) != 5 || v.Decision.Reason != "selected" || v.Entries[0].Inclusion != "dynamic" || v.Entries[1].SourceID != id {
		t.Fatal(v)
	}
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "project", pid), nil, projectcontext.PolicyChange{SourceID: id, Action: "require"})
	if _, err := f.PrepareTask(t.Context(), db, empty); err != nil {
		t.Fatal(err)
	}
	if v := snapshot(empty); len(v.Entries) != 3 {
		t.Fatal("changed a saved selection", v)
	}
	if v := snapshot(chosen); v.Entries[1].Inclusion != "dynamic" {
		t.Fatal("reclassified an old task", v)
	}
	readGuidance(t, filepath.Join(taskFolder(t, db, f, chosen), "memory", "project.md"), "# Optional")
}

func TestContextPolicyInheritanceAndPreview(t *testing.T) {
	srv, _, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	sibling := createProject(t, srv, gitRepoWithCommit(t))
	putGuidance(t, filepath.Join(home, "skills", "db", "SKILL.md"), "global")
	policy := func() projectcontext.Policy { return policyFor(t, srv.URL, "project", pid) }
	global := func() projectcontext.Policy { return policyFor(t, srv.URL, "global", 0) }
	item := func(p projectcontext.Policy) projectcontext.RuleEntry { return contextRule(t, p, "global", "db") }
	id := item(policy()).ID
	require := projectcontext.PolicyChange{SourceID: id, Action: "require"}
	clear := projectcontext.PolicyChange{SourceID: id, Action: "clear_requirement"}
	api := srv.URL + "/api/context/policy"
	edit := projectcontext.PolicyEdit{Scope: policy().Scope, ExpectedRevision: policy().Revision, Changes: []projectcontext.PolicyChange{require}}
	preview := contextRequest[projectcontext.PolicyPreview](t, "POST", api+"/preview", edit, 200)
	if len(preview.Affected) != 1 || preview.Affected[0].ProjectID != pid || preview.Unchanged != 1 {
		t.Fatal(preview)
	}
	edit.PreviewID = preview.PreviewID
	on := true
	edit.Enabled = &on
	contextRequest[any](t, "PUT", api, edit, 409)
	edit.Enabled = nil
	putGuidance(t, filepath.Join(f.Directory(pid), "memory.md"), "# Changed")
	contextRequest[any](t, "PUT", api, edit, 409)
	if item(policy()).Inclusion != "dynamic" {
		t.Fatal("stale edit applied")
	}
	changePolicy(t, srv.URL, policy(), &on, require)
	if item(policyFor(t, srv.URL, "project", sibling)).Inclusion != "dynamic" {
		t.Fatal("sibling affected")
	}
	changePolicy(t, srv.URL, global(), nil, require)
	if e := item(policy()); !e.Locked || !e.LocalRequired || len(e.RequiredBy) != 2 {
		t.Fatal(e)
	}
	changePolicy(t, srv.URL, global(), nil, clear)
	if e := item(policy()); e.Locked || !e.LocalRequired || e.Inclusion != "always" {
		t.Fatal(e)
	}
	changePolicy(t, srv.URL, policy(), nil, clear)
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "workspace", 1), nil, require)
	edit.ExpectedRevision = policy().Revision
	edit.Changes = []projectcontext.PolicyChange{clear}
	contextRequest[any](t, "POST", api+"/preview", edit, 400)
	putGuidance(t, filepath.Join(f.Directory(pid), "skills", "db", "SKILL.md"), "project")
	winner := contextRule(t, policy(), "project", "db")
	if !winner.Default || !winner.Locked || winner.Inclusion != "always" || item(policy()).OverriddenBy != winner.ID {
		t.Fatal(winner)
	}
	coverage := contextRequest[projectcontext.Policy](t, "GET", api+"?scope=global&source_id="+url.QueryEscape(id), nil, 200)
	if len(coverage.Coverage) != 2 || coverage.Coverage[0].OverriddenBy != winner.ID || coverage.Coverage[1].Inclusion != "always" {
		t.Fatal(coverage)
	}
	if err := os.Remove(filepath.Join(home, "skills", "db", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if len(policy().Missing) != 1 {
		t.Fatal(policy())
	}
	target := fmt.Sprintf("%s/api/projects/%d/context?view=dynamic", srv.URL, pid)
	contextRequest[any](t, "GET", target, nil, 409)
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "workspace", 1), nil, clear)
	contextRequest[any](t, "GET", target, nil, 200)
}

func TestContextSourceReview(t *testing.T) {
	srv, _, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	ws := contextRequest[map[string]any](t, "POST", srv.URL+"/api/workspaces", map[string]string{"name": "Unused"}, 201)
	root := filepath.Dir(filepath.Dir(filepath.Dir(f.Directory(pid))))
	unused := filepath.Join(root, "workspaces", fmt.Sprint(ws["id"]), "context")
	putGuidance(t, filepath.Join(unused, "skills", "unused", "SKILL.md"), "no project")
	outside := filepath.Join(t.TempDir(), "secret")
	putGuidance(t, outside, "private")
	blocked := filepath.Join(home, "skills", "blocked")
	if err := os.MkdirAll(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(blocked, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/missing", filepath.Join(home, "skills", "broken")); err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	data := strings.Repeat("x", 65535) + "🏠 end"
	file := filepath.Join(linked, "SKILL.md")
	putGuidance(t, file, data)
	if err := os.Symlink(linked, filepath.Join(home, "skills", "linked")); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, filepath.Join(f.Directory(pid), "skills", "linked", "SKILL.md"), "local")
	putGuidance(t, filepath.Join(home, "memory.md"), "# General\nprivate memory")
	memory := contextRequest[projectcontext.Inventory](t, "GET", srv.URL+"/api/context/sources?kind=memory", nil, 200)
	if b, _ := json.Marshal(memory); len(memory.Items) != 1 || memory.Items[0].ContentRevision == "" || strings.Contains(string(b), "private memory") {
		t.Fatal("expected a memory revision and metadata only")
	}
	uri := srv.URL + "/api/context/sources?kind=skill&limit=2"
	first := contextRequest[projectcontext.Inventory](t, "GET", uri, nil, 200)
	if first.NextCursor == "" || first.Total != 7 {
		t.Fatal(first)
	}
	items := map[string]projectcontext.InventoryItem{}
	for page := first; ; {
		if page.Revision != first.Revision {
			t.Fatal("mixed snapshots")
		}
		for _, v := range page.Items {
			items[v.ID] = v
		}
		if page.NextCursor == "" {
			break
		}
		page = contextRequest[projectcontext.Inventory](t, "GET", uri+"&cursor="+url.QueryEscape(page.NextCursor), nil, 200)
	}
	if len(items) != first.Total {
		t.Fatal(items)
	}
	for _, v := range items {
		if v.Name == "unused" && (v.EligibleProjects != 0 || v.OwnerName != "Unused") {
			t.Fatal(v)
		}
	}
	link := items["global/skill/linked"]
	if link.EligibleProjects != 0 || link.OverriddenProjects != 1 || link.ContentRevision == "" || items["global/skill/broken"].Available || !items["global/skill/blocked"].PreviewBlocked {
		t.Fatal(items)
	}
	if v := items["global/skill/new-task"]; v.BundledRevision == "" || v.ContentRevision != v.BundledRevision {
		t.Fatal(v)
	}
	read := func(id, revision, cursor string, status int) projectcontext.SkillPage {
		t.Helper()
		query := url.Values{"source_id": {id}, "content_revision": {revision}, "cursor": {cursor}}
		return contextRequest[projectcontext.SkillPage](t, "GET", srv.URL+"/api/context/skill?"+query.Encode(), nil, status)
	}
	part := read(link.ID, link.ContentRevision, "", 200)
	if !part.Truncated || part.NextCursor == "" || len(part.Text) > 65536 {
		t.Fatal("unbounded skill page")
	}
	last := read(link.ID, link.ContentRevision, part.NextCursor, 200)
	if last.Truncated || part.Text+last.Text != data {
		t.Fatal("lost content across UTF-8 boundary")
	}
	read("global/skill/blocked", "x", "", 403)
	read("global/skill/broken", "x", "", 404)
	read("global/memory", "x", "", 404)
	read("global/skill/../../secret", "x", "", 400)
	read("workspace/2/6da0049b-0f10-468b-9853-194042e5d838/skill/unused", "x", "", 404)
	putGuidance(t, file, "changed")
	read(link.ID, link.ContentRevision, part.NextCursor, 409)
	contextRequest[any](t, "GET", uri+"&cursor="+url.QueryEscape(first.NextCursor), nil, 409)
	contextRequest[any](t, "GET", uri+"&cursor=bogus", nil, 409)
	contextRequest[any](t, "GET", srv.URL+"/api/context/sources?limit=101", nil, 400)
	for _, path := range []string{unused, f.Directory(pid)} {
		entries, err := os.ReadDir(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range entries {
			if strings.HasPrefix(v.Name(), ".kamacu-") {
				t.Fatal("review created an owner alias")
			}
		}
	}
}

func TestDynamicContextRecurrence(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	project := f.Directory(pid)
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	skill := filepath.Join(home, "skills", "batch", "SKILL.md")
	putGuidance(t, skill, "batch")
	legacy := taskID(t, createTask(t, srv, pid, "Old series"))
	setRecurrent(t, srv, legacy, true)
	on := true
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "project", pid), &on)
	inspect := func(id int64) projectcontext.TaskView {
		t.Helper()
		return contextRequest[projectcontext.TaskView](t, "GET", fmt.Sprintf("%s/api/tasks/%d/context", srv.URL, id), nil, 200)
	}
	successor := func(id int64) int64 {
		t.Helper()
		recurrentMove(t, srv, id, "done")
		var next int64
		if err := db.QueryRow("SELECT max(id) FROM tasks").Scan(&next); err != nil {
			t.Fatal(err)
		}
		if next <= id {
			t.Fatal("missing successor")
		}
		return next
	}
	d := contextRequest[projectcontext.Discovery](t, "GET", base+"/context?view=dynamic", nil, 200)
	batch := d.Items[0].ID
	current := taskID(t, contextRequest[map[string]any](t, "POST", base+"/tasks", map[string]any{"title": "Scheduled work", "dynamic_context": []string{batch}, "context_revision": d.Revision}, 201))
	setRecurrent(t, srv, current, true)
	putGuidance(t, filepath.Join(project, "memory.md"), "# Added")
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "project", pid), nil, projectcontext.PolicyChange{SourceID: batch, Action: "require"})
	next := successor(current)
	if v := inspect(next); len(v.Entries) != 4 || v.Decision.SelectedCount != 0 || v.Decision.Route != "recurrence" || v.NextDynamicContext == nil || (*v.NextDynamicContext)[0] != batch {
		t.Fatal(v)
	}
	if v := inspect(current); len(v.Entries) != 3 || v.Decision.SelectedCount != 1 || v.TemplateRevision != "" {
		t.Fatal(v)
	}
	changePolicy(t, srv.URL, policyFor(t, srv.URL, "project", pid), nil, projectcontext.PolicyChange{SourceID: batch, Action: "clear_requirement"})
	putGuidance(t, filepath.Join(project, "skills", "batch", "SKILL.md"), "replacement")
	if status, b := moveTask(t, srv, next, "done", nil); status != 409 || b["code"] != "context_changed" {
		t.Fatal(status, b)
	}
	var ok bool
	if err := db.QueryRow("SELECT status='todo' AND NOT recurrence_spawned AND id=(SELECT max(id) FROM tasks) FROM tasks WHERE id=?", next).Scan(&ok); err != nil || !ok {
		t.Fatal("stale recurrence did not roll back", err)
	}
	p := policyFor(t, srv.URL, "project", pid)
	set := func(id int64) {
		t.Helper()
		before := inspect(id)
		edit := projectcontext.RecurrenceEdit{ExpectedRevision: before.TemplateRevision, Revision: p.Revision, Dynamic: []string{}}
		api := fmt.Sprintf("%s/api/tasks/%d/context/recurrence", srv.URL, id)
		contextRequest[any](t, "PUT", api, edit, 200)
		contextRequest[any](t, "PUT", api, edit, 409)
		after := inspect(id)
		if len(before.Entries) != len(after.Entries) || after.NextDynamicContext == nil || len(*after.NextDynamicContext) != 0 {
			t.Fatal("conversion changed current selection", after)
		}
		if v := inspect(successor(id)); len(v.Entries) != 3 || v.Decision.AlwaysCount != 3 || v.Decision.SelectedCount != 0 {
			t.Fatal(v)
		}
	}
	set(next)
	set(legacy)
}

func TestDynamicContextBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	srv, _, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	createProject(t, srv, gitRepoWithCommit(t))
	putGuidance(t, filepath.Join(home, "skills", "new-task", "SKILL.md"), "---\nname: new-task\ndescription: Create a task\n---\nMy custom workflow\n")
	putGuidance(t, filepath.Join(home, "skills", "database", "SKILL.md"), "---\nname: Database\ndescription: Check storage and pricing\n---\n")
	putGuidance(t, filepath.Join(f.Directory(pid), "skills", "build", "SKILL.md"), "---\nname: Build tools\ndescription: Diagnose release builds\n---\n")
	putGuidance(t, filepath.Join(f.Directory(pid), "memory.md"), "# Project instructions")
	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Config.Handler)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	ui := httptest.NewServer(mux)
	defer ui.Close()
	cmd := exec.Command("node", "../../scripts/dynamic-context-browser-check.cjs", ui.URL, fmt.Sprint(pid))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestContextRulesSurviveOverridesAndTransfers(t *testing.T) {
	srv, _, f, _ := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	workspace := func(id string) string {
		root := filepath.Dir(filepath.Dir(filepath.Dir(f.Directory(pid))))
		return filepath.Join(root, "workspaces", id, "context")
	}
	putGuidance(t, filepath.Join(workspace("1"), "skills", "db", "SKILL.md"), "personal")
	project := func() projectcontext.Policy { return policyFor(t, srv.URL, "project", pid) }
	key := contextRule(t, project(), "workspace", "db").ID
	on := true
	changePolicy(t, srv.URL, project(), &on, projectcontext.PolicyChange{SourceID: key, Action: "require"})
	override := filepath.Join(f.Directory(pid), "skills", "db", "SKILL.md")
	putGuidance(t, override, "local")
	if selected := contextRule(t, project(), "project", "db"); !selected.Default || !selected.LocalRequired {
		t.Fatal(selected)
	}
	// Classifying a new override as optional must also clear the old local
	// reference. Otherwise the server would still add it automatically.
	overrideID := contextRule(t, project(), "project", "db").ID
	changePolicy(t, srv.URL, project(), nil, projectcontext.PolicyChange{SourceID: overrideID, Action: "dynamic"})
	if v := contextRule(t, project(), "project", "db"); v.Inclusion != "dynamic" || v.LocalRequired {
		t.Fatal(v)
	}
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	if v := contextRule(t, project(), "workspace", "db"); v.Inclusion != "dynamic" || v.LocalRequired {
		t.Fatal(v)
	}
	changePolicy(t, srv.URL, project(), nil, projectcontext.PolicyChange{SourceID: key, Action: "require"})
	putGuidance(t, override, "local")
	changePolicy(t, srv.URL, project(), nil, projectcontext.PolicyChange{SourceID: overrideID, Action: "clear_requirement"})
	if v := contextRule(t, project(), "project", "db"); v.Inclusion != "dynamic" {
		t.Fatal(v)
	}
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	changePolicy(t, srv.URL, project(), nil, projectcontext.PolicyChange{SourceID: key, Action: "require"})
	contextRequest[any](t, "POST", srv.URL+"/api/workspaces", map[string]string{"name": "Other"}, 201)
	putGuidance(t, filepath.Join(workspace("2"), "skills", "db", "SKILL.md"), "other")
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	contextRequest[any](t, "PATCH", base, map[string]int{"workspace_id": 2}, 200)
	p := project()
	if v := contextRule(t, p, "workspace", "db"); v.ID == key || v.Inclusion != "dynamic" || len(p.Missing) != 1 || p.Missing[0].SourceID != key {
		t.Fatal(p)
	}
	contextRequest[any](t, "GET", base+"/context?view=dynamic", nil, 409)
	changePolicy(t, srv.URL, p, nil, projectcontext.PolicyChange{SourceID: key, Action: "clear_requirement"})
	d := contextRequest[projectcontext.Discovery](t, "GET", base+"/context?view=dynamic", nil, 200)
	if len(d.Items) != 1 || d.Items[0].ID == key {
		t.Fatal(d)
	}
}

func TestContextPolicyValidation(t *testing.T) {
	srv, _, f, _ := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	file := filepath.Join(f.Directory(pid), "inclusion.yaml")
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	for _, data := range []string{"", "version: 2", "version: 1\nunknown: true", "version: 1\nskills:\n  a: mandatory", "version: 1\nskills:\n  ../escape: always", "version: 1\n---\nversion: 1", "version: 1\nrequire: ['global/skill/..']", "version: 1\nmemory: auto"} {
		putGuidance(t, file, data)
		contextRequest[any](t, "GET", base+"/context?view=dynamic", nil, 409)
		contextRequest[any](t, "POST", base+"/tasks", map[string]string{"title": "Reject"}, 409)
	}
	incomplete := contextRequest[projectcontext.Inventory](t, "GET", srv.URL+"/api/context/sources", nil, 200)
	if len(incomplete.Problems) != 1 || incomplete.Problems[0].OwnerID != pid || len(incomplete.Items) != 2 {
		t.Fatal(incomplete)
	}
	putGuidance(t, file, "version: 1\nskills:\n  optional: dynamic\n")
	report := contextRequest[projectcontext.Inventory](t, "GET", srv.URL+"/api/context/sources", nil, 200)
	if len(report.Items) != 3 || report.Items[2].Available || report.Items[2].Inclusion != "dynamic" || len(report.Items[2].MissingIn) != 0 {
		t.Fatal(report)
	}
	putGuidance(t, file, "version: 1\nskills:\n  missing: always\n")
	p := policyFor(t, srv.URL, "project", pid)
	if len(p.Missing) != 1 {
		t.Fatal(p)
	}
	uri := srv.URL + "/api/context/sources?kind=skill"
	list := contextRequest[projectcontext.Inventory](t, "GET", uri, nil, 200)
	if len(list.Items) != 3 || list.Items[2].Available || len(list.Items[2].MissingIn) != 1 {
		t.Fatal(list)
	}
	on := true
	edit := projectcontext.PolicyEdit{Scope: p.Scope, ExpectedRevision: p.Revision, Enabled: &on}
	contextRequest[any](t, "POST", srv.URL+"/api/context/policy/preview", edit, 409)
	changePolicy(t, srv.URL, p, &on, projectcontext.PolicyChange{SourceID: p.Missing[0].SourceID, Action: "clear_requirement"})
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	target := filepath.Join(t.TempDir(), "outside")
	putGuidance(t, target, "version: 1")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, file); err != nil {
		t.Fatal(err)
	}
	contextRequest[any](t, "GET", base+"/context?view=dynamic", nil, 409)
	readGuidance(t, target, "version: 1")
}

func TestContextReviewComparesBundledCopy(t *testing.T) {
	srv, _, _, home := contextServer(t)
	path := filepath.Join(home, "skills", "new-task", "SKILL.md")
	putGuidance(t, path, "My custom task creator")
	inventory := contextRequest[projectcontext.Inventory](t, "GET", srv.URL+"/api/context/sources?scope=global", nil, 200)
	v := inventory.Items[1]
	if v.Name != "new-task" || v.BundledRevision == "" || v.ContentRevision == v.BundledRevision || !v.Customized {
		t.Fatal(v)
	}
	uri := srv.URL + "/api/context/skill?source_id=" + url.QueryEscape(v.ID) + "&variant=bundled&content_revision="
	page := contextRequest[projectcontext.SkillPage](t, "GET", uri+v.BundledRevision, nil, 200)
	if !strings.Contains(page.Text, "dynamic_context") || page.Variant != "bundled" {
		t.Fatal(page)
	}
	contextRequest[any](t, "GET", uri+v.ContentRevision, nil, 409)
	readGuidance(t, path, "My custom task creator")
}

func TestContextConcurrentApprovals(t *testing.T) {
	srv, _, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	putGuidance(t, filepath.Join(home, "skills", "db", "SKILL.md"), "global")
	p := policyFor(t, srv.URL, "global", 0)
	edit := projectcontext.PolicyEdit{Scope: p.Scope, ExpectedRevision: p.Revision, Changes: []projectcontext.PolicyChange{{SourceID: "global/skill/db", Action: "require"}}}
	url := srv.URL + "/api/context/policy"
	preview := contextRequest[projectcontext.PolicyPreview](t, "POST", url+"/preview", edit, 200)
	edit.PreviewID = preview.PreviewID
	// A narrower change after a global preview can change its impact even
	// when the policy at the edited scope is still at the expected revision.
	putGuidance(t, filepath.Join(f.Directory(pid), "skills", "db", "SKILL.md"), "override")
	contextRequest[any](t, "PUT", url, edit, 409)
	edit.PreviewID = ""
	preview = contextRequest[projectcontext.PolicyPreview](t, "POST", url+"/preview", edit, 200)
	edit.PreviewID = preview.PreviewID
	body, err := json.Marshal(edit)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	status := make(chan int, 2)
	for range 2 {
		go func() {
			<-start
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, url, strings.NewReader(string(body)))
			if err != nil {
				t.Error(err)
				status <- 0
				return
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Error(err)
				status <- 0
				return
			}
			resp.Body.Close()
			status <- resp.StatusCode
		}()
	}
	close(start)
	a, b := <-status, <-status
	if min(a, b) != 200 || max(a, b) != 409 {
		t.Fatalf("concurrent saves got %d,%d", a, b)
	}
	if v := contextRule(t, policyFor(t, srv.URL, "project", pid), "project", "db"); !v.Locked || v.Inclusion != "always" {
		t.Fatal(v)
	}
}

func TestDynamicContextBackgroundCreation(t *testing.T) {
	enable := func(t *testing.T, url, home string, id int64) {
		t.Helper()
		putGuidance(t, filepath.Join(home, "skills", "optional", "SKILL.md"), "a specialist")
		on := true
		changePolicy(t, url, policyFor(t, url, "project", id), &on)
	}
	check := func(t *testing.T, url string, id int64, route string) {
		t.Helper()
		view := contextRequest[projectcontext.TaskView](t, "GET", fmt.Sprintf("%s/api/tasks/%d/context", url, id), nil, 200)
		if d := view.Decision; d == nil || d.Reason != "automatic" || d.Route != route || d.Mode != "dynamic" || d.OptionCount != 1 || d.SelectedCount != 0 || d.InitialProvisioning != "ready" || len(view.Entries) != 2 {
			t.Fatalf("background selection %s: %+v", route, view)
		}
	}
	t.Run("issue", func(t *testing.T) {
		srv, db, _, home := contextServer(t)
		pid := createProject(t, srv, gitRepoWithCommit(t))
		if _, err := db.Exec("UPDATE projects SET github_repo='owner/repo' WHERE id=?", pid); err != nil {
			t.Fatal(err)
		}
		enable(t, srv.URL, home, pid)
		old := viewIssue
		t.Cleanup(func() { viewIssue = old })
		viewIssue = func(_ context.Context, _, _ string, n int) (github.Issue, error) {
			return github.Issue{Number: n, Title: "Fix issue", URL: "https://github.com/owner/repo/issues/42", State: "open"}, nil
		}
		result := contextRequest[issueImportResult](t, "POST", fmt.Sprintf("%s/api/projects/%d/issues/42/import", srv.URL, pid), nil, 201)
		check(t, srv.URL, result.Task.ID, "issue")
	})
	t.Run("pull request", func(t *testing.T) {
		srv, db, f, home := contextServer(t)
		repo, head := makePRRepo(t, 5)
		pid := insertProject(t, db, "sample", repo, "owner/name")
		enable(t, srv.URL, home, pid)
		mux := newPRReviewEnv(t, db, t.TempDir(), f)
		stubViewPR(t, func(context.Context, string, int) (github.PRDetail, error) {
			return github.PRDetail{Number: 5, Title: "Fix", HeadRefName: "feature", HeadRefOid: head, BaseRefName: "trunk", BaseRefOid: "deadbeef"}, nil
		})
		rec := prPost(t, mux, fmt.Sprintf("/api/projects/%d/pull-requests/5/review", pid))
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		check(t, srv.URL, decodeReview(t, rec).Task.ID, "pull_request")
	})
	t.Run("session import", func(t *testing.T) {
		e := newImportEnv(t, "claude")
		repo := gitRepoWithCommit(t)
		pid := createProject(t, e.srv, repo)
		enable(t, e.srv.URL, e.home, pid)
		s, _ := e.history(t, "claude", repo)
		task := e.apply(t, importRequest{Sessions: []selectedSession{s}}).Tasks[0]
		check(t, e.srv.URL, task.TaskID, "session_import")
	})
}
