package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/api"
	"kamacu/internal/artifact"
	"kamacu/internal/audio"
	"kamacu/internal/inbox"
	"kamacu/internal/presence"
	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
	"kamacu/internal/ws"
)

// Run the actual stdio MCP server, UI, session workers, frontend hub, and
// isolated PipeWire graph. A stand-in CLI accepts one prompt and opens ALSA.
// No account, physical microphone, desktop audio socket or speakers are used.
func TestAssistantBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" || os.Getenv("KAMACU_AUDIO_TEST") != "1" {
		t.Skip("build web and set KAMACU_BROWSER_TEST=1 and KAMACU_AUDIO_TEST=1")
	}
	env := os.Environ()
	dir, err := os.MkdirTemp("", "ka-assistant-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "PIPEWIRE_RUNTIME_DIR"} {
		t.Setenv(key, dir)
	}
	for _, key := range []string{"ALSA_CONFIG_PATH", "PIPEWIRE_REMOTE", "PIPEWIRE_NODE", "PIPEWIRE_PROPS"} {
		t.Setenv(key, "")
	}
	dbPath := filepath.Join(dir, "db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'Project',?)", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO tasks(id,project_id,title,position,worktree_path) VALUES(1,1,'Voice demo',0,?)", dir); err != nil {
		t.Fatal(err)
	}
	folders, err := projectcontext.New(dir, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(folders.Directory(1), "skills", "demo")
	if err := os.MkdirAll(skill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: demo\ndescription: Present a demo\n---\nDemo instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folders.Directory(1), "memory.md"), []byte("Project guidance"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))

	mgr := session.NewManager()
	if err := mgr.EnablePersistence(dbPath); err != nil {
		t.Fatal(err)
	}
	defer mgr.DetachWorkers()
	defer func() {
		for _, info := range mgr.List() {
			if s, ok := mgr.Get(info.ID); ok {
				s.Stop()
			}
		}
	}()
	audioService := audio.New(mgr, nil)
	defer audioService.Close()
	const token = "assistant-test-token"
	cli := filepath.Join(dir, "claude")
	if err := os.WriteFile(cli, []byte(`#!/bin/bash
printf '%s %s\n' "$1" "$2" >> "$HOME/launches"
[[ $3 == --plugin-dir && -f $4/skills/demo/SKILL.md && ! -e $4/skills/new-task ]] || exit 3
[[ $(cat "$KAMACU_PROJECT_CONTEXT/memory/project.md") == "Project guidance" ]] || exit 4
[[ $(cat "$KAMACU_PROJECT_CONTEXT/memory/assistant.md") == "Keep replies short." ]] || exit 5
# A real TUI can wait for a cursor report before displaying a composer.
stty -echo -icanon
printf '\033[6n'
IFS= read -rt 5 -d R report || exit 2
stty icanon
printf '❯ '
IFS= read -r line || exit 1
mkdir -p "$CLAUDE_CONFIG_DIR/projects/demo"
printf 'turn\n' >> "$CLAUDE_CONFIG_DIR/projects/demo/$2.jsonl"
printf '%s\n' "$line" >> "$HOME/startup"
printf '\nAssistant received %s\n' "$line"
arecord -t raw -q -c1 -r48000 -f S16_LE --buffer-time=40000 --period-time=10000 "$HOME/input" &
aplay -t raw -q -c1 -r48000 -f S16_LE --buffer-time=40000 --period-time=10000 "$HOME/tone" &
wait
`), 0700); err != nil {
		t.Fatal(err)
	}
	tone := make([]byte, 48000*2*45)
	for i := 0; i < len(tone)/2; i++ {
		binary.LittleEndian.PutUint16(tone[2*i:], uint16(int16(8000*math.Sin(float64(i)*math.Pi/24))))
	}
	if err := os.WriteFile(filepath.Join(dir, "tone"), tone, 0600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	wt := worktree.NewService(dir)
	tracker := presence.NewTracker()
	api.RoutesWithProjectContext(mux, db, wt, mgr, tmux.Client{}, folders)
	api.AgentRoutes(mux, mgr, db)
	api.SessionRoutes(mux, mgr, db, tmux.Client{}, t.Context())
	api.GlobalRoutes(mux, db, mgr, tmux.Client{})
	api.FrontendRoutes(mux, db, mgr, token, nil)
	api.PresenceRoutes(mux, tracker, token)
	svc := inbox.New(db, inboxSessionLookup(mgr))
	defer svc.Close()
	api.InboxRoutes(mux, svc, token)
	audioService.Register(mux)
	mux.Handle("GET /api/sessions/{id}/ws", ws.NewHandler(mgr, nil, false, tracker))
	art, err := artifact.New(db, filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	api.ArtifactRoutes(mux, art, token)
	mux.HandleFunc("POST /test/publish", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		content := "<!doctype html><h1 style='height:400vh'>Browser demo " + id + "</h1>"
		u, err := art.Begin(r.Context(), 1, id, "Demo", "index.html", int64(len(content)))
		if err == nil {
			err = art.Receive(r.Context(), u.ID, u.Token, strings.NewReader(content))
		}
		var a artifact.Artifact
		if err == nil {
			a, err = art.Finalize(r.Context(), 1, u.ID)
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = json.NewEncoder(w).Encode(a)
	})
	dist := "../../web/dist"
	mux.Handle("/assets/", http.FileServer(http.Dir(dist)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dist, "index.html"))
	})
	srv := httptest.NewServer(api.BrowserOriginGuard(mux, nil, nil))
	defer srv.Close()
	mgr.SetAgentConfig(session.AgentConfig{
		ClaudeBin: cli, ALSAConfig: audioService.ALSAConfig(), BaseURL: srv.URL, Token: token,
		ProjectContext: func(id int64, engine string) (string, error) {
			if id == 0 && engine == "claude" {
				return folders.PrepareAssistant(t.Context(), db)
			}
			return "", nil
		},
	})
	shell, err := mgr.Spawn(session.SpawnOpts{Cwd: dir, TaskID: 1, ProjectID: 1, Kind: session.KindBash})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := mgr.Spawn(session.SpawnOpts{
		Cwd: dir, TaskID: 1, ProjectID: 1, Kind: session.KindAgent,
		AgentEngine: "custom", AgentArgs: []string{"/bin/cat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := svc.Create(t.Context(), inbox.Identity{TaskID: 1, SessionID: agent.Info().ID}, inbox.Create{
		Key: "test", Abstract: "Review demo", Summary: "A voice demo is ready.", Context: "Review the latest preview.",
		Question: "Continue the demo?", Options: []inbox.Option{{ID: "proceed", Label: "Continue demo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binaryPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../scripts/assistant-browser-check.cjs", srv.URL, dir, binaryPath, shell.Info().ID, agent.Info().ID, msg.Question.ID)
	cmd.Env = append(env, "KAMACU_HOOK_BASE="+srv.URL, "KAMACU_HOOK_TOKEN="+token)
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}
