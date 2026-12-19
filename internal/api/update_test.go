package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kamacu/internal/update"
)

func TestUpdateRoutes(t *testing.T) {
	mux := http.NewServeMux()
	UpdateRoutes(t.Context(), mux, update.New("dev", nil))
	handler := BrowserOriginGuard(mux, nil, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/update", nil))
	var status update.Status
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.Current != "dev" || status.Release != nil ||
		status.AutomaticChecks || !strings.Contains(status.DisabledReason, "development") ||
		strings.Contains(rec.Body.String(), "last_checked_at") {
		t.Fatalf("invalid update status: %v %s", rec.Header(), rec.Body.String())
	}
	for _, tc := range []struct {
		body, origin, contentType string
		want                      int
	}{
		{`{"version":"2.0.0"}`, "https://untrusted.invalid", "application/json", http.StatusForbidden},
		{`{"version":"2.0.0"}`, "", "text/plain", http.StatusUnsupportedMediaType},
		{`{"version":"2.0.0","url":"https://untrusted.invalid"}`, "", "application/json", http.StatusBadRequest},
		{`{"version":"2.0.0"}{}`, "", "application/json", http.StatusBadRequest},
		{`{"version":"` + strings.Repeat("x", 600) + `"}`, "", "application/json", http.StatusBadRequest},
		{`{}`, "", "application/json", http.StatusBadRequest},
		{`{"version":"2.0.0"}`, "", "application/json; charset=utf-8", http.StatusConflict},
	} {
		req := httptest.NewRequest("POST", "/api/update", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.contentType)
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("POST %s got %d, want %d", tc.body, rec.Code, tc.want)
		}
	}
}

func TestUpdateRefresh(t *testing.T) {
	// A stopped server context makes the lookup fail without contacting GitHub.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	mux := http.NewServeMux()
	UpdateRoutes(ctx, mux, update.New("dev", nil))
	read := func(query string) update.Status {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/update"+query, nil))
		var st update.Status
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Current != "dev" || st.Release != nil {
			t.Fatalf("invalid update status: %v %s", rec.Header(), rec.Body.String())
		}
		return st
	}
	if st := read("?refresh=0"); st.Stage != "idle" || !st.LastCheckedAt.IsZero() {
		t.Fatalf("ordinary status started a check: %+v", st)
	}
	if st := read("?refresh=1"); st.Stage != "checking" {
		t.Fatalf("manual check: %+v", st)
	}
	deadline := time.Now().Add(5 * time.Second)
	st := read("")
	for st.Stage == "checking" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		st = read("")
	}
	if st.Stage != "idle" || st.CheckError == "" || st.LastCheckedAt.IsZero() || st.Error != "" {
		t.Fatalf("missing check failure: %+v", st)
	}
}
