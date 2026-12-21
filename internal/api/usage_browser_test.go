package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"kamacu/internal/quota"
)

// Exercise the built UI against disposable workspaces and local-only quota APIs.
func TestUsagePanelsBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	srv, db, _ := newTestServer(t)
	_, err := db.Exec(`
		INSERT INTO workspaces(id,name,usage_panels) VALUES (2,'Design','[]');
		INSERT INTO projects(id,name,repo_path,workspace_id,agent_id)
		 VALUES (1,'Atlas','/tmp/atlas',1,(SELECT id FROM agents WHERE engine='codex')),
		        (2,'Sketch','/tmp/sketch',2,1);
		INSERT INTO tasks(id,project_id,title,position,agent_id)
		 VALUES (1,1,'Review project scope',1,1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_GENAI_USE_GCA", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-project")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			w.Write([]byte(`{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":22,"limit_window_seconds":18000,"reset_after_seconds":7200},"secondary_window":{"used_percent":80,"limit_window_seconds":604800}},"credits":{"balance":"17.25","has_credits":true}}`))
		case "/v1internal:retrieveUserQuota":
			w.Write([]byte(`{"buckets":[{"modelId":"gemini-2.5-flash","remainingFraction":0.65,"remainingAmount":"65"},{"modelId":"gemini-2.5-pro","remainingFraction":0.1}]}`))
		default:
			t.Error("unexpected quota endpoint")
		}
	}))
	defer upstream.Close()
	file := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(file, []byte(`{"tokens":{"access_token":"fake-codex"},"access_token":"fake-google"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := quota.Config{BaseURL: upstream.URL, CredentialsPath: file, UserAgent: "test"}
	mux := http.NewServeMux()
	UsageRoutes(mux, quota.New(map[string]quota.Config{quota.Claude: cfg, quota.OpenAI: cfg, quota.Gemini: cfg}))
	mux.Handle("/api/", srv.Config.Handler)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	ui := httptest.NewServer(BrowserOriginGuard(mux, nil, nil))
	defer ui.Close()
	cmd := exec.CommandContext(t.Context(), "node", "../../scripts/usage-panels-browser-check.cjs", ui.URL)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser acceptance: %v\n%s", err, output)
	}
}
