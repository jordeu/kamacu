package inbox

import (
	"context"
	"fmt"
	"time"
)

// PendingItem omits decision context, options and terminal evidence. Fetch the
// current question and revision before deciding whether to reply.
type PendingItem struct {
	ID          string `json:"id"`
	Revision    int64  `json:"revision"`
	Summary     string `json:"summary"`
	TaskID      int64  `json:"task_id"`
	TaskTitle   string `json:"task_title"`
	ProjectID   int64  `json:"project_id"`
	ProjectName string `json:"project_name"`
	SourceName  string `json:"source_name,omitempty"`
}

type Changes struct {
	Changed    bool          `json:"changed"`
	NextCursor int64         `json:"next_cursor"`
	Items      []PendingItem `json:"items"`
}

const visibleToMonitor = visiblePending + ` AND (?='' OR (q.session_id!=? AND q.created_session_id!=?))`

// PendingQuestion rechecks the same visibility predicate at read time. A
// resource URI can outlive its entry in the list.
func (s *Service) PendingQuestion(ctx context.Context, id, session string) (Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Question{}, err
	}
	return scan(s.db.QueryRowContext(ctx, selectQuestion+`WHERE q.id=? AND `+visibleToMonitor, id, session, session, session))
}

// WaitForChange returns the latest visible version of each changed message.
// Resource subscribers need a complete snapshot on removals as well as additions.
func (s *Service) WaitForChange(ctx context.Context, session string, since int64, wait time.Duration, snapshot bool) (Changes, error) {
	if since < 0 || wait < 0 || wait > 300*time.Second {
		return Changes{}, fmt.Errorf("%w: invalid inbox cursor or wait duration", ErrInvalid)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		page, ch, err := s.pendingChanges(ctx, session, since, snapshot)
		if err != nil || page.Changed || wait == 0 {
			return page, err
		}
		select {
		case <-ctx.Done():
			return Changes{}, ctx.Err()
		case <-s.ctx.Done():
			return Changes{}, context.Canceled
		case <-timer.C:
			// Return the cursor from the last read. A concurrent arrival will
			// still be after that cursor on the next call.
			return page, nil
		case <-ch:
			since = page.NextCursor
		}
	}
}

func (s *Service) pendingChanges(ctx context.Context, session string, since int64, snapshot bool) (Changes, <-chan struct{}, error) {
	// Capture the wake-up channel under the same lock as the read. No locks
	// or database connections are held while the request waits.
	s.mu.Lock()
	defer s.mu.Unlock()
	page := Changes{Items: []PendingItem{}}
	if err := s.reconcile(ctx); err != nil {
		return page, nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT seq FROM inbox_change_clock`).Scan(&page.NextCursor); err != nil {
		return page, nil, err
	}
	if since > page.NextCursor {
		return page, nil, fmt.Errorf("%w: inbox cursor is ahead of this database", ErrInvalid)
	}
	if since == page.NextCursor {
		return page, s.changed, nil
	}
	const pageSize = 50
	query := `SELECT q.change_seq,q.id,q.revision,q.summary,COALESCE(q.task_id,0),
		CASE WHEN q.origin='notification' THEN '' ELSE COALESCE(t.title,'Scratchpad') END,
		COALESCE(t.project_id,0),COALESCE(p.name,''),q.source_name
		FROM inbox_questions q LEFT JOIN tasks t ON t.id=q.task_id
		LEFT JOIN projects p ON p.id=t.project_id
		WHERE ` + visibleToMonitor
	args := []any{session, session, session}
	if snapshot {
		query += ` ORDER BY q.queue_position,q.rowid`
	} else {
		query += ` AND q.change_seq>? AND q.change_seq<=? ORDER BY q.change_seq LIMIT ?`
		args = append(args, since, page.NextCursor, pageSize)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, nil, err
	}
	defer rows.Close()
	var seq int64
	for rows.Next() {
		var item PendingItem
		if err := rows.Scan(&seq, &item.ID, &item.Revision, &item.Summary, &item.TaskID, &item.TaskTitle, &item.ProjectID, &item.ProjectName, &item.SourceName); err != nil {
			return page, nil, err
		}
		page.Items = append(page.Items, item)
	}
	if !snapshot && len(page.Items) == pageSize {
		page.NextCursor = seq
	}
	page.Changed = snapshot || len(page.Items) > 0
	return page, s.changed, rows.Err()
}
