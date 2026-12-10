package telegram

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"kamacu/internal/inbox"
	"kamacu/internal/inboxaction"
)

type button struct {
	Text     string `json:"text"`
	Data     string `json:"callback_data"`
	OptionID string `json:"-"`
}
type card struct {
	text    string
	write   bool
	buttons [][]button
}

func makeCard(q inbox.Question) card {
	title := q.SourceName
	if q.TaskID != 0 {
		title = fmt.Sprintf("%s · %s (#%d)", q.ProjectName, q.TaskTitle, q.TaskID)
	} else if title == "" {
		title = "Scratchpad"
	}
	parts := []string{title}
	seen := map[string]bool{}
	for _, field := range []string{q.Summary, q.Question, q.Explanation} {
		if v := strings.TrimSpace(field); v != "" && !seen[v] {
			parts = append(parts, v)
			seen[v] = true
		}
	}
	c := card{text: strings.Join(parts, "\n\n")}
	available := !q.Hidden && q.Reason != "operational_failure" && q.DeliveryStatus != "uncertain"
	observer := available && q.Origin == "observer"
	completion := observer && q.Kind == "completion"
	conversation := observer && q.Kind == "question" && (q.DeliveryMode == "text" || q.DeliveryMode == "claude_question")
	review := available && q.Origin == "notification" && q.Kind == "question" && slices.ContainsFunc(q.Options, func(o inbox.Option) bool { return onlyActionKind(o, "start_reviews") })
	c.write = completion || (conversation && q.DeliveryMode == "text")
	for i, o := range q.Options {
		allowed := conversation && o.Action == nil || review && (onlyActionKind(o, "start_reviews") || onlyActionKind(o, "ignore"))
		if allowed && o.ID != "" && strings.TrimSpace(o.Label) != "" {
			c.buttons = append(c.buttons, []button{{Text: o.Label, Data: strconv.Itoa(i), OptionID: o.ID}})
		}
	}
	switch {
	case completion:
		c.text += "\n\nReply to follow up with the agent. Move the task or close the session in Kamacu."
	case c.write:
		c.text += "\n\nReply to this message to answer."
	case review && len(c.buttons) > 0:
		c.text += "\n\nChoose which PRs to review below."
		if len(c.buttons) < len(q.Options) {
			c.text += " Open the Kamacu inbox for the other choices."
		}
	case len(c.buttons) > 0:
		c.text += "\n\nChoose an answer below."
	default:
		c.text += "\n\nHandle this item in the Kamacu inbox."
	}
	// A clipped decision is informational. Count UTF-16 units conservatively
	// for emoji and leave space for the hand-off guidance.
	if utf16Length(c.text) > 4096 {
		var b strings.Builder
		size := 0
		for _, r := range c.text {
			size += utf16.RuneLen(r)
			if size > 4000 {
				break
			}
			b.WriteRune(r)
		}
		return card{text: b.String() + "…\n\nRead the full message and respond in Kamacu."}
	}
	return c
}

// A review button can cover multiple PRs or projects. Check every saved
// operation so a mixed sequence cannot authorize unrelated work from Telegram.
func onlyActionKind(o inbox.Option, kind string) bool {
	return o.Action != nil && o.Action.Validate() == nil && !slices.ContainsFunc(o.Action.Actions, func(a inboxaction.Action) bool { return a.Kind != kind })
}

