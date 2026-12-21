package recent

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, "")
	}
	return home
}

func fixture(t *testing.T, path, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(name, ".sql") {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(string(data)); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeHistories(t *testing.T) {
	home := testHome(t)
	t.Setenv("PI_CODING_AGENT_DIR", "~/custom-pi")
	t.Setenv("CODEX_HOME", filepath.Join(home, "custom-codex"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	claude := filepath.Join(home, "claude/projects/-sample/00000000-0000-4000-8000-000000000001.jsonl")
	codex := filepath.Join(home, "custom-codex/sessions/2026/12/18/rollout-2026-12-18T08-00-00-00000000-0000-4000-8000-000000000002.jsonl")
	pi := filepath.Join(home, "custom-pi/sessions/--sample--/2026-12-18T08-00-00-000Z_00000000-0000-4000-8000-000000000003.jsonl")
	fixture(t, claude, "claude.jsonl")
	fixture(t, codex, "codex.jsonl")
	fixture(t, pi, "pi.jsonl")
	fixture(t, filepath.Join(home, "data/opencode/opencode.db"), "opencode.sql")
	now := time.UnixMilli(1797582292559)
	agy := filepath.Join(home, ".gemini", "antigravity-cli")
	index := filepath.Join(agy, "conversation_summaries.db")
	fixture(t, index, "antigravity.sql")
	db, err := sql.Open("sqlite", index)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const agyID = "00000000-0000-4000-8000-000000000004"
	if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id,title,workspace_uris,last_modified_time)
		VALUES (?,'Inspect the project','["file:///sample"]',?)`, agyID, now.UTC()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(agy, "conversations"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agy, "conversations", agyID+".db"), []byte("native"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{claude, codex, pi} {
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Scan(t.Context(), now.Add(-time.Hour), nil)
	if err != nil || len(r.Sessions) != 5 || len(r.Warnings) != 0 {
		t.Fatalf("Scan = %+v, %v", r, err)
	}
	for _, s := range r.Sessions {
		want := map[string][3]string{
			"claude":      {"Repair the search box", "Search box fix", "topic"},
			"codex":       {"Fix the wizard", "Wizard ready", "topic"},
			"pi":          {"Check the pipeline", "Fixed the build", ""},
			"opencode":    {"Test the database", "Verify session storage", ""},
			"antigravity": {"", "Inspect the project", ""},
		}[s.Engine]
		u := r.Usage[s.Engine]
		if !u.InUse || u.Count != 1 || u.LastUsed == nil || !u.LastUsed.Equal(now) {
			t.Errorf("%s usage %+v", s.Engine, u)
		}
		if s.CWD != "/sample" || s.FirstPrompt != want[0] || s.Summary != want[1] || s.Branch != want[2] || !s.LastActivity.Equal(now) {
			t.Errorf("unexpected %s session %+v", s.Engine, s)
		}
		realPi, _ := filepath.EvalSymlinks(pi)
		if s.Engine == "pi" && s.PiFile != realPi {
			t.Fatalf("Pi missed original location %q", s.PiFile)
		}
	}
	r, err = Scan(t.Context(), now.Add(time.Hour), nil)
	if err != nil || len(r.Sessions) != 0 {
		t.Fatalf("old sessions included %+v %v", r, err)
	}
	for engine, u := range r.Usage {
		if !u.InUse || u.Count != 0 || u.LastUsed == nil || !u.LastUsed.Equal(now) {
			t.Errorf("%s old usage %+v", engine, u)
		}
	}
	// An explicit import can find one older conversation by ID.
	r, err = Scan(t.Context(), time.Time{}, map[Key]bool{{"codex", "00000000-0000-4000-8000-000000000002"}: true})
	if err != nil || len(r.Sessions) != 1 || r.Sessions[0].Engine != "codex" {
		t.Fatalf("lookup = %+v, %v", r, err)
	}
}

func TestScanRejectsInvalidOrNestedTranscripts(t *testing.T) {
	home := testHome(t)
	fixture(t, filepath.Join(home, ".claude/projects/repo/00000000-0000-4000-8000-000000000099.jsonl"), "claude.jsonl")
	fixture(t, filepath.Join(home, ".claude/projects/repo/subagents/00000000-0000-4000-8000-000000000001.jsonl"), "claude.jsonl")
	if err := os.Symlink(filepath.Join(home, ".claude/projects/repo/subagents/00000000-0000-4000-8000-000000000001.jsonl"), filepath.Join(home, ".claude/projects/repo/00000000-0000-4000-8000-000000000001.jsonl")); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(home, ".codex/sessions/rollout-00000000-0000-4000-8000-000000000002.jsonl")
	fixture(t, codex, "codex.jsonl")
	data, _ := os.ReadFile(codex)
	if err := os.WriteFile(codex, []byte(strings.Replace(string(data), `"cli"`, `{"subagent":{"thread_spawn":{}}}`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(t.Context(), time.Time{}, nil)
	if err != nil || len(r.Sessions) != 0 {
		t.Fatalf("invalid transcripts = %+v %v", r, err)
	}
}

func TestTranscriptLongFileAndTruncatedLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.jsonl")
	fixture(t, path, "codex.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(strings.Repeat("x", 4<<20) + "\n" + `{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"Last reply"}}` + "\n" + `{"type":`)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	st, _ := os.Stat(path)
	s, err := readTranscript(Key{"codex", "00000000-0000-4000-8000-000000000002"}, path, st.Size())
	if err != nil || s == nil || s.Summary != "Last reply" {
		t.Fatalf("long file = %+v %v", s, err)
	}
}

func TestResolveCheckout(t *testing.T) {
	root := testHome(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	if _, ok := Resolve(t.Context(), root); ok {
		t.Fatal("non-repo accepted")
	}
	git("init", "-b", "main")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "init", "--allow-empty")
	linked := filepath.Join(t.TempDir(), "other checkout")
	git("worktree", "add", "-b", "topic", linked)
	sub := filepath.Join(linked, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	c, ok := Resolve(t.Context(), sub)
	root, _ = filepath.EvalSymlinks(root)
	linked, _ = filepath.EvalSymlinks(linked)
	if !ok || c.Root != linked || c.Identity() != root || c.Branch != "topic" {
		t.Fatalf("linked checkout = %+v", c)
	}
	git("remote", "add", "origin", "git@github.com:Owner/Name.git")
	c, ok = Resolve(t.Context(), sub)
	if !ok || c.Repo != "Owner/Name" || c.Identity() != "owner/name" {
		t.Fatalf("github = %+v", c)
	}
	git("remote", "set-url", "origin", "https://gitlab.com/other/name.git")
	c, ok = Resolve(t.Context(), sub)
	if !ok || c.Repo != "" || c.Identity() != root {
		t.Fatalf("non-GitHub = %+v", c)
	}
	for _, origin := range []string{"https://user:example@GitHub.com/Owner/Name.git", "ssh://git@github.com/Owner/Name.git/"} {
		if repo := githubOrigin(origin); repo != "Owner/Name" {
			t.Errorf("unexpected GitHub identity %q", repo)
		}
	}
}
