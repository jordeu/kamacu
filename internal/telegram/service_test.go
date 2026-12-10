package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestInboxRoundTrip(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "kamacu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	questions := inbox.New(db, func(string) inbox.Session { return inbox.Session{Live: true, Global: true} })
	defer questions.Close()
	submits := 0
	respond := func(ctx context.Context, r inbox.Response, _ inbox.AnswerGuard) (inbox.Result, error) {
		submits++
		return questions.Answer(ctx, nil, r.ID, r.Revision, r.Answer, r.OptionID)
	}

	// Step both workers deterministically. All Telegram methods, including
	// pairing, polling offsets, send results and callback acknowledgements,
	// go through the production HTTP client.
	parent, stop := context.WithCancel(ctx)
	stop()
	token := "1234:local-test-token"
	s := New(parent, db, questions, respond, filepath.Join(dir, "credential"))
	defer s.Close()
	var batch []map[string]any
	var sent []map[string]any
	var callbackText string
	var nextOffset int64
	var failFeedback bool
	s.client.http = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var result any
		code := 200
		switch strings.TrimPrefix(req.URL.Path, "/bot"+token+"/") {
		case "getMe":
			result = user{ID: 1234, Bot: true, Username: "my_test_bot"}
		case "getWebhookInfo":
			result = map[string]string{"url": ""}
		case "getUpdates":
			nextOffset = int64(body["offset"].(float64))
			result = batch
		case "sendMessage":
			if failFeedback {
				failFeedback = false
				code = 429
			}
			sent = append(sent, body)
			result = map[string]int{"message_id": len(sent)}
		case "answerCallbackQuery":
			callbackText = body["text"].(string)
			result = true
		default:
			t.Fatalf("unexpected Telegram request")
		}
		raw, _ := json.Marshal(map[string]any{"ok": code == 200, "result": result, "parameters": map[string]int{"retry_after": 2}})
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(raw))), Header: make(http.Header)}, nil
	})}
	bot := s.client
	bot.token = token
	config := func(action string) Status {
		t.Helper()
		st, e := s.Configure(ctx, action, token)
		if e != nil {
			t.Fatal(e)
		}
		return st
	}
	observe := func(key, mode string) inbox.Question {
		t.Helper()
		out, e := questions.Observe(ctx, inbox.Identity{SessionID: key}, inbox.Create{Key: key, Summary: "Agent question", Abstract: "Agent question", Question: "Which option?", Explanation: "Both are available.", Context: "private terminal context", Options: []inbox.Option{{ID: "yes", Label: "Yes"}}}, "question", mode, 1, 1)
		if e != nil {
			t.Fatal(e)
		}
		return out.Question
	}
	deliver := func() {
		t.Helper()
		if _, err := s.deliver(ctx, bot); err != nil {
			t.Fatal(err)
		}
	}
	updateID := int64(100)
	updateMsg := func(text, kind string, from, replyID int) map[string]any {
		msg := map[string]any{"message_id": 1000, "text": text, "from": map[string]int{"id": from}, "chat": map[string]any{"type": kind, "id": from}}
		if replyID != 0 {
			msg["reply_to_message"] = map[string]int{"message_id": replyID}
		}
		updateID++
		return map[string]any{"update_id": updateID, "message": msg}
	}
	poll := func(u map[string]any) {
		t.Helper()
		batch = []map[string]any{u}
		if _, err := s.receive(ctx, bot); err != nil {
			t.Fatal(err)
		}
	}
	observe("backlog", "text")
	st := config("enable")
	if !st.Enabled || st.Paired || st.PairURL == "" {
		t.Fatal(st)
	}
	fi, e := os.Stat(s.credential)
	if e != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("credential permissions", e)
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), token) {
		t.Fatal("credential exposed")
	}
	oldLink, _ := url.Parse(st.PairURL)
	st = config("pair")
	link, _ := url.Parse(st.PairURL)
	start := "/start " + link.Query().Get("start")
	poll(updateMsg("/start "+oldLink.Query().Get("start"), "private", 66, 0))
	poll(updateMsg(start, "group", 66, 0))
	if len(sent) != 0 {
		t.Fatal("invalid pairing succeeded")
	}
	poll(updateMsg(start, "private", 42, 0))
	poll(updateMsg(start, "private", 66, 0))
	deliver()
	if len(sent) != 1 {
		t.Fatal("backlog or unpaired delivery", sent)
	}
	q := observe("current", "text")
	deliver()
	cardID := len(sent)
	card := sent[cardID-1]
	if cardID != 2 || card["reply_markup"] == nil || !strings.Contains(card["text"].(string), "Which option?") || strings.Contains(card["text"].(string), "private terminal context") {
		t.Fatal(card)
	}
	poll(updateMsg("wrong account", "private", 66, cardID))
	poll(updateMsg("unbound", "private", 42, 0))
	if submits != 0 {
		t.Fatal("unbound answer accepted")
	}
	// Transport failure after the answer was saved: retry the acknowledgement
	// at the same offset, without a second call to the inbox responder.
	u := updateMsg("Use option B", "private", 42, cardID)
	batch = []map[string]any{u}
	failFeedback = true
	if _, err := s.receive(ctx, bot); err == nil {
		t.Fatal("expected flood control")
	}
	poll(u)
	if submits != 1 || !strings.Contains(sent[len(sent)-1]["text"].(string), "Answer submitted") {
		t.Fatal("lost answer acknowledgement")
	}
	got, e := questions.Get(ctx, q.ID)
	if e != nil || got.Status != "answered" || got.Answer != "Use option B" {
		t.Fatal(got, e)
	}
	poll(u)
	if nextOffset != updateID+1 || submits != 1 {
		t.Fatal("replayed update", submits, nextOffset)
	}

	q = observe("choices", "claude_question")
	deliver()
	cardID = len(sent)
	if _, err = db.Exec("UPDATE inbox_questions SET revision=revision+1 WHERE id=?", q.ID); err != nil {
		t.Fatal(err)
	}
	poll(updateMsg("old version", "private", 42, cardID))
	deliver()
	cardID = len(sent)
	poll(updateMsg("free text", "private", 42, cardID))
	if submits != 1 {
		t.Fatal("accepted stale or text-only override")
	}
	updateID++
	poll(map[string]any{"update_id": updateID, "callback_query": map[string]any{"id": "cb", "data": "0", "from": map[string]int{"id": 42}, "message": map[string]any{"message_id": cardID, "chat": map[string]any{"id": 42, "type": "private"}}}})
	got, e = questions.Get(ctx, q.ID)
	if e != nil || got.Answer != "Yes" || !strings.Contains(callbackText, "submitted") || submits != 2 {
		t.Fatal(got, callbackText, e)
	}

	observe("before-pause", "text")
	deliver()
	cardID = len(sent)
	st = config("disable")
	if st.Enabled || !st.Paired {
		t.Fatal(st)
	}
	observe("during-pause", "text")
	st = config("enable")
	if !st.Paired || st.PairURL != "" {
		t.Fatal(st)
	}
	deliver()
	if len(sent) != cardID {
		t.Fatal("replayed pause backlog")
	}
	poll(updateMsg("old delivery", "private", 42, cardID))
	if submits != 2 {
		t.Fatal("old Telegram reply accepted after enabling")
	}
	st = config("disconnect")
	if st.Enabled || st.Paired || st.Bot != "" {
		t.Fatal(st)
	}
	if _, err = os.Stat(s.credential); !os.IsNotExist(err) {
		t.Fatal("credential retained")
	}
}

