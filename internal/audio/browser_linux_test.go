package audio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"kamacu/internal/ws"
)

// Run against the built UI, real WebSocket handler and isolated Linux audio
// backend. The only test endpoints start the two synthetic agents' devices,
// measure their levels and simulate a server-side connection failure.
func TestBrowserAudio(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("set KAMACU_BROWSER_TEST=1 and KAMACU_AUDIO_TEST=1 after building web")
	}
	env := os.Environ()
	dir, h, manager, ids, agents := audioFixture(t, false)
	s := &Service{host: h}
	defer s.Close()
	mux := http.NewServeMux()
	s.Register(mux)
	mux.Handle("GET /api/sessions/{id}/ws", ws.NewHandler(manager, nil, false, nil))
	mux.HandleFunc("POST /test/open", func(w http.ResponseWriter, r *http.Request) {
		for _, agent := range agents {
			if err := agent.WriteInput([]byte("go\r")); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /test/drop", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if s.owner != nil {
			s.owner()
		}
		s.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /test/levels", func(w http.ResponseWriter, r *http.Request) {
		levels := []int{}
		for _, i := range []string{"1", "2"} {
			data, err := os.ReadFile(filepath.Join(dir, i, "input"))
			if err != nil || len(data) < 5*frameBytes {
				levels = append(levels, -1)
				continue
			}
			levels = append(levels, peak(data[len(data)-5*frameBytes:]))
		}
		_ = json.NewEncoder(w).Encode(levels)
	})
	dist := "../../web/dist"
	mux.Handle("/assets/", http.FileServer(http.Dir(dist)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(dist, "index.html"))
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../scripts/audio-browser-check.cjs", srv.URL, dir, ids[0], ids[1])
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}
