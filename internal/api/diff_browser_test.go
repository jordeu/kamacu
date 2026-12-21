package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/ide"
	"kamacu/internal/session"
)

// Opt-in browser test against Git, the actual diff endpoints and an isolated
// PTY. The Playwright script edits only this disposable task's worktree.
func TestDiffReviewBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	srv, _, mgr := newDiffServer(t)
	repo := gitRepoWithCommit(t)
	const original = `import { download } from "./network";
import { tileCache } from "./storage";

export const ttl = 60;
export const maxSize = 256;

export function tileKey(id: string) {
  return "tiles/" + id.trim();
}

export async function openTile(id: string) {
  const key = tileKey(id);
  return download(key, false);
}

export function forget(id: string) {
  tileCache.remove(tileKey(id));
}

export const hasTile = (id: string) => tileCache.has(tileKey(id));
`
	putGuidance(t, filepath.Join(repo, "src/cache.ts"), original)
	gitIn(t, repo, "add", "src/cache.ts")
	gitIn(t, repo, "commit", "-m", "Add tile cache")
	pid := createProject(t, srv, repo)
	task := createTask(t, srv, pid, "Cache map tiles offline")
	id := taskID(t, task)
	wt := task["worktree_path"].(string)
	// Simulate a published task branch without ever fetching or pushing.
	gitC(t, wt, "remote", "add", "upstream", "git@github.com:maps/offline.git")
	gitC(t, wt, "update-ref", "refs/remotes/upstream/"+gitC(t, wt, "branch", "--show-current"), "HEAD")
	putGuidance(t, filepath.Join(wt, "src/cache.ts"), strings.Replace(original,
		"  return download(key, false);",
		"  return download(key, true);\n", 1))
	for path, content := range map[string]string{
		"src/cache.test.ts":            "it('opens offline', async () => {\n  expect(await openTile(id)).toEqual(tile);\n});\n",
		"internal/cache.go":            "package maps\nfunc cacheKey(id string) string { return id }\n",
		"internal/cache_test.go":       "package maps\nfunc TestCacheKey(t *testing.T) {}\n",
		"docs/offline.md":              "# Offline maps\n\nRead your saved maps offline.\n",
		"config/tiles.yaml":            "cache: true\n",
		"config/android.xml":           "<cache limit=\"256\"/>\n",
		"config/desktop.toml":          "[tiles]\noffline = true\n",
		".github/workflows/checks.yml": "name: test\n",
		"map.png":                      "x\x00y",
		"src/generated.ts":             strings.Repeat("// generated\n", 10000) + "export const lastTile = true;\n",
	} {
		putGuidance(t, filepath.Join(wt, path), content)
	}

	s, err := mgr.Spawn(session.SpawnOpts{TaskID: id, Kind: session.KindAgent, AgentEngine: "custom", Cwd: t.TempDir(),
		AgentArgs: []string{"sh", "-c", "stty -echo; printf '❯ '; exec cat > received"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	deadline := time.Now().Add(4 * time.Second)
	for !strings.Contains(s.Observation().Screen, "❯") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	s.SetMonitorStatus(session.MonitorStatus{State: "idle", ObservedAt: time.Now()})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, []session.Info{s.Info()}) })
	mux.Handle("/api/", srv.Config.Handler)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	ui := httptest.NewServer(mux)
	defer ui.Close()
	cmd := exec.Command("node", "../../scripts/diff-review-browser-check.cjs", fmt.Sprintf("%s/projects/%d/tasks/%d", ui.URL, pid, id), wt, task["branch"].(string), gitC(t, wt, "rev-parse", "HEAD"))
	cmd.Env = os.Environ()
	// Exercise the real automatic desktop route with a recorder. Never
	// open an application on the machine running the browser test.
	bin := t.TempDir()
	launcher := filepath.Join(bin, "code")
	log := filepath.Join(bin, "opened")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$IDE_TEST_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IDE_TEST_LOG", log)
	t.Setenv("DISPLAY", ":test")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("VISUAL", "code")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if apps := ide.Detect(); len(apps) == 0 || apps[0].Launcher != launcher {
		t.Fatal("expected the test launcher to be selected")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s.Observation().Input != 1 {
		t.Fatalf("want exactly one prompt, got %d", s.Observation().Input)
	}
	if got, err := os.ReadFile(log); err != nil || string(got) != wt+"\n" {
		t.Fatalf("opened %q (%v), want just the task worktree %q", got, err, wt)
	}
}
