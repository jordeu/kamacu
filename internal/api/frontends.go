package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	"kamacu/internal/session"
)

// Unlike the presence history, this registry contains only connected tabs.
// The ID matches the document's presence beacon, even across WS reconnects.
// Names belong to a browser profile and need not be unique.
type frontendState struct {
	ClientID    string `json:"client_id"`
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	Visible     bool   `json:"visible"`
	Focused     bool   `json:"focused"`
	Audio       string `json:"audio"`
	Route       string `json:"route"`
	View        string `json:"view,omitempty"`
	MessageID   string `json:"message_id,omitempty"`
	WorkspaceID int64  `json:"workspace_id,omitempty"`
	ProjectID   int64  `json:"project_id,omitempty"`
	TaskID      int64  `json:"task_id,omitempty"`
	Tab         string `json:"tab,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Section     string `json:"section,omitempty"`
	Fullscreen  bool   `json:"fullscreen"`
	SidebarOpen *bool  `json:"sidebar_open,omitempty"` // Absent on tabs loaded before sidebar control was added.
	CatchUp     bool   `json:"catch_up"`
	Assistant   bool   `json:"assistant_open"`
	DialogOpen  bool   `json:"dialog_open"`
}

func (s frontendState) valid() bool {
	return uuid.Validate(s.ClientID) == nil && (s.Mode == "navigate" || s.Mode == "interact") &&
		(s.Audio == "sharing" || s.Audio == "muted" || s.Audio == "off") &&
		strings.TrimSpace(s.Name) != "" && utf8.RuneCountInString(s.Name) <= 64 &&
		!strings.ContainsFunc(s.Name, unicode.IsControl) && strings.HasPrefix(s.Route, "/") &&
		!strings.HasPrefix(s.Route, "//") && !strings.ContainsAny(s.Route, "?#") &&
		!strings.ContainsFunc(s.Route, unicode.IsControl) && len(s.Route) <= 256 &&
		len(s.Tab)+len(s.Section)+len(s.SessionID)+len(s.ArtifactID)+len(s.Revision)+len(s.View)+len(s.MessageID) <= 512
}

type frontendControl struct {
	Ref      string   `json:"ref"`
	Role     string   `json:"role"`
	Label    string   `json:"label"`
	Disabled bool     `json:"disabled,omitempty"`
	State    string   `json:"state,omitempty"`
	Options  []string `json:"options,omitempty"`
}

type frontendResult struct {
	frontendState
	Controls   []frontendControl `json:"controls,omitempty"`
	NextOffset int               `json:"next_offset,omitempty"`
}

type frontendMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id,omitempty"`
	Error     string `json:"error,omitempty"`
	frontendResult
}

// Only one command can change or inspect a tab at once. No queues, retries,
// or transfer of a pending command to a new connection.
type frontendPeer struct {
	conn       *websocket.Conn
	done       chan struct{}
	registered time.Time
	// Protected by the registry mutex. Network I/O is always outside it.
	state     frontendState
	requestID string
	reply     chan frontendMessage
}

type frontendHub struct {
	db      *sql.DB
	mgr     *session.Manager
	token   string
	origins []string
	mu      sync.Mutex
	peers   map[string]*frontendPeer
}

func FrontendRoutes(mux *http.ServeMux, db *sql.DB, mgr *session.Manager, token string, origins []string) {
	h := &frontendHub{db: db, mgr: mgr, token: token, origins: origins, peers: make(map[string]*frontendPeer)}
	mux.HandleFunc("GET /api/frontends/ws", h.connect)
	mux.HandleFunc("GET /api/frontends", h.authorized(h.list))
	mux.HandleFunc("GET /api/frontends/{id}", h.authorized(h.request))
	mux.HandleFunc("POST /api/frontends/{id}/control", h.authorized(h.request))
}

