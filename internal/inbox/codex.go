package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"kamacu/internal/codex"
)

// Codex's async editor is independent of the normal terminal prompt. Pasting
// a regular reply can discard the other questions. Include read-only choices
// in the text as well, for clients that hide buttons in terminal mode.
func codexCard(q codex.Question) Create {
	const guide = "Open the terminal and press Shift+← to answer in Codex."
	title := strings.TrimSpace(q.Title)
	summary := strings.Join(strings.Fields(title), " ")
	if runes := []rune(summary); len(runes) > MaxHeadlineCharacters {
		summary = string(runes[:MaxHeadlineCharacters-1]) + "…"
	}
	var body strings.Builder
	body.WriteString(guide)
	if len(title) > 4000 {
		fmt.Fprintf(&body, "\n\n%s", title)
		title = summary
	}
	options := []Option{}
	for i, label := range q.Options {
		fmt.Fprintf(&body, "\n%d. %s", i+1, label)
		if i < 10 && len(label) <= 500 {
			options = append(options, Option{ID: fmt.Sprintf("choice-%d", i+1), Label: label})
		}
	}
	text := body.String()
	if len(text) > MaxExplanationBytes {
		const suffix = "…\nRead the full question in Codex."
		end := MaxExplanationBytes - len(suffix)
		for !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end] + suffix
	}
	return Create{Key: q.Key(), origin: "codex", deliveryMode: "terminal", Question: title,
		Abstract: summary, Summary: summary, Context: text, Explanation: text, Options: options}
}

// AdoptCodexQuestion keeps the Inbox ID (and any snooze or dismissal) if
// the terminal model reported this question before the rollout was found.
// Invalidate already displayed reply buttons when switching to terminal mode.
func (s *Service) AdoptCodexQuestion(ctx context.Context, session, observerKey string, question codex.Question) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := codexCard(question)
	if err := validate(c); err != nil {
		return err
	}
	options, _ := json.Marshal(c.Options)
	res, err := s.db.ExecContext(ctx, `UPDATE inbox_questions SET origin='codex',delivery_mode='terminal',
		request_key=?,abstract=?,summary=?,context=?,explanation=?,question=?,options=?,publishing=0,
		revision=revision+1,updated_at=?
		WHERE session_id=? AND request_key=? AND origin='observer' AND kind='question'
		AND status IN ('pending','dismissed') AND NOT EXISTS
		(SELECT 1 FROM inbox_questions WHERE created_session_id=? AND request_key=?)`,
		c.Key, c.Abstract, c.Summary, c.Context, c.Explanation, c.Question, string(options), s.now().UnixMilli(),
		session, observerKey, session, c.Key)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.signal()
		}
	}
	return err
}

// SyncCodexQuestions reconciles only this session's queued requests, including
// after a worker reattaches. Reusing the creation key keeps dismissal final.
// Terminal-only questions never enter the automatic reply pipeline.
func (s *Service) SyncCodexQuestions(ctx context.Context, who Identity, queue codex.Queue, viewed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.valid(who); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT request_key,id FROM inbox_questions
		WHERE session_id=? AND origin='codex' AND status='pending'`, who.SessionID)
	if err != nil {
		return err
	}
	current := make(map[string]string)
	for rows.Next() {
		var key, id string
		if err = rows.Scan(&key, &id); err != nil {
			rows.Close()
			return err
		}
		current[key] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, q := range queue.Pending {
		if _, exists := current[q.Key()]; !viewed && !exists {
			if _, err := s.createLocked(ctx, who, codexCard(q), "question"); err != nil {
				return err
			}
		}
		delete(current, q.Key())
	}
	for key, id := range current {
		now := s.now().UnixMilli()
		if queue.Answered[key] {
			err = s.transition(ctx, id, "answered_session", who.SessionID, `UPDATE inbox_questions
				SET status='answered',answer_source='session',acknowledged_at=?,updated_at=?,hidden=0,snoozed_until=NULL
				WHERE id=? AND status='pending'`, now, now, id)
		} else {
			err = s.transition(ctx, id, "superseded", who.SessionID, `UPDATE inbox_questions
				SET status='unanswered',reason='superseded',updated_at=?,hidden=0,snoozed_until=NULL
				WHERE id=? AND status='pending'`, now, id)
		}
		if err != nil {
			return err
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE inbox_questions SET hidden=? WHERE session_id=? AND
		status='pending' AND origin='codex' AND hidden!=?`, viewed, who.SessionID, viewed)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.signal()
		}
	}
	return err
}
