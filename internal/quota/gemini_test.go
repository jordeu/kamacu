package quota

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const geminiUsage = `{"buckets":[
  {"modelId":"gemini-pro","tokenType":"REQUESTS","remainingFraction":0.25,"remainingAmount":"75","resetTime":"2026-12-22T01:00:00+01:00"},
  {"modelId":"gemini-flash","remainingFraction":0,"remainingAmount":0,"resetTime":"bad"},
  {"modelId":"gemini-lite","remainingFraction":1,"remainingAmount":"unavailable"},
  {"modelId":"missing-fraction","remainingAmount":"23"},
  {"modelId":"bad-fraction","remainingFraction":1.5},
  {"modelId":"negative","remainingFraction":-0.1},
  {"remainingFraction":0.5}, null, "noise"
]}`

func TestNormalizeGemini(t *testing.T) {
	got, err := normalizeGemini([]byte(geminiUsage))
	if err != nil || len(got.Windows) != 3 || got.Credits != nil || got.ExtraUsage != nil {
		t.Fatal(got, err)
	}
	flash, lite, pro := got.Windows[0], got.Windows[1], got.Windows[2]
	if flash.Label != "gemini-flash" || flash.Utilization != 100 || flash.Remaining == nil || *flash.Remaining != 0 || flash.ResetsAt != nil {
		t.Fatal(flash)
	}
	if lite.Label != "gemini-lite" || lite.Utilization != 0 || lite.Remaining != nil {
		t.Fatal(lite)
	}
	if pro.Label != "gemini-pro" || pro.Utilization != 75 || pro.Remaining == nil || *pro.Remaining != 75 ||
		pro.ResetsAt == nil || *pro.ResetsAt != "2026-12-22T00:00:00Z" {
		t.Fatal(pro)
	}
	for _, raw := range []string{"bad", "{}", `{"buckets":[]}`, `{"buckets":[{"modelId":"m","remainingFraction":null}]}`} {
		if _, err := normalizeGemini([]byte(raw)); err == nil {
			t.Fatalf("accepted malformed or empty usage %q", raw)
		}
	}
}

func clearGoogleEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"GOOGLE_GENAI_USE_GCA", "GOOGLE_CLOUD_ACCESS_TOKEN", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_PROJECT_ID"} {
		t.Setenv(name, "")
	}
}

func TestGeminiProjectDiscovery(t *testing.T) {
	clearGoogleEnv(t)
	dir := t.TempDir()
	t.Setenv("GEMINI_CLI_HOME", dir)
	path := filepath.Join(dir, ".gemini", "oauth_creds.json")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	auth := `{"access_token":"test-access","expiry_date":4102444800000,"refresh_token":"never-use"}`
	if err := os.WriteFile(path, []byte(auth), 0600); err != nil {
		t.Fatal(err)
	}
	var lookups, polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-access" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong Gemini request headers")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			lookups.Add(1)
			if payload["metadata"] == nil {
				t.Error("missing Code Assist metadata")
			}
			serve200(`{"cloudaicompanionProject":"private-project"}`)(w, r)
		case "/v1internal:retrieveUserQuota":
			want := "private-project"
			if polls.Add(1) == 2 {
				want = "explicit-project"
			}
			if payload["project"] != want || len(payload) != 1 {
				t.Errorf("expected project %q, got %v", want, payload)
			}
			serve200(geminiUsage)(w, r)
		default:
			t.Error("unexpected Gemini endpoint")
		}
	}))
	defer srv.Close()
	s := newGemini(Config{BaseURL: srv.URL})
	advance := fakeClock(s)
	for range 2 {
		got := s.Get(t.Context(), false)
		if got.State != "ok" || got.FetchedAt == nil || len(got.Windows) != 3 {
			t.Fatal(got)
		}
		encoded, err := json.Marshal(got)
		if err != nil || strings.Contains(string(encoded), "test-access") || strings.Contains(string(encoded), "private-project") {
			t.Fatal("credential or project leaked")
		}
	}
	advance(11 * time.Second)
	t.Setenv("GOOGLE_CLOUD_PROJECT_ID", "explicit-project")
	if got := s.Get(t.Context(), false); got.State != "ok" || lookups.Load() != 1 || polls.Load() != 2 {
		t.Fatalf("wrong project or cache reuse: %+v", got)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != auth {
		t.Fatal("changed the CLI login")
	}
}

func TestGeminiUnavailableLogin(t *testing.T) {
	clearGoogleEnv(t)
	var hits atomic.Int64
	srv := httptest.NewServer(countingHandler(&hits, serve200(`{"cloudaicompanionProject":null}`)))
	defer srv.Close()
	for _, tc := range []struct{ file, state string }{
		{"bad", "no_credentials"},
		{`{"refresh_token":"unused"}`, "no_credentials"},
		{`{"access_token":"old","expiry_date":1}`, "auth_expired"},
	} {
		s := newGemini(Config{BaseURL: srv.URL, CredentialsPath: writeCreds(t, tc.file)})
		if got := s.Get(t.Context(), false); got.State != tc.state || hits.Load() != 0 {
			t.Fatal(got)
		}
	}
	t.Setenv("GOOGLE_CLOUD_ACCESS_TOKEN", "explicit")
	s := newGemini(Config{BaseURL: srv.URL, CredentialsPath: filepath.Join(t.TempDir(), "missing")})
	for _, value := range []string{"", "false", "0"} {
		t.Setenv("GOOGLE_GENAI_USE_GCA", value)
		if got := s.Get(t.Context(), false); got.State != "no_credentials" || hits.Load() != 0 {
			t.Fatal("used a Google token without Code Assist enabled")
		}
	}
	t.Setenv("GOOGLE_GENAI_USE_GCA", "true")
	if got := s.Get(t.Context(), false); got.State != "no_credentials" || hits.Load() != 1 {
		t.Fatalf("missing project should require configuration: %+v", got)
	}
}
