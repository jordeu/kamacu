package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/artifact"
	"kamacu/internal/inbox"
	"kamacu/internal/session"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
	"kamacu/internal/ws"
)

// The TV exercises the same frontend hub as a regular browser. Both
// agent terminals on this disposable board are local text sinks.
func tvBrowserFixture(t *testing.T) (*httptest.Server, string, string, string) {
	t.Helper()
	root := t.TempDir()
	repo := gitRepoWithCommit(t)
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("hello\nFull screen TV diff\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db := newPRTestDB(t)
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path,icon_letters,icon_color) VALUES(1,'Kamacu TV',?, 'KT', '#c14b25')", repo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE global_task SET root_path=?", root); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO tasks(id,project_id,title,position,description,worktree_path) VALUES(1,1,'Navigate with the remote',0,'Test the directional pad on Google TV.',?)", repo); err != nil {
		t.Fatal(err)
	}
	svc, err := artifact.New(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	publish := func(taskID int64, title, html string) string {
		t.Helper()
		upload, err := svc.Begin(t.Context(), taskID, "", title, "index.html", int64(len(html)))
		if err != nil {
			t.Fatal(err)
		}
		if err = svc.Receive(t.Context(), upload.ID, upload.Token, strings.NewReader(html)); err != nil {
			t.Fatal(err)
		}
		item, err := svc.Finalize(t.Context(), taskID, upload.ID)
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	publish(1, "Nightly report", `<!doctype html>
		<style>body{margin:0;background:#112235;color:white;font:24px sans-serif}
		main{height:150vh;padding:48px}strong{color:#7feabc}</style>
		<main><h1>Nightly report</h1><strong>12 of 12 checks passed</strong></main><footer>End of report</footer>`)
	preview := publish(0, "TV preview", `<!doctype html>
		<style>body{margin:0}img{display:block;width:100vw;height:100vh;object-fit:contain}
		h1{position:absolute;left:2em;top:1em;font-family:sans-serif;color:white}</style>
		<h1>TV preview</h1>
		<img alt="Sunset" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 160 90'%3E%3Crect width='160' height='90' fill='%2341528d'/%3E%3Ccircle cx='104' cy='46' r='20' fill='%23ffcb82'/%3E%3Cpath d='M0 70L56 32L110 70L160 44V90H0Z' fill='%23172d42'/%3E%3C/svg%3E">`)

	sink := filepath.Join(root, "sink")
	if err = os.WriteFile(sink, []byte("#!/bin/sh\nstty -echo\nprintf '\\033[?2004hTest agent session\\r\\n❯ '\nexec cat > received\n"), 0700); err != nil {
		t.Fatal(err)
	}
	mgr := session.NewManager()
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: sink})
	pad, err := mgr.Spawn(session.SpawnOpts{Cwd: root, Kind: session.KindAgent, AgentEngine: "claude", Global: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pad.Stop() })
	taskDir := t.TempDir()
	taskAgent, err := mgr.Spawn(session.SpawnOpts{Cwd: taskDir, Kind: session.KindAgent, AgentEngine: "claude", TaskID: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		taskAgent.Stop()
		if got, err := os.ReadFile(filepath.Join(taskDir, "received")); err != nil || len(got) != 0 {
			t.Errorf("unexpected input in the task terminal: %q, %v", got, err)
		}
	})
	api := http.NewServeMux()
	wt := worktree.NewService(t.TempDir())
	Routes(api, db, wt, mgr, tmux.Client{})
	DiffRoutes(api, db, wt, mgr)
	AgentRoutes(api, mgr, db)
	ActivityRoutes(api, db, nil)
	GlobalRoutes(api, db, mgr, tmux.Client{})
	SessionRoutes(api, mgr, db, tmux.Client{})
	MonitorRoutes(api, db, sampleMonitor{})
	ArtifactRoutes(api, svc, "test")
	messages := inbox.New(db, func(string) inbox.Session { return inbox.Session{} })
	t.Cleanup(messages.Close)
	InboxRoutes(api, messages, "test")
	mux := http.NewServeMux()
	FrontendRoutes(mux, db, mgr, "test", nil)
	mux.Handle("GET /api/sessions/{id}/ws", ws.NewHandler(mgr, nil, false, nil))
	// Browsing Import in this test must never scan actual user sessions.
	mux.HandleFunc("GET /api/session-import", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"agents": []string{}, "projects": []string{}})
	})
	for _, path := range []string{"workspaces", "projects", "projects/1", "projects/1/tasks", "tasks", "agents", "agents/status", "inbox", "inbox/", "activity", "setup",
		"tasks/1", "tasks/1/diff", "tasks/1/diff/content", "tasks/0/artifacts", "tasks/1/artifacts", "artifact-content/", "global", "sessions", "monitor", "settings"} {
		mux.Handle("GET /api/"+path, api)
	}
	mux.HandleFunc("/api/", http.NotFound)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../../web/dist/index.html")
	})
	srv := httptest.NewServer(BrowserOriginGuard(mux, nil, nil))
	t.Cleanup(srv.Close)
	return srv, pad.Info().ID, preview, filepath.Join(root, "received")
}

func TestTVBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	srv, agent, preview, received := tvBrowserFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../scripts/tv-browser-check.cjs", srv.URL, agent, preview, received)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("TV browser acceptance: %v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
}
