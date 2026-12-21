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

const codexUsage = `{
  "plan_type":"plus",
  "email":"private@example.invalid",
  "rate_limit":{
    "primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1800000000},
    "secondary_window":{"used_percent":83.5,"limit_window_seconds":604800,"reset_after_seconds":7200}
  },
  "credits":{"has_credits":true,"unlimited":false,"balance":"12.50"}
}`

func TestNormalizeOpenAI(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err := normalizeOpenAI([]byte(codexUsage), now)
	if err != nil || len(got.Windows) != 2 || got.Plan != "plus" || got.ExtraUsage != nil {
		t.Fatal(got, err)
	}
	first, second := got.Windows[0], got.Windows[1]
	if first.Key != "five_hour" || first.Label != "5h" || first.Utilization != 0 ||
		first.ResetsAt == nil || *first.ResetsAt != time.Unix(1800000000, 0).UTC().Format(time.RFC3339) {
		t.Fatal(first)
	}
	if second.Key != "seven_day" || second.Label != "7d" || second.Utilization != 83.5 ||
		second.ResetsAt == nil || *second.ResetsAt != "2026-12-01T02:00:00Z" {
		t.Fatal(second)
	}
	if c := got.Credits; c == nil || c.Balance == nil || *c.Balance != 12.5 || !c.HasCredits || c.Unlimited {
		t.Fatalf("incorrect credits: %+v", c)
	}

	weekly := `{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":100},"secondary_window":null},"credits":null}`
	got, err = normalizeOpenAI([]byte(weekly), now)
	if err != nil || len(got.Windows) != 1 || got.Windows[0].Label != "7d" || got.Windows[0].ResetsAt != nil || got.Credits != nil {
		t.Fatal(got, err)
	}
	for _, body := range []string{"bad", "null", "{}", `{"rate_limit":{"primary_window":{"reset_at":123}}}`} {
		if _, err := normalizeOpenAI([]byte(body), now); err == nil {
			t.Fatalf("accepted malformed or empty usage %q", body)
		}
	}
}

func TestCodexCredits(t *testing.T) {
	for _, raw := range []string{`{"balance":0}`, `{"balance":"0.00"}`} {
		c := normalizeCredits([]byte(raw))
		if c == nil || c.Balance == nil || *c.Balance != 0 {
			t.Fatalf("zero balance lost: %+v", c)
		}
	}
	for _, raw := range []string{`{}`, `null`, `{"balance":"bad"}`, `{"balance":null}`} {
		if got := normalizeCredits([]byte(raw)); got != nil {
			t.Fatalf("fabricated a balance: %+v", got)
		}
	}
	got, err := normalizeOpenAI([]byte(`{"credits":{"unlimited":true,"balance":null}}`), time.Now())
	if err != nil || got.Credits == nil || !got.Credits.Unlimited || got.Credits.Balance != nil || got.Windows != nil {
		t.Fatal(got, err)
	}
}

func TestCodexAccountAndCredentialRotation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "auth.json")
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := hits.Add(1)
		if r.Method != "GET" || r.URL.Path != "/backend-api/wham/usage" || r.Header.Get("Authorization") != "Bearer local-test" {
			t.Error("wrong request or credential")
		}
		if count == 1 {
			if r.Header.Get("ChatGPT-Account-Id") != "test-account" {
				t.Error("account header missing")
			}
			serve200(codexUsage)(w, r)
			return
		}
		w.WriteHeader(401)
	}))
	defer srv.Close()
	s := newOpenAI(Config{BaseURL: srv.URL})
	advance := fakeClock(s)
	for _, raw := range []string{"bad", `{"OPENAI_API_KEY":"unused"}`, `{"auth_mode":"apikey","tokens":{"access_token":"unused"}}`} {
		write(raw)
		if got := s.Get(t.Context(), false); got.State != "no_credentials" || hits.Load() != 0 {
			t.Fatal(got)
		}
	}
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"local-test","refresh_token":"unused","account_id":"test-account"}}`
	write(auth)
	got := s.Get(t.Context(), false)
	if got.State != "ok" || got.Plan != "plus" || len(got.Windows) != 2 {
		t.Fatal(got)
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), "private@") || strings.Contains(string(encoded), "local-test") || strings.Contains(string(encoded), "test-account") {
		t.Fatal("account or credential material in result")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != auth {
		t.Fatal("changed the CLI login")
	}
	write(strings.ReplaceAll(auth, "test-account", "another-account"))
	advance(11 * time.Second)
	got = s.Get(t.Context(), false)
	if got.State != "auth_expired" || got.Plan != "" || got.Credits != nil || got.Windows != nil || got.Stale || hits.Load() != 2 {
		t.Fatalf("previous account cached: %+v", got)
	}
}
