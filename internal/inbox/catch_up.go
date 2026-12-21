package inbox

import "context"

// CatchUp captures the pending queue in one read. The browser keeps this pass
// stable while replies, skips, and newly arriving messages change the live inbox.
func (s *Service) CatchUp(ctx context.Context) ([]Question, error) {
	return s.CatchUpPage(ctx, 0, 0)
}

// CatchUpPage limits the same queue for paged clients. Zero means no limit.
func (s *Service) CatchUpPage(ctx context.Context, limit, offset int) ([]Question, error) {
	if limit < 0 || offset < 0 {
		return nil, ErrInvalid
	}
	if limit == 0 {
		limit = -1
	}
	s.lockRead(ctx)
	defer s.mu.Unlock()
	conn, err := s.beginRead(ctx, true)
	if err != nil {
		return nil, err
	}
	defer conn.finish()
	return conn.questions(ctx, questionPage(visiblePending, "q.queue_position", "q.rowid", true), limit, offset)
}

// History follows explicit task associations (including notification links),
// never text matches. Anchor on the selected message's creation and insertion
// order so later updates and messages cannot leak into its earlier history.
func (s *Service) History(ctx context.Context, id string, offset int) (Page, error) {
	s.lockRead(ctx)
	defer s.mu.Unlock()
	page := Page{Items: []Question{}}
	if offset < 0 {
		return page, ErrInvalid
	}
	conn, err := s.beginRead(ctx, false)
	if err != nil {
		return page, err
	}
	defer conn.finish()
	var exists bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM inbox_questions WHERE id=?)`, id).Scan(&exists); err != nil {
		return page, err
	}
	if !exists {
		return page, ErrNotFound
	}
	const history = `WITH selected AS (
 SELECT task_id,origin,notification_id,notification_group,created_at,rowid AS insertion FROM inbox_questions WHERE id=?
), related AS (
 SELECT task_id FROM selected WHERE task_id IS NOT NULL
 UNION SELECT task_id FROM notification_task_links WHERE question_id=?
) `
	const earlier = `q.publishing=0 AND q.hidden=0
 AND (q.created_at,q.rowid)<(SELECT created_at,insertion FROM selected)
 AND EXISTS (SELECT 1 FROM selected current WHERE (
 q.task_id IN (SELECT task_id FROM related)
 OR EXISTS (SELECT 1 FROM notification_task_links link WHERE link.question_id=q.id AND link.task_id IN (SELECT task_id FROM related))
 OR (current.task_id IS NULL AND current.origin!='notification' AND q.task_id IS NULL AND q.origin!='notification')
 OR (current.origin='notification' AND q.origin='notification' AND (
 (current.notification_id IS NOT NULL AND q.notification_id=current.notification_id)
 OR (current.notification_group!='' AND q.notification_group=current.notification_group)))
 ))`
	page.Items, err = conn.questions(ctx, history+questionPage(earlier, "q.created_at", "q.rowid", false), id, id, 51, offset)
	if err != nil {
		return page, err
	}
	if len(page.Items) > 50 {
		page.Items = page.Items[:50]
		page.HasMore = true
	}
	return page, nil
}
