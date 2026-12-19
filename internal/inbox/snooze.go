package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// SetSnooze changes queue visibility without changing the question's content
// revision or interrupting its session and notification lifecycle.
func (s *Service) SetSnooze(ctx context.Context, id string, revision int64, until *time.Time) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	var deadline *int64
	if until != nil {
		ms := until.UnixMilli()
		if ms <= s.now().UnixMilli() {
			return Result{}, fmt.Errorf("%w: choose a future snooze time", ErrInvalid)
		}
		deadline = &ms
	}
	reviewNow := deadline == nil && s.reviewSnooze != nil
	// A manual reactivation makes the message due for review without making it visible.
	updated, err := s.db.ExecContext(ctx, `UPDATE inbox_questions
		SET snoozed_until=CASE WHEN ? THEN min(snoozed_until, ?) ELSE ? END
		WHERE id=? AND revision=? AND status='pending' AND publishing=0`, reviewNow, s.now().UnixMilli(), deadline, id, revision)
	if err != nil {
		return Result{}, err
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return Result{}, err
	}
	if n > 0 {
		s.signal()
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	switch {
	case q.Revision != revision:
		return Result{"stale_revision", q}, nil
	case q.Status != "pending":
		return Result{"already_resolved", q}, nil
	case n == 0:
		return Result{}, fmt.Errorf("%w: this message has not been published", ErrConflict)
	case reviewNow && q.ReviewingSnooze:
		return Result{"reviewing_snooze", q}, nil
	case deadline == nil:
		return Result{"reactivated", q}, nil
	default:
		return Result{"snoozed", q}, nil
	}
}

// SetSnoozeReviewer installs the read-only assessment used before returning a
// deferred message to the visible Inbox. An empty reason keeps the message.
func (s *Service) SetSnoozeReviewer(review func(context.Context, Question) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviewSnooze = review
}

func (s *Service) snoozeDue(q Question) bool {
	return q.SnoozedUntil != nil && *q.SnoozedUntil <= s.now().UnixMilli()
}

func (s *Service) runSnoozeReviews(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.reviewNextSnooze(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("review expired Inbox snooze", "error", err)
			}
		}
	}
}

func (s *Service) claimSnoozeReview(ctx context.Context) (Question, func(context.Context, Question) (string, error), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reviewSnooze == nil {
		return Question{}, nil, nil
	}
	inFlight := make([]string, 0, len(s.snoozeInFlight))
	for id := range s.snoozeInFlight {
		inFlight = append(inFlight, id)
	}
	excluded, err := json.Marshal(inFlight)
	if err != nil {
		return Question{}, nil, err
	}
	q, err := scan(s.db.QueryRowContext(ctx, selectQuestion+`WHERE q.status='pending' AND q.publishing=0
		AND q.snoozed_until<=? AND q.id NOT IN (SELECT value FROM json_each(?))
		ORDER BY q.snoozed_until,q.rowid LIMIT 1`, s.now().UnixMilli(), string(excluded)))
	if errors.Is(err, ErrNotFound) {
		return Question{}, nil, nil
	}
	if err != nil {
		return Question{}, nil, err
	}
	if s.snoozeInFlight == nil {
		s.snoozeInFlight = make(map[string]bool)
	}
	s.snoozeInFlight[q.ID] = true
	return q, s.reviewSnooze, nil
}

func (s *Service) reviewNextSnooze(ctx context.Context) error {
	q, review, err := s.claimSnoozeReview(ctx)
	if err != nil || review == nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		delete(s.snoozeInFlight, q.ID)
		s.mu.Unlock()
	}()
	// Model and source reads run outside inbox locks. Recheck the exact message
	// and deadline before applying the result.
	reason, reviewErr := review(ctx, q)
	if reviewErr != nil {
		reason = ""
		reviewErr = fmt.Errorf("message %s: %w", q.ID, reviewErr)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(reviewErr, s.finishSnoozeReview(ctx, q, reason))
}

func (s *Service) finishSnoozeReview(ctx context.Context, q Question, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return err
	}
	if q.Origin == "observer" && reason != "" {
		live := s.lookup(q.SessionID)
		if !live.Live || live.Revision != q.EvidenceRevision || live.Input != q.InputGeneration {
			reason = ""
		}
	}
	const sameSnooze = `id=? AND snoozed_until=? AND status='pending' AND publishing=0`
	args := []any{q.ID, q.SnoozedUntil}
	if reason == "" {
		result, err := s.db.ExecContext(ctx, `UPDATE inbox_questions SET snoozed_until=NULL WHERE `+sameSnooze, args...)
		if err == nil {
			if n, _ := result.RowsAffected(); n > 0 {
				s.signal()
			}
		}
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE inbox_questions SET status='unanswered',reason='snooze_outdated',
		snooze_archive_reason=?,updated_at=?,revision=revision+1 WHERE `+sameSnooze+` AND revision=? AND hidden=0`,
		reason, s.now().UnixMilli(), q.ID, q.SnoozedUntil, q.Revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		// Let changed messages return to Pending. A stale assessment cannot
		// archive them or keep a changing message stuck in the review queue.
		_, err = tx.ExecContext(ctx, `UPDATE inbox_questions SET snoozed_until=NULL WHERE `+sameSnooze, args...)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO inbox_events(question_id,kind,session_id,created_at)
			VALUES(?,'snooze_outdated',?,?)`, q.ID, q.SessionID, s.now().UnixMilli())
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.signal()
	return nil
}
