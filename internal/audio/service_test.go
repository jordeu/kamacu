package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakeHost struct {
	opened   chan *exchange
	closed   chan struct{}
	released chan struct{}
	failed   chan struct{}
}

func (h *fakeHost) watch()               {}
func (h *fakeHost) close()               { close(h.closed) }
func (h *fakeHost) alsaConfig() string   { return "" }
func (h *fakeHost) status() capabilities { return capabilities{Available: true} }
func (h *fakeHost) connect(_ context.Context, adopt bool) (*exchange, error) {
	if adopt {
		return nil, setupError("Migration failed.")
	}
	x := newExchange()
	x.failed = h.failed
	x.release = func() { h.released <- struct{}{} }
	h.opened <- x
	return x, nil
}

func socketFixture(t *testing.T, origins ...string) (*Service, *fakeHost, string) {
	t.Helper()
	h := &fakeHost{opened: make(chan *exchange, 2), closed: make(chan struct{}), released: make(chan struct{}, 2), failed: make(chan struct{})}
	s := &Service{host: h, origins: origins}
	mux := http.NewServeMux()
	s.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-h.closed:
		default:
			s.Close()
		}
	})
	return s, h, server.URL
}

func TestAudioTrustedProxy(t *testing.T) {
	_, _, server := socketFixture(t, "private.example", "private.example:*")
	for _, origin := range []string{"https://private.example", "https://private.example:8443"} {
		c, _, err := dial(t, server, origin)
		if err != nil {
			t.Errorf("trusted origin %s rejected: %v", origin, err)
			continue
		}
		c.CloseNow()
	}
	for _, origin := range []string{"http://private.example", "https://private.example.other"} {
		if _, r, err := dial(t, server, origin); err == nil || r == nil || r.StatusCode != http.StatusForbidden {
			t.Errorf("accepted origin %s", origin)
		}
	}
}

func TestAudioUnavailable(t *testing.T) {
	s := &Service{unavailable: "Missing audio support."}
	defer s.Close()
	mux := http.NewServeMux()
	s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/audio", nil))
	var status capabilities
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.Available || status.Reason != s.unavailable || s.ALSAConfig() != "" {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/audio/ws", nil)
	req.Header.Set("Origin", "http://localhost")
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", w.Code)
	}
}

func dial(t *testing.T, server, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	headers := http.Header{}
	if origin != "" {
		headers.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, r, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server, "http")+"/api/audio/ws", &websocket.DialOptions{HTTPHeader: headers})
	if c != nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, r, err
}

func openSocket(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAudioOrigin(t *testing.T) {
	for origin, want := range map[string]bool{
		"https://test.local:123": true, "http://127.0.0.1:8805": true, "http://[::1]": true, "http://localhost:7123": true,
		"http://desktop.lan": false, "https://user@secure.test": false, "http://localhost.evil.test": false,
		"https://test.local/redirect": false, "null": false, "": false, "file:///tmp/index.html": false,
	} {
		if got := secureOrigin(origin); got != want {
			t.Errorf("%s: got %t", origin, got)
		}
	}
	_, host, url := socketFixture(t)
	for _, origin := range []string{"", "https://unrelated.invalid", "http://host.local", "null"} {
		_, resp, err := dial(t, url, origin)
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("accepted origin %q, err=%v", origin, err)
		}
	}
	if len(host.opened) != 0 {
		t.Fatal("device opened before authorization")
	}
}