func utf16Length(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

func (s *Service) deliver(ctx context.Context, bot client) (time.Duration, error) {
	var id string
	var revision, generation, chat int64
	err := s.db.QueryRowContext(ctx, `SELECT m.question_id,m.revision,m.generation,c.chat_id FROM telegram_messages m,telegram_config c
        WHERE m.message_id IS NULL AND m.retry_at<=? AND c.enabled=1 AND c.chat_id!=0 ORDER BY m.rowid LIMIT 1`, time.Now().Unix()).Scan(&id, &revision, &generation, &chat)
	if errors.Is(err, sql.ErrNoRows) {
		return 2 * time.Second, nil
	}
	if err != nil {
		return 0, err
	}
	q, err := s.inbox.Get(ctx, id)
	if errors.Is(err, inbox.ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if q.Revision != revision || q.Hidden || q.Status != "pending" || q.SnoozedUntil != nil {
		return 0, nil
	}
	c := makeCard(q)
	params := map[string]any{"chat_id": chat, "text": c.text, "link_preview_options": map[string]bool{"is_disabled": true}}
	if len(c.buttons) > 0 {
		params["reply_markup"] = map[string]any{"inline_keyboard": c.buttons}
	}
	var sent message
	if err = bot.call(ctx, "sendMessage", params, &sent); err != nil {
		var rejected *apiError
		if errors.As(err, &rejected) && rejected.code == 400 {
			// Defer this payload only. A chat-wide rate limit or outage still
			// uses the worker backoff and Telegram's retry_after.
			_, err = s.db.ExecContext(ctx, `UPDATE telegram_messages SET retry_at=?
                WHERE question_id=? AND revision=? AND generation=? AND message_id IS NULL`,
				time.Now().Add(5*time.Minute).Unix(), id, revision, generation)
			return time.Second, err
		}
		return 0, err
	}
	if sent.ID <= 0 {
		return 0, errors.New("Telegram returned no message ID.")
	}
	_, err = s.db.ExecContext(ctx, "UPDATE telegram_messages SET message_id=?,retry_at=0 WHERE question_id=? AND revision=? AND generation=? AND message_id IS NULL", sent.ID, id, revision, generation)
	return time.Second, err
}

func (s *Service) receive(ctx context.Context, bot client) (time.Duration, error) {
	var offset int64
	// Telegram may choose a new random update ID after a week without updates.
	err := s.db.QueryRowContext(ctx, "SELECT CASE WHEN updated_at>? THEN next_update ELSE 0 END FROM telegram_config", time.Now().Add(-6*24*time.Hour).Unix()).Scan(&offset)
	if err != nil {
		return 0, err
	}
	var batch []update
	err = bot.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 20, "limit": 20, "allowed_updates": []string{"message", "callback_query"}}, &batch)
	if err != nil {
		return 0, err
	}
	for _, u := range batch {
		if u.ID < offset {
			continue
		}
		if err = s.handle(ctx, bot, u); err != nil {
			return 0, err
		}
		offset = u.ID + 1
		if _, err = s.db.ExecContext(ctx, "UPDATE telegram_config SET next_update=?,updated_at=?", offset, time.Now().Unix()); err != nil {
			return 0, err
		}
	}
	return 0, nil
}

func (s *Service) handle(ctx context.Context, bot client, u update) error {
	m := u.Message
	var sender user
	var target int64
	var callback string
	if cb := u.Callback; cb != nil {
		if cb.Message == nil {
			return nil
		}
		m = cb.Message
		target = m.ID
		sender = cb.From
		callback = cb.ID
	} else if m != nil {
		sender = m.From
		if m.Reply != nil {
			target = m.Reply.ID
		}
	}
	if m == nil || m.Chat.Type != "private" || sender.Bot || sender.ID <= 0 || m.Chat.ID != sender.ID {
		return nil
	}
	var chat, owner, feedbackID int64
	var savedFeedback string
	err := s.db.QueryRowContext(ctx, "SELECT chat_id,user_id,feedback_update,feedback_text FROM telegram_config WHERE enabled=1").Scan(&chat, &owner, &feedbackID, &savedFeedback)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if chat == 0 {
		if callback != "" || !strings.HasPrefix(m.Text, "/start ") {
			return nil
		}
		res, err := s.db.ExecContext(ctx, `UPDATE telegram_config SET chat_id=?,user_id=?,pair_hash='',pair_until=0
            WHERE enabled=1 AND chat_id=0 AND pair_hash=? AND pair_until>?`, m.Chat.ID, sender.ID, pairHash(strings.TrimSpace(strings.TrimPrefix(m.Text, "/start "))), time.Now().Unix())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.recordFeedback(ctx, bot, u.ID, m.Chat.ID, "", "Connected to Kamacu. New inbox items will appear here.")
	}
	if chat != m.Chat.ID || owner != sender.ID {
		return nil
	}
	if feedbackID == u.ID {
		return s.feedback(ctx, bot, chat, callback, savedFeedback)
	}
	notice := "Reply to a specific Kamacu message or choose one of its answer buttons."
	if target != 0 {
		notice, err = s.answer(ctx, u, target)
		if err != nil {
			return err
		}
	}
	return s.recordFeedback(ctx, bot, u.ID, chat, callback, notice)
}

