package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.Current != "dev" || status.Release != nil {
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