func TestInformationalCards(t *testing.T) {
	base := inbox.Question{Kind: "question", Origin: "observer", DeliveryMode: "text", Options: []inbox.Option{{ID: "yes", Label: "Yes"}}}
	for _, change := range []func(*inbox.Question){
		func(q *inbox.Question) { q.Origin = "notification" },
		func(q *inbox.Question) { q.DeliveryMode = "terminal" }, func(q *inbox.Question) { q.DeliveryStatus = "uncertain" },
		func(q *inbox.Question) { q.Question = strings.Repeat("😀", 3000) },
	} {
		q := base
		change(&q)
		c := makeCard(q)
		if c.write || len(c.buttons) > 0 || utf16Length(c.text) > 4096 {
			t.Fatalf("invalid card for %s/%s", q.Kind, q.DeliveryMode)
		}
	}
}

func TestCompletionAcceptsFollowUpOnly(t *testing.T) {
	q := inbox.Question{Kind: "completion", Origin: "observer", DeliveryMode: "terminal", Options: inbox.CompletionOptions(1, "manual", "in_progress", nil)}
	c := makeCard(q)
	if !c.write || len(c.buttons) != 0 {
		t.Fatal("completion must accept typed follow-up and keep task actions in Kamacu")
	}
}

func TestPairingExpiry(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE telegram_config SET enabled=1,pair_hash=?,pair_until=?", pairHash("expired"), time.Now().Unix()-1); err != nil {
		t.Fatal(err)
	}
	s := New(t.Context(), db, nil, nil, "")
	var u update
	err = json.Unmarshal([]byte(`{"update_id":1,"message":{"text":"/start expired","from":{"id":42},"chat":{"id":42,"type":"private"}}}`), &u)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.handle(t.Context(), client{}, u); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(t.Context())
	if err != nil || st.Paired {
		t.Fatal(st, err)
	}
}