// Preserve the last result across acknowledgement failures. Telegram replays
// the unconfirmed update until the next successful getUpdates offset.
func (s *Service) recordFeedback(ctx context.Context, bot client, id, chat int64, callback, notice string) error {
	if _, err := s.db.ExecContext(ctx, "UPDATE telegram_config SET feedback_update=?,feedback_text=?", id, notice); err != nil {
		return err
	}
	return s.feedback(ctx, bot, chat, callback, notice)
}

// Acknowledgements are best effort. A blocked chat or expired callback must not
// wedge the update cursor or replay a terminal submission.
func (s *Service) feedback(ctx context.Context, bot client, chat int64, callback, notice string) error {
	if callback != "" {
		err := bot.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callback, "text": notice, "show_alert": true}, nil)
		var api *apiError
		// An expired callback (400) needs a normal chat acknowledgement.
		// On a rate limit, retry the same acknowledgement after retry_after.
		if err == nil {
			return nil
		}
		if !errors.As(err, &api) {
			return err
		}
		switch api.code {
		case 400: // Send the acknowledgement below.
		case 403:
			return nil
		default:
			return err
		}
	}
	err := bot.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": notice}, nil)
	var api *apiError
	if errors.As(err, &api) && (api.code == 403 || api.code == 400) {
		return nil
	}
	return err
}

func (s *Service) answer(ctx context.Context, u update, target int64) (string, error) {
	const stale = "This message changed or is no longer pending. Check the latest message or the Kamacu inbox."
	var req inbox.Response
	err := s.db.QueryRowContext(ctx, "SELECT question_id,revision FROM telegram_messages WHERE message_id=?", target).Scan(&req.ID, &req.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return stale, nil
	}
	if err != nil {
		return "", err
	}
	q, err := s.inbox.Get(ctx, req.ID)
	if errors.Is(err, inbox.ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
		return stale, nil
	}
	if err != nil {
		return "", err
	}
	if q.Revision != req.Revision || q.Status != "pending" || q.Hidden || q.SnoozedUntil != nil {
		return stale, nil
	}
	c := makeCard(q)
	if cb := u.Callback; cb != nil {
		for _, row := range c.buttons {
			if row[0].Data == cb.Data {
				req.OptionID = row[0].OptionID
				break
			}
		}
		if req.OptionID == "" {
			return "This choice is unavailable. Open the Kamacu inbox.", nil
		}
	} else {
		if !c.write || strings.TrimSpace(u.Message.Text) == "" {
			return "Use a displayed answer button or open the Kamacu inbox.", nil
		}
		req.Answer = u.Message.Text
	}
	// Snoozing and restoring an item replaces its Telegram message without
	// changing the inbox revision. Recheck the binding when the answer commits.
	req.CheckCurrent = func(tx *sql.Tx) error {
		var current int
		return tx.QueryRowContext(ctx, `SELECT 1 FROM telegram_messages
			WHERE question_id=? AND revision=? AND message_id=?`, q.ID, q.Revision, target).Scan(&current)
	}
	out, err := s.respond(ctx, req, nil)
	if out.Outcome == "accepted" && q.Origin == "notification" {
		return "Choice queued in Kamacu.", nil
	}
	if out.Outcome == "accepted" && err != nil {
		return "Answer saved. Terminal delivery is uncertain. Check the terminal before sending anything else.", nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return stale, nil
	}
	if err != nil {
		return "Kamacu could not submit this answer. Check the inbox before trying again.", nil
	}
	if out.Outcome != "accepted" {
		return stale, nil
	}
	return "Answer submitted to Kamacu.", nil
}