func (h *frontendHub) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if h.token == "" || subtle.ConstantTimeCompare([]byte(h.token), []byte(r.Header.Get("X-Kamacu-Token"))) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func (h *frontendHub) connect(w http.ResponseWriter, r *http.Request) {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || (origin.Scheme != "https" && origin.Scheme != "http") || origin.Hostname() == "" ||
		origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		writeError(w, http.StatusForbidden, "browser origin required")
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.origins})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(128 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	start, stop := context.WithTimeout(ctx, 5*time.Second)
	var hello frontendMessage
	err = wsjson.Read(start, c, &hello)
	stop()
	if err != nil || hello.Type != "state" || !hello.valid() {
		_ = c.Close(websocket.StatusPolicyViolation, "Invalid frontend registration")
		return
	}
	id := hello.ClientID
	p := &frontendPeer{conn: c, done: make(chan struct{}), state: hello.frontendState, registered: time.Now()}
	h.mu.Lock()
	if h.peers[id] != nil {
		h.mu.Unlock()
		_ = c.Close(websocket.StatusPolicyViolation, "Duplicate frontend ID")
		return
	}
	h.peers[id] = p
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.peers, id)
		close(p.done)
		h.mu.Unlock()
	}()
	ack, finish := context.WithTimeout(ctx, 5*time.Second)
	err = wsjson.Write(ack, c, map[string]string{"type": "ready"})
	finish()
	if err != nil {
		return
	}
	// Protocol pings work in background tabs with throttled JS timers.
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				ping, done := context.WithTimeout(ctx, 5*time.Second)
				err := c.Ping(ping)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		var msg frontendMessage
		if err := wsjson.Read(ctx, c, &msg); err != nil {
			return
		}
		if msg.ClientID != id || !msg.valid() || (msg.Type != "state" && msg.Type != "result") {
			_ = c.Close(websocket.StatusPolicyViolation, "Invalid frontend message")
			return
		}
		h.mu.Lock()
		if msg.Type == "state" {
			p.state = msg.frontendState
		} else if p.reply != nil && msg.RequestID == p.requestID {
			p.state = msg.frontendState
			p.reply <- msg
			p.reply = nil // ignore duplicate replies
		}
		h.mu.Unlock()
	}
}

func (h *frontendHub) list(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	list := make([]frontendState, 0, len(h.peers))
	for _, p := range h.peers {
		list = append(list, p.state)
	}
	h.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ClientID < list[j].ClientID
	})
	writeJSON(w, http.StatusOK, list)
}

func (h *frontendHub) request(w http.ResponseWriter, r *http.Request) {
	var command frontendCommand
	if r.Method == http.MethodGet {
		command.Action = "inspect"
		if offset := r.URL.Query().Get("offset"); offset != "" {
			n, err := strconv.Atoi(offset)
			if err != nil || n < 0 {
				writeError(w, http.StatusBadRequest, "invalid controls offset")
				return
			}
			command.Offset = n
		}
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&command) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid frontend command")
			return
		}
		if err := h.resolve(r.Context(), &command); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "frontend target not found")
			} else {
				writeError(w, http.StatusBadRequest, err.Error())
			}
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	requestID := uuid.NewString()
	reply := make(chan frontendMessage, 1)
	h.mu.Lock()
	p := h.peers[r.PathValue("id")]
	switch {
	case p == nil:
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, "frontend disconnected, refresh list_frontends")
		return
	case p.requestID != "":
		h.mu.Unlock()
		writeError(w, http.StatusConflict, "another command is in progress on this frontend")
		return
	case command.Action == "sidebar" && p.state.SidebarOpen == nil:
		h.mu.Unlock()
		writeError(w, http.StatusConflict, "reload Kamacu on this device to enable sidebar control, then refresh list_frontends")
		return
	case command.interactive() && p.state.Mode != "interact":
		h.mu.Unlock()
		writeError(w, http.StatusForbidden, "this browser allows navigation only")
		return
	}
	p.requestID, p.reply = requestID, reply
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		p.requestID, p.reply = "", nil
		h.mu.Unlock()
	}()
	// Use elapsed time since registration so a tab resuming after sleep
	// can reject a delayed command without synchronized wall clocks.
	deadline, _ := ctx.Deadline()
	if err := wsjson.Write(ctx, p.conn, struct {
		RequestID  string          `json:"request_id"`
		Command    frontendCommand `json:"command"`
		DeadlineMS int64           `json:"deadline_ms"`
	}{requestID, command, deadline.Sub(p.registered).Milliseconds()}); err != nil {
		writeError(w, http.StatusBadGateway, "could not contact frontend")
		return
	}
	select {
	case msg := <-reply:
		if msg.Error != "" {
			writeError(w, http.StatusConflict, msg.Error)
			return
		}
		if command.Action != "inspect" || msg.Mode != "interact" {
			msg.Controls, msg.NextOffset = nil, 0
		}
		writeJSON(w, http.StatusOK, msg.frontendResult)
	case <-p.done:
		writeError(w, http.StatusBadGateway, "frontend disconnected before acknowledgement")
	case <-ctx.Done():
		writeError(w, http.StatusGatewayTimeout, "frontend did not acknowledge, check its view before retrying")
	}
}
