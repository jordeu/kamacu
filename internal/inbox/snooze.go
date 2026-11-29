package inbox

import (
	"context"
	"fmt"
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
	updated, err := s.db.ExecContext(ctx, `UPDATE inbox_questions SET snoozed_until=?
		WHERE id=? AND revision=? AND status='pending' AND publishing=0`, deadline, id, revision)
	if err != nil {
		return Result{}, err
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return Result{}, err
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
	case deadline == nil:
		return Result{"reactivated", q}, nil
	default:
		return Result{"snoozed", q}, nil
	}
}
