package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const agyUsage = `{
  "status":"SUCCESS","num_turns":0,"email":"private@example.invalid",
  "command":{"name":"usage","data":{"groups":[
    {"name":"Gemini Models","buckets":[
      {"id":"gemini-weekly","window":"weekly","remaining_fraction":0.39,"reset_time":"2026-12-22T01:00:00+01:00"},
      {"id":"gemini-5h","window":"5h","remaining_fraction":0,"reset_time":"bad"},
      {"id":"invalid","window":"5h","remaining_fraction":2},
      {"id":"missing","window":"weekly"}
    ]},
    {"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.5}]}
  ]}}
}`

func TestNormalizeAntigravity(t *testing.T) {
	got, err := normalizeAntigravity([]byte(agyUsage))
	if err != nil || len(got.Windows) != 2 {
		t.Fatal(got, err)
	}
	first, second := got.Windows[0], got.Windows[1]
	if first.Label != "Gemini 5h" || first.Utilization != 100 || first.ResetsAt != nil ||
		second.Label != "Gemini 7d" || second.Utilization != 61 ||
		second.ResetsAt == nil || *second.ResetsAt != "2026-12-22T00:00:00Z" {
		t.Fatal(got)
	}
	for _, invalid := range []string{
		"bad", "null", "{}", strings.Replace(agyUsage, "SUCCESS", "FAILURE", 1),
		strings.Replace(agyUsage, "Gemini Models", "Other Models", 1),
		strings.Replace(agyUsage, "usage", "other", 1),
	} {
		if _, err := normalizeAntigravity([]byte(invalid)); err == nil {
			t.Fatal("expected invalid or empty usage to fail")
		}
	}
}

func TestGeminiAntigravityCLI(t *testing.T) {
	clearGoogleEnv(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GEMINI_CLI_HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("KAMACU_TEST_SECRET", "private")
	t.Setenv("QUOTA_FIXTURE", agyUsage)
	const cli = `#!/bin/sh
test "$PWD" = "$HOME" && test -z "$KAMACU_TEST_SECRET" || exit 1
echo "$*" >> calls
case "$*" in
  --version) echo "agy version $AGY_TEST_VERSION";;
  "login --status") echo "private account"; exit "$AGY_TEST_STATUS";;
  "usage --json") echo "$QUOTA_FIXTURE";;
  *) exit 2;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	checkCalls := func(want string) {
		t.Helper()
		if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != want {
			t.Fatalf("unexpected CLI calls %s: %v", calls, err)
		}
	}
	s := newGemini(Config{})
	advance := fakeClock(s)
	t.Setenv("AGY_TEST_STATUS", "0")
	t.Setenv("AGY_TEST_VERSION", "1.5.21")
	if got := s.Get(t.Context(), false); got.State != "no_credentials" {
		t.Fatal(got)
	}
	checkCalls("--version\n")
	advance(11 * time.Second)
	t.Setenv("AGY_TEST_VERSION", "1.5.22")
	t.Setenv("AGY_TEST_STATUS", "1")
	if got := s.Get(t.Context(), false); got.State != "no_credentials" {
		t.Fatal(got)
	}
	checkCalls("--version\n--version\nlogin --status\n")
	advance(11 * time.Second)
	t.Setenv("AGY_TEST_STATUS", "0")
	for range 2 {
		got := s.Get(t.Context(), false)
		encoded, err := json.Marshal(got)
		if err != nil || got.State != "ok" || len(got.Windows) != 2 || strings.Contains(string(encoded), "private") {
			t.Fatal("did not return only normalized Gemini windows")
		}
	}
	checkCalls("--version\n--version\nlogin --status\n--version\nlogin --status\nusage --json\n")
	advance(11 * time.Second)
	t.Setenv("AGY_TEST_STATUS", "1")
	if got := s.Get(t.Context(), true); got.State != "no_credentials" || got.Windows != nil || got.Stale {
		t.Fatalf("old quota after logout: %+v", got)
	}
	// Explicit Code Assist configuration must not consult the other CLI.
	t.Setenv("GOOGLE_GENAI_USE_GCA", "true")
	t.Setenv("GOOGLE_CLOUD_ACCESS_TOKEN", "manual")
	c, err := s.read(s.credsPath)
	if err != nil || c.token != "manual" || c.command != "" {
		t.Fatal("explicit login did not take precedence")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runAgy(ctx, filepath.Join(dir, "agy"), "--version"); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestGeminiSourceSelection(t *testing.T) {
	clearGoogleEnv(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("GEMINI_CLI_HOME", dir)
	const cli = `#!/bin/sh
case "$*" in
  --version) echo "1.6.1";;
  "login --status") exit 1;;
  *) exit 2;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	s := newGemini(Config{})
	s.credsPath = writeCreds(t, `{"access_token":"gemini-login"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gemini-login" {
			t.Error("expected Gemini CLI credential")
		}
		if r.URL.Path == "/v1internal:loadCodeAssist" {
			serve200(`{"cloudaicompanionProject":"test"}`)(w, r)
			return
		}
		serve200(geminiUsage)(w, r)
	}))
	defer srv.Close()
	s.baseURL = srv.URL
	if got := s.Get(t.Context(), false); got.State != "ok" || len(got.Windows) != 3 {
		t.Fatalf("signed-out CLI blocked Code Assist: %+v", got)
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test")
	c, err := s.read(s.credsPath)
	if err != nil || c.command != "" || c.scope != "test" {
		t.Fatal("configured Code Assist project should take precedence")
	}
}

func TestGeminiNoAccess(t *testing.T) {
	clearGoogleEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			serve200(`{"ineligibleTiers":[{"reasonMessage":"private"}]}`)(w, r)
		case "/v1internal:retrieveUserQuota":
			http.Error(w, "private subscription error", http.StatusForbidden)
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	for _, project := range []string{"", "test-project"} {
		t.Setenv("GOOGLE_CLOUD_PROJECT", project)
		s := newGemini(Config{BaseURL: srv.URL, CredentialsPath: writeCreds(t, `{"access_token":"token"}`)})
		got := s.Get(t.Context(), false)
		if got.State != "no_access" || got.Stale || got.Windows != nil || got.FetchedAt != nil {
			t.Fatal(got)
		}
	}
}