func TestRunningWorkerRestoresPairingAndStopsOnDisable(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	s := New(ctx, db, nil, nil, filepath.Join(dir, "token"))
	defer s.Close()
	if err = s.saveToken("123:local"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE telegram_config SET enabled=1,chat_id=42,user_id=42,bot='test',next_update=500,updated_at=?", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	requests := make(chan int64, 2)
	s.client.http = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Offset int64 `json:"offset"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		requests <- body.Offset
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}
	waitForPoll := func() {
		t.Helper()
		select {
		case offset := <-requests:
			if offset != 500 {
				t.Fatalf("restored offset %d", offset)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("poller did not start")
		}
	}
	s.Start()
	waitForPoll()
	st, err := s.Configure(ctx, "disable", "")
	if err != nil || st.Enabled || !st.Paired {
		t.Fatal(st, err)
	}
	st, err = s.Configure(ctx, "enable", "")
	if err != nil || !st.Enabled || !st.Paired {
		t.Fatal(st, err)
	}
	waitForPoll()
}

func TestQueueFollowsPublicationAndVisibility(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE telegram_config SET enabled=1,chat_id=42,user_id=42"); err != nil {
		t.Fatal(err)
	}
	svc := inbox.New(db, func(string) inbox.Session { return inbox.Session{Live: true, Global: true} })
	defer svc.Close()
	svc.SetBeforePublish(func(context.Context, inbox.Question) error { return nil })
	q, err := svc.Observe(t.Context(), inbox.Identity{SessionID: "session"}, inbox.Create{Key: "question", Abstract: "New", Summary: "Choose", Context: "Two options", Question: "Which?"}, "question", "text", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	count := func(want int) {
		t.Helper()
		var got int
		if err := db.QueryRow("SELECT count(*) FROM telegram_messages").Scan(&got); err != nil || got != want {
			t.Fatalf("queue length = %d, want %d, err=%v", got, want, err)
		}
	}
	count(0)
	if err = svc.FinalizePublication(t.Context(), q.Question.ID); err != nil {
		t.Fatal(err)
	}
	count(1)
	if err = svc.HideObserved(t.Context(), "session", true); err != nil {
		t.Fatal(err)
	}
	count(0)
	if err = svc.HideObserved(t.Context(), "session", false); err != nil {
		t.Fatal(err)
	}
	count(1)
	if _, err = db.Exec("UPDATE inbox_questions SET snoozed_until=123 WHERE id=?", q.Question.ID); err != nil {
		t.Fatal(err)
	}
	count(0)
	if _, err = db.Exec("UPDATE inbox_questions SET snoozed_until=NULL WHERE id=?", q.Question.ID); err != nil {
		t.Fatal(err)
	}
	count(1)
	if _, err = svc.Dismiss(t.Context(), q.Question.ID, q.Question.Revision); err != nil {
		t.Fatal(err)
	}
	count(0)
}

func TestSetupRejectsExistingWebhookAndRedactsCredential(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	s := New(ctx, db, nil, nil, filepath.Join(dir, "token"))
	token := "1234:private"
	unreachable := false
	s.client.http = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if unreachable {
			return nil, errors.New("failed to send request to " + req.URL.String())
		}
		body := `{"ok":true,"result":{"is_bot":true,"username":"test_bot"}}`
		if strings.HasSuffix(req.URL.Path, "/getWebhookInfo") {
			body = `{"ok":true,"result":{"url":"https://existing.example/hook"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	_, err = s.Configure(ctx, "enable", token)
	if err == nil || !strings.Contains(err.Error(), "webhook") {
		t.Fatal(err)
	}
	unreachable = true
	_, err = s.Configure(ctx, "enable", token)
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatal("transport error exposed bot credential")
	}
	st, err := s.Status(ctx)
	if err != nil || st.Enabled || st.Bot != "" {
		t.Fatal(st, err)
	}
	if _, err = os.Stat(s.credential); !os.IsNotExist(err) {
		t.Fatal("failed setup saved a credential")
	}
}
