package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	"kamacu/internal/session"
)

func TestFrontendAccess(t *testing.T) {
	mux := http.NewServeMux()
	FrontendRoutes(mux, nil, nil, testHookToken, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, path := range []string{"", "/abc", "/abc/control"} {
		method := http.MethodGet
		if path == "/abc/control" {
			method = http.MethodPost
		}
		for _, token := range []string{"", "wrong"} {
			req := httptest.NewRequest(method, "/api/frontends"+path, nil)
			req.Header.Set("X-Kamacu-Token", token)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != 401 {
				t.Fatal(path, w.Code)
			}
		}
	}
	for _, origin := range []string{"", "null", "https://other.invalid", srv.URL + "/other"} {
		conn, resp, err := websocket.Dial(t.Context(), srv.URL+"/api/frontends/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if conn != nil {
			conn.CloseNow()
		}
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatalf("origin %q: %v %v", origin, resp, err)
		}
	}
}

func TestFrontendRegistration(t *testing.T) {
	mux := http.NewServeMux()
	FrontendRoutes(mux, nil, nil, testHookToken, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	hello := frontendMessage{Type: "state"}
	hello.ClientID, hello.Name, hello.Mode, hello.Route, hello.Audio = uuid.NewString(), "Phone", "navigate", "/inbox", "off"
	send := func(message frontendMessage) (*websocket.Conn, error) {
		t.Helper()
		c, _, err := websocket.Dial(ctx, srv.URL+"/api/frontends/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		if err := wsjson.Write(ctx, c, message); err != nil {
			t.Fatal(err)
		}
		var reply frontendMessage
		return c, wsjson.Read(ctx, c, &reply)
	}
	first, err := send(hello)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := send(hello); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal("duplicate ID accepted", err)
	}
	for _, invalid := range []func(*frontendMessage){
		func(m *frontendMessage) { m.Name = "a\nb" },
		func(m *frontendMessage) { m.Name = strings.Repeat("x", 65) },
		func(m *frontendMessage) { m.Route = "/inbox?draft=private" },
		func(m *frontendMessage) { m.Audio = "bad" },
		func(m *frontendMessage) { m.Mode = "off" },
		func(m *frontendMessage) { m.ClientID = "bad" },
		func(m *frontendMessage) { m.Type = "result" },
	} {
		msg := hello
		msg.ClientID = uuid.NewString()
		invalid(&msg)
		if _, err := send(msg); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatal(msg, err)
		}
	}
	hello.ClientID = uuid.NewString()
	if err := wsjson.Write(ctx, first, hello); err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal("ID change accepted", err)
	}
}

