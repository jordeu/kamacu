package monitor

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"kamacu/internal/codex"
	"kamacu/internal/inbox"
	"kamacu/internal/observation"
	"kamacu/internal/session"
)

type codexWatch struct {
	// Only the scheduler reads files. Classifier results use the last
	// published set of titles under Service.mu, even after an answer.
	rollout codex.Rollout
	viewed  bool
	titles  []string
	pending bool
}

func (s *Service) pollCodex(ctx context.Context, info session.Info, w *watch, target codex.Target, shared bool, obs observation.Snapshot) {
	c := w.codex
	if err := c.rollout.Poll(ctx, target, shared, obs.CodexSkips); err != nil {
		slog.Debug("read Codex questions", "session", info.ID, "error", err)
		return
	}
	viewed := s.Presence.ViewingSession(info.ID)
	queue := &c.rollout.Queue
	if !queue.Changed && (len(queue.Pending) == 0 || viewed == c.viewed) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.titles, c.pending = queue.Titles, len(queue.Pending) > 0
	// A terminal result can beat rollout discovery (including after restart).
	// Retire that episode without hiding unrelated permissions or errors.
	if w.active && c.duplicate(w.decision, obs.Screen) {
		for _, q := range queue.Pending {
			if echoesTitle(w.decision, q.Title) {
				if err := s.Inbox.AdoptCodexQuestion(ctx, info.ID, "observer:"+w.episode, q); err != nil {
					slog.Warn("match terminal question to Codex", "session", info.ID, "error", err)
					return
				}
				break
			}
		}
		if err := s.Inbox.SupersedeObserved(ctx, info.ID); err != nil {
			slog.Warn("retire duplicate terminal question", "session", info.ID, "error", err)
			return
		}
		w.active = false
		if err := s.persist(ctx, info.ID, w); err != nil {
			return
		}
	}
	sync := func() error {
		err := s.Inbox.SyncCodexQuestions(ctx, inbox.Identity{SessionID: info.ID, TaskID: info.TaskID}, *queue, viewed)
		if err == nil {
			queue.Synced()
			c.viewed = viewed
		}
		return err
	}
	var err error
	if viewed {
		err = sync()
	} else {
		err = s.Presence.WhileAway(info.ID, sync)
	}
	if err != nil {
		slog.Warn("sync Codex questions", "session", info.ID, "error", err)
	}
}

func (c *codexWatch) duplicate(d Decision, screen string) bool {
	if c == nil || d.Kind != "question" || len(c.titles) == 0 {
		return false
	}
	// Codex can show only a count, or the expanded editor, while the
	// monitoring model is paraphrasing the question in its own words.
	if c.pending && d.Evidence != "" {
		if i := strings.LastIndex(screen, "Queued follow-up inputs"); i >= 0 {
			editor := screen[i:]
			if strings.Contains(editor, d.Evidence) &&
				(strings.Contains(editor, " to answer") || strings.Contains(editor, "^] skip")) {
				return true
			}
		}
	}
	return slices.ContainsFunc(c.titles, func(t string) bool { return echoesTitle(d, t) })
}

func echoesTitle(d Decision, title string) bool {
	plain := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || strings.ContainsRune("*_`", r) {
				return -1
			}
			return unicode.ToLower(r)
		}, s)
	}
	t, question, evidence := plain(title), plain(d.Question), plain(d.Evidence)
	return t != "" && (question == t || evidence == t ||
		len(t) >= 8 && (strings.Contains(question, t) || strings.Contains(evidence, t)) ||
		len(evidence) >= 12 && strings.Contains(t, evidence))
}
