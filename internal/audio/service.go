// Package audio connects one browser or companion to the host's agent audio devices.
// Audio never travels through a terminal, its replay buffer, or the database.
package audio

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"kamacu/internal/session"
)

const (
	rate       = 48000
	frameTime  = 20 * time.Millisecond
	frameBytes = rate * 2 / 50 // 20 ms, mono signed 16-bit little endian
	heartbeat  = 2 * time.Second
	timeout    = 9 * time.Second
)

type capabilities struct {
	Available bool   `json:"available"`
	Busy      bool   `json:"busy"`
	Reason    string `json:"reason,omitempty"`
	Existing  int    `json:"existing,omitempty"` // agents started before audio support
	CanAdopt  bool   `json:"canAdopt,omitempty"`
}

type state struct {
	Type      string   `json:"type"`
	Listening []string `json:"listening,omitempty"`
	Playing   []string `json:"playing,omitempty"`
	Warning   string   `json:"warning,omitempty"`
}

// Only the audio pump owns device descriptors. A new exchange on every
// connection prevents frames from an old tab reaching the next one.
type exchange struct {
	mic, speaker chan []byte
	states       chan state
	failed       <-chan struct{}
	release      func()
}

func newExchange() *exchange {
	return &exchange{mic: make(chan []byte, 5), speaker: make(chan []byte, 3), states: make(chan state, 1)}
}

// Keep the latest frames when either the network or the device stalls.
func latest[T any](ch chan T, v T) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- v:
	default:
	}
}

type backend interface {
	alsaConfig() string
	status() capabilities
	watch()
	connect(context.Context, bool) (*exchange, error)
	close()
}

type Service struct {
	host        backend
	origins     []string
	unavailable string
	mu          sync.Mutex
	owner       context.CancelFunc
	voiceID     string
	routes      state
	closed      bool
	clients     sync.WaitGroup
}

// VoiceRoute pins an assistant action to the same live audio connection.
// The first state, including an empty one, comes from the device graph.
func (s *Service) VoiceRoute(connection, id string) (listening, playing, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || connection == "" || s.voiceID != connection || s.routes.Type != "state" || s.routes.Warning != "" {
		return false, false, false
	}
	return slices.Contains(s.routes.Listening, id), slices.Contains(s.routes.Playing, id), true
}

func New(m *session.Manager, origins []string) *Service {
	host, reason := newBackend(m)
	return &Service{host: host, unavailable: reason, origins: origins}
}

// ALSAConfig is private to new agents. Initially it includes the system
// defaults. A call helper can pick up the route later without restarting.
func (s *Service) ALSAConfig() string {
	if s.host == nil {
		return ""
	}
	return s.host.alsaConfig()
}

func (s *Service) Register(mux *http.ServeMux) {
	if s.host != nil {
		s.host.watch()
	}
	mux.HandleFunc("GET /api/audio", s.status)
	mux.HandleFunc("GET /api/audio/ws", s.serve)
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	if s.owner != nil {
		s.owner()
	}
	s.mu.Unlock()
	s.clients.Wait()
	if s.host != nil {
		s.host.close()
	}
}

func (s *Service) status(w http.ResponseWriter, _ *http.Request) {
	c := capabilities{Reason: s.unavailable}
	if s.host != nil {
		c = s.host.status()
	}
	s.mu.Lock()
	c.Busy = s.owner != nil
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(c)
}

// Require a browser origin, even on deployments allowing remote terminals.
// The trusted proxy authenticates remote clients. websocket.Accept checks
// the host against the same patterns as the terminal WebSocket.
func secureOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	return u.Scheme == "https" || (u.Scheme == "http" && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()))
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	if !secureOrigin(r.Header.Get("Origin")) {
		http.Error(w, "Audio needs HTTPS or localhost", http.StatusForbidden)
		return
	}
	if s.host == nil {
		http.Error(w, s.unavailable, http.StatusServiceUnavailable)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.origins})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(frameBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	s.mu.Lock()
	if s.owner != nil || s.closed {
		s.mu.Unlock()
		_ = c.Close(websocket.StatusPolicyViolation, "Another tab or device is sharing audio.")
		return
	}
	s.owner = cancel
	s.clients.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.owner = nil
		s.voiceID, s.routes = "", state{}
		s.mu.Unlock()
		s.clients.Done()
	}()
	start, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	var hello struct {
		Type            string `json:"type"`
		IncludeExisting bool   `json:"includeExisting"`
		VoiceControl    bool   `json:"voiceControl"`
	}
	kind, data, err := c.Read(start)
	if err != nil || kind != websocket.MessageText || len(data) > 256 || json.Unmarshal(data, &hello) != nil || hello.Type != "start" {
		_ = c.Close(websocket.StatusPolicyViolation, "Expected an audio start request.")
		return
	}
	x, err := s.host.connect(start, hello.IncludeExisting)
	if err != nil {
		// Keep paths and subprocess diagnostics out of browser errors.
		var public setupError
		if !errors.As(err, &public) {
			public = "Could not start the private audio devices. Check PipeWire and WirePlumber."
		}
		_ = c.Close(websocket.StatusInternalError, string(public))
		return
	}
	stop()
	defer x.release()
	go readMic(ctx, c, x, cancel)
	ready := map[string]string{"type": "ready"}
	if hello.VoiceControl {
		ready["voiceControl"] = uuid.NewString()
		s.mu.Lock()
		s.voiceID = ready["voiceControl"]
		s.mu.Unlock()
	}
	msg, _ := json.Marshal(ready)
	if !send(ctx, c, websocket.MessageText, msg) {
		return
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-x.failed:
			_ = c.Close(websocket.StatusInternalError, "The audio devices disconnected. Share again to reconnect.")
			return
		case <-tick.C:
			if !send(ctx, c, websocket.MessageText, []byte(`{"type":"heartbeat"}`)) {
				return
			}
		case status := <-x.states:
			status.Type = "state"
			s.mu.Lock()
			s.routes = status
			s.mu.Unlock()
			msg, _ := json.Marshal(status)
			if !send(ctx, c, websocket.MessageText, msg) {
				return
			}
		case samples := <-x.speaker:
			if !send(ctx, c, websocket.MessageBinary, samples) {
				return
			}
		}
	}
}

// Only allow fixed-size audio or a heartbeat. Nothing received here can
// choose a session ID, executable, device name, or file path.
func readMic(ctx context.Context, c *websocket.Conn, x *exchange, cancel context.CancelFunc) {
	defer cancel()
	for {
		read, stop := context.WithTimeout(ctx, timeout)
		kind, data, err := c.Read(read)
		stop()
		if err != nil {
			return
		}
		switch {
		case kind == websocket.MessageText && string(data) == "ping":
		case kind == websocket.MessageBinary && len(data) == frameBytes:
			latest(x.mic, data)
		default:
			return
		}
	}
}

func send(ctx context.Context, c *websocket.Conn, kind websocket.MessageType, data []byte) bool {
	write, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	return c.Write(write, kind, data) == nil
}

type setupError string

func (e setupError) Error() string { return string(e) }