func TestVoiceControlFollowsAudioOwner(t *testing.T) {
	s, host, url := socketFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := openSocket(t, url)
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"start","voiceControl":true}`)); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	var ready map[string]string
	if err != nil || json.Unmarshal(data, &ready) != nil || ready["voiceControl"] == "" {
		t.Fatal(string(data), err)
	}
	id := ready["voiceControl"]
	x := <-host.opened
	if _, _, ok := s.VoiceRoute(id, "assistant"); ok {
		t.Fatal("voice commands enabled before the first graph state")
	}
	sendState := func(status state) {
		x.states <- status
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sendState(state{Listening: []string{"other"}, Playing: []string{"assistant"}})
	if l, p, ok := s.VoiceRoute(id, "assistant"); !ok || l || !p {
		t.Fatal("assistant confused with another listener")
	}
	if _, _, ok := s.VoiceRoute("old", "assistant"); ok {
		t.Fatal("accepted stale connection")
	}
	sendState(state{Warning: "unknown stream"})
	if _, _, ok := s.VoiceRoute(id, "assistant"); ok {
		t.Fatal("accepted a paused connection")
	}
	sendState(state{})
	if l, p, ok := s.VoiceRoute(id, "assistant"); !ok || l || p {
		t.Fatal("missing empty route")
	}
	c.CloseNow()
	<-host.released
	for deadline := time.Now().Add(time.Second); ; {
		if _, _, ok := s.VoiceRoute(id, "assistant"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disconnected owner retained control")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAudioExchange(t *testing.T) {
	s, host, url := socketFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c := openSocket(t, url)
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"start"}`)); err != nil {
		t.Fatal(err)
	}
	kind, b, err := c.Read(ctx)
	if err != nil || kind != websocket.MessageText || string(b) != `{"type":"ready"}` {
		t.Fatal(kind, string(b), err)
	}
	x := <-host.opened
	second := openSocket(t, url)
	if _, _, err := second.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal(err)
	}
	if len(host.opened) != 0 {
		t.Fatal("second browser opened audio")
	}
	w := httptest.NewRecorder()
	s.status(w, nil)
	var caps capabilities
	if json.Unmarshal(w.Body.Bytes(), &caps) != nil || !caps.Busy || !caps.Available {
		t.Fatal(w.Body.String())
	}
	x.states <- state{Listening: []string{"one"}, Playing: []string{"two"}}
	kind, b, err = c.Read(ctx)
	if err != nil || kind != websocket.MessageText || string(b) != `{"type":"state","listening":["one"],"playing":["two"]}` {
		t.Fatal(string(b), err)
	}
	samples := bytes.Repeat([]byte{74}, frameBytes)
	if err := c.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, samples); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-x.mic:
		if !bytes.Equal(frame, samples) {
			t.Fatal("unexpected capture frame")
		}
	case <-ctx.Done():
		t.Fatal("no microphone data")
	}
	x.speaker <- samples
	kind, b, err = c.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || !bytes.Equal(b, samples) {
		t.Fatal("unexpected playback frame", err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, []byte("short")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-host.released:
	case <-ctx.Done():
		t.Fatal("invalid packet did not release audio")
	}
	if len(x.mic) != 0 {
		t.Fatal("invalid samples forwarded")
	}
}

func TestAudioRejectsBadStart(t *testing.T) {
	for _, test := range []struct {
		start string
		want  websocket.StatusCode
	}{
		{`{"type":"start","includeExisting":true}`, websocket.StatusInternalError},
		{`{"type":"play","sessionId":"any"}`, websocket.StatusPolicyViolation},
		{`junk`, websocket.StatusPolicyViolation},
	} {
		_, h, url := socketFixture(t)
		c := openSocket(t, url)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if err := c.Write(ctx, websocket.MessageText, []byte(test.start)); err != nil {
			t.Fatal(err)
		}
		_, _, err := c.Read(ctx)
		cancel()
		if websocket.CloseStatus(err) != test.want || len(h.opened) != 0 {
			t.Fatal("unexpected start", err)
		}
	}
}

func TestAudioShutdownReleasesOwner(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		s, h, url := socketFixture(t)
		c := openSocket(t, url)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"start"}`)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
		if shutdown {
			s.Close()
		} else {
			close(h.failed)
		}
		if _, _, err := c.Read(ctx); err == nil {
			t.Fatal("link survived device or server loss")
		}
		select {
		case <-h.released:
		case <-ctx.Done():
			t.Fatal("connection not released")
		}
		cancel()
	}
}

func TestBoundedFrames(t *testing.T) {
	queue := make(chan int, 3)
	for i := 1; i <= 100; i++ {
		latest(queue, i)
	}
	if len(queue) != 3 || <-queue != 98 || <-queue != 99 || <-queue != 100 {
		t.Fatal("stale frames kept")
	}
}
