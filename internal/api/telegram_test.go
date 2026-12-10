package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"kamacu/internal/store"
	"kamacu/internal/telegram"
)

func TestTelegramSettingsRoutes(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	svc := telegram.New(t.Context(), db, nil, nil, filepath.Join(dir, "token"))
	TelegramRoutes(mux, svc)
	handler := BrowserOriginGuard(mux, nil, nil)
	call := func(method, origin, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/telegram", strings.NewReader(body))
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	w := call("GET", "http://localhost", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("PUT", "http://localhost", `{"action":"enable","token":"invalid-secret"}`)
	if w.Code != 400 || strings.Contains(w.Body.String(), "invalid-secret") {
		t.Fatal("invalid credential handling")
	}
	w = call("PUT", "https://elsewhere.example", `{"action":"disconnect"}`)
	if w.Code != http.StatusForbidden {
		t.Fatal("cross-origin configuration accepted")
	}
}