func TestFrontendTargetAndAcknowledgement(t *testing.T) {
	mux := http.NewServeMux()
	FrontendRoutes(mux, nil, nil, testHookToken, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type result struct {
		code int
		body string
	}
	call := func(path, body string) <-chan result {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		req := httptest.NewRequestWithContext(ctx, method, "/api/frontends"+path, strings.NewReader(body))
		req.Header.Set("X-Kamacu-Token", testHookToken)
		w := httptest.NewRecorder()
		ch := make(chan result, 1)
		go func() {
			mux.ServeHTTP(w, req)
			ch <- result{w.Code, w.Body.String()}
		}()
		return ch
	}
	waitCount := func(want int) []frontendState {
		t.Helper()
		for {
			out := <-call("", "")
			var list []frontendState
			if out.code != 200 || json.Unmarshal([]byte(out.body), &list) != nil || ctx.Err() != nil {
				t.Fatalf("list: %+v, want %d", out, want)
			}
			if len(list) == want {
				return list
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	connect := func(mode string, sidebarOpen *bool) (*websocket.Conn, frontendMessage) {
		t.Helper()
		c, _, err := websocket.Dial(ctx, srv.URL+"/api/frontends/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		msg := frontendMessage{Type: "state"}
		msg.ClientID, msg.Mode, msg.Name, msg.Route, msg.Audio = uuid.NewString(), mode, "Laptop", "/inbox", "off"
		msg.SidebarOpen = sidebarOpen
		if err := wsjson.Write(ctx, c, msg); err != nil {
			t.Fatal(err)
		}
		var ready frontendMessage
		if err := wsjson.Read(ctx, c, &ready); err != nil || ready.Type != "ready" {
			t.Fatal("registration rejected", ready, err)
		}
		return c, msg
	}
	expanded := true
	a, first := connect("navigate", &expanded)
	b, second := connect("interact", nil) // A tab loaded before sidebar control was added.
	list := waitCount(2)
	if list[0].Name != list[1].Name || list[0].ClientID == list[1].ClientID {
		t.Fatal(list)
	}
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"action":"open","view":"https://other.invalid"}`, 400},
		{`{"action":"open","view":"task"}`, 400},
		{`{"action":"open","view":"inbox","script":"x"}`, 400},
		{`{"action":"open","view":"inbox","project_id":2}`, 400},
		{`{"action":"open","view":"settings","message_id":"wrong"}`, 400},
		{`{"action":"click","ref":"a"}`, 403},
		{`{"action":"press","ref":"a","value":"Control+l"}`, 400},
		{`{"action":"inspect"}`, 400},
		{`{"action":"fullscreen"}`, 400},
		{`{"action":"sidebar"}`, 400},
		{`{"action":"sidebar","sidebar_open":"false"}`, 400},
		{`{"action":"sidebar","sidebar_open":false,"ref":"a"}`, 400},
		{`{"action":"sidebar","sidebar_open":true,"value":"click"}`, 400},
		{`{"action":"sidebar","sidebar_open":true,"fullscreen":false}`, 400},
		{`{"action":"sidebar","sidebar_open":false,"view":"inbox"}`, 400},
		{`{"action":"open","view":"inbox","sidebar_open":false}`, 400},
		{`{"action":"click","ref":"a","sidebar_open":true}`, 400},
		{`{"action":"scroll"}`, 400},
		{`{"action":"scroll","value":"left"}`, 400},
		{`{"action":"scroll","value":"right"}`, 400},
		{`{"action":"scroll","value":"all"}`, 400},
		{`{"action":"scroll","value":"down","view":"inbox"}`, 400},
		{`{"action":"scroll","value":"down","sidebar_open":true}`, 400},
		{`{"action":"scroll","value":"down","fullscreen":false}`, 400},
		{`{"action":"scroll","value":"top","ref":"a"}`, 403},
		{`{"action":"scroll","value":"right","ref":"a"}`, 403},
	} {
		if got := <-call("/"+first.ClientID+"/control", tc.body); got.code != tc.code {
			t.Fatalf("body %s: %+v", tc.body, got)
		}
	}
	type request struct {
		RequestID  string          `json:"request_id"`
		Command    frontendCommand `json:"command"`
		DeadlineMS int64           `json:"deadline_ms"`
	}
	const collapse = `{"action":"sidebar","sidebar_open":false}`
	if got := <-call("/"+second.ClientID+"/control", collapse); got.code != 409 || !strings.Contains(got.body, "reload") {
		t.Fatal(got)
	}
	collapsing := call("/"+first.ClientID+"/control", collapse)
	var sidebar request
	if err := wsjson.Read(ctx, a, &sidebar); err != nil || sidebar.Command.Action != "sidebar" ||
		sidebar.Command.SidebarOpen == nil || *sidebar.Command.SidebarOpen {
		t.Fatal(sidebar, err)
	}
	first.Type, first.RequestID, expanded = "result", sidebar.RequestID, false
	if err := wsjson.Write(ctx, a, first); err != nil {
		t.Fatal(err)
	}
	if got := <-collapsing; got.code != 200 || !strings.Contains(got.body, `"sidebar_open":false`) {
		t.Fatal(got)
	}
	for _, direction := range []string{"up", "down", "top", "bottom"} {
		scrolling := call("/"+first.ClientID+"/control", `{"action":"scroll","value":"`+direction+`"}`)
		var scroll request
		if err := wsjson.Read(ctx, a, &scroll); err != nil || scroll.Command.Action != "scroll" ||
			scroll.Command.Ref != "" || scroll.Command.Value == nil || *scroll.Command.Value != direction {
			t.Fatal(scroll, err)
		}
		first.RequestID = scroll.RequestID
		if err := wsjson.Write(ctx, a, first); err != nil {
			t.Fatal(err)
		}
		if got := <-scrolling; got.code != 200 || !strings.Contains(got.body, `"mode":"navigate"`) {
			t.Fatal(got)
		}
	}
	path := "/" + second.ClientID
	pending := call(path+"/control", `{"action":"open","view":"catch_up"}`)
	var req request
	if err := wsjson.Read(ctx, b, &req); err != nil || req.Command.View != "catch_up" || req.DeadlineMS <= 0 || req.RequestID == "" {
		t.Fatal(req, err)
	}
	if got := <-call(path, ""); got.code != http.StatusConflict {
		t.Fatal(got)
	}
	// Neither another tab nor a delayed response for an old command can
	// acknowledge the outstanding request.
	first.Type, first.RequestID = "result", req.RequestID
	second.Type, second.RequestID = "result", "stale"
	if wsjson.Write(ctx, a, first) != nil || wsjson.Write(ctx, b, second) != nil {
		t.Fatal("send")
	}
	second.RequestID, second.CatchUp, second.Audio = req.RequestID, true, "sharing"
	if err := wsjson.Write(ctx, b, second); err != nil {
		t.Fatal(err)
	}
	got := <-pending
	if got.code != 200 || !strings.Contains(got.body, `"catch_up":true`) || !strings.Contains(got.body, second.ClientID) {
		t.Fatal(got)
	}
	pending = call(path+"?offset=10", "")
	if err := wsjson.Read(ctx, b, &req); err != nil || req.Command.Action != "inspect" || req.Command.Offset != 10 {
		t.Fatal(req, err)
	}
	second.RequestID = req.RequestID
	second.Controls = []frontendControl{{Ref: "ref1", Label: "Next", Role: "button"}}
	if err := wsjson.Write(ctx, b, second); err != nil {
		t.Fatal(err)
	}
	if got := <-pending; got.code != 200 || !strings.Contains(got.body, "ref1") {
		t.Fatal(got)
	}
	if got := <-call("", ""); strings.Contains(got.body, "ref1") {
		t.Fatal("list must not cache controls")
	}
	pending = call(path+"/control", `{"action":"click","ref":"ref1"}`)
	if err := wsjson.Read(ctx, b, &req); err != nil || req.Command.Ref != "ref1" {
		t.Fatal(req, err)
	}
	b.CloseNow()
	if got := <-pending; got.code != http.StatusBadGateway {
		t.Fatal(got)
	}
	waitCount(1)
	if got := <-call(path, ""); got.code != 404 {
		t.Fatal(got)
	}
	a.CloseNow()
	waitCount(0)
}

func TestFrontendResolveTargets(t *testing.T) {
	srv, mgr, db := newGlobalSessionServer(t)
	taskID, _ := worktreeTask(t, srv, "View test")
	var projectID int64
	if err := db.QueryRow("SELECT project_id FROM tasks WHERE id=?", taskID).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	h := frontendHub{db: db, mgr: mgr}
	if _, err := db.Exec("INSERT INTO artifacts VALUES('a',?,'Report','rev','x','x'),('global',NULL,'Demo','rev','x','x')", taskID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "global"} {
		cmd := frontendCommand{Action: "open", View: "artifact", ArtifactID: id}
		if err := h.resolve(t.Context(), &cmd); err != nil || cmd.Tab != "artifact:"+id || cmd.Revision != "rev" ||
			id == "a" && (cmd.ProjectID != projectID || cmd.TaskID != taskID || cmd.View != "task") ||
			id == "global" && (cmd.View != "scratchpad" || cmd.TaskID != 0) {
			t.Fatal(err, cmd)
		}
	}
	s, err := mgr.Spawn(session.SpawnOpts{TaskID: taskID, Cwd: t.TempDir(), Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := frontendCommand{Action: "open", View: "session", SessionID: s.Info().ID}
	if err := h.resolve(t.Context(), &cmd); err != nil || cmd.Tab != s.Info().ID || cmd.View != "task" || cmd.ProjectID != projectID {
		t.Fatal(err, cmd)
	}
	if err := s.WriteInput([]byte("exit\n")); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shell did not exit")
	}
	cmd = frontendCommand{Action: "open", View: "session", SessionID: s.Info().ID}
	if err := h.resolve(t.Context(), &cmd); err == nil {
		t.Fatal("accepted exited session")
	}
}
