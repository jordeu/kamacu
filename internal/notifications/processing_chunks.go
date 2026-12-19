package notifications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"kamacu/internal/diagnostics"
	"kamacu/internal/inbox"
)

const mutedBatchEvents = `SELECT e.id FROM notification_batch_events b
	JOIN notification_events e ON e.id=b.event_id WHERE b.batch_id=? AND e.muted`

// Muting archives every pending version for the repository. Look at the
// events themselves so a quick unmute cannot revive a frozen proposal.
func (s *Service) unmutedSubjects(ctx context.Context, batchID string, subjects []AgentSubject) ([]AgentSubject, error) {
	rows, err := s.DB.QueryContext(ctx, mutedBatchEvents, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	muted := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		muted[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var remaining []AgentSubject
	for _, sub := range subjects {
		count := 0
		for _, id := range sub.EventIDs {
			if muted[id] {
				count++
			}
		}
		if count == 0 {
			remaining = append(remaining, sub)
		} else if count != len(sub.EventIDs) {
			// A partial thread needs fresh evidence on the next run.
			return nil, inbox.ErrConflict
		}
	}
	return remaining, nil
}

// Each child's event revisions come from the original request. The child
// captures Inbox dependencies after earlier chunks have published their cards.
func (s *Service) startNotificationChunk(ctx context.Context, parentID, ruleSetID string, subjects []AgentSubject) (string, []RawNotification, error) {
	var ids []int64
	var events []RawNotification
	for _, sub := range subjects {
		ids = append(ids, sub.EventIDs...)
		events = append(events, sub.Notifications...)
	}
	id := uuid.NewString()
	now := time.Now().UnixMilli()
	err := s.journalWrite(ctx, "start_notification_chunk", func(c context.Context, tx *sql.Tx) error {
		row, err := tx.ExecContext(c, `INSERT INTO notification_batches(id,parent_batch_id,status,created_at,updated_at,rule_set_id,processor_config)
			SELECT ?,id,'running',?,?,?,processor_config FROM notification_batches WHERE id=? AND status='running'`, id, now, now, ruleSetID, parentID)
		if err = requireBatchRow(row, err); err != nil {
			return err
		}
		row, err = tx.ExecContext(c, `INSERT INTO notification_batch_events(batch_id,event_id,revision)
			SELECT ?,b.event_id,b.revision FROM notification_batch_events b JOIN notification_events e ON e.id=b.event_id
			WHERE b.batch_id=? AND b.event_id IN (SELECT value FROM json_each(?))
			AND e.raw_status='pending' AND e.raw_revision=b.revision`, id, parentID, mustJSON(ids))
		if err != nil {
			return err
		}
		n, err := row.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(len(ids)) {
			return fmt.Errorf("notifications changed during processing: %w", inbox.ErrConflict)
		}
		return inbox.CaptureNotificationBatchQuestions(c, tx, id)
	})
	return id, events, err
}

func (s *Service) processNotificationChunks(ctx context.Context, parentID string, snapshot AgentSnapshot, config Config, expected string, chunks ...[]AgentSubject) (runErr error) {
	// A user's answer or dismissal during evidence gathering invalidates the
	// original request for both policy-based and size-based splits.
	if _, err := s.Inbox.NotificationBatchQuestions(ctx, parentID); err != nil {
		return err
	}
	total, processed := 0, 0
	for _, sub := range snapshot.Subjects {
		total += len(sub.EventIDs)
	}
	defer func() {
		if runErr != nil {
			runErr = fmt.Errorf("Processed %d of %d notifications. %w", processed, total, runErr)
		}
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		metrics := notificationActivityMetrics(ctx, snapshot, nil)
		err := s.journalWrite(recordCtx, "finish_notification_chunks", func(c context.Context, tx *sql.Tx) error {
			status, message := "completed", ""
			if runErr != nil {
				status, message = "failed", runErr.Error()
			}
			row, err := tx.ExecContext(c, `UPDATE notification_batches SET status=?,error=?,updated_at=?,
				action_count=(SELECT COALESCE(sum(action_count),0) FROM notification_batches WHERE parent_batch_id=? AND status='completed'),
				activity_metrics=json_set(?, '$.lookups', COALESCE(json_extract(activity_metrics,'$.lookups'),0) +
					(SELECT COALESCE(sum(json_extract(activity_metrics,'$.lookups')),0) FROM notification_batches WHERE parent_batch_id=?))
				WHERE id=? AND status='running'`, status, message, time.Now().UnixMilli(), parentID, mustJSON(metrics), parentID, parentID)
			return requireBatchRow(row, err)
		})
		runErr = errors.Join(runErr, err)
	}()

	var firstFailure error
	for len(chunks) > 0 {
		if err := s.checkRuleSet(ctx, snapshot.Rules); err != nil {
			return err
		}
		if err := s.checkProcessingConfig(ctx, expected); err != nil {
			return err
		}
		part := snapshot
		part.Subjects, chunks = chunks[0], chunks[1:]
		if len(part.Subjects) == 0 {
			continue
		}
		part.Tasks = notificationChunkTasks(part.Subjects, snapshot.Tasks)
		groups, err := s.ruleGroups(ctx, part)
		if err != nil {
			return err
		}
		part.Rules = groups[0].rules
		id, events, err := s.startNotificationChunk(ctx, parentID, part.Rules.ID, part.Subjects)
		if err == nil {
			chunkCtx := diagnostics.WithGroup(ctx, diagnostics.Group{Kind: "batch", ID: id, StartedAt: time.Now()})
			chunkCtx, cancel := context.WithTimeout(chunkCtx, config.decisionTimeout())
			if err = s.loadNotificationHistory(chunkCtx, &part); err == nil {
				err = s.processSnapshot(chunkCtx, id, events, &part, config, expected)
			}
			cancel()
			if err == nil {
				processed += len(events)
				continue
			}
			if recordErr := s.failNotificationBatch(ctx, id, err); recordErr != nil {
				return errors.Join(err, recordErr)
			}
		}
		if errors.Is(err, inbox.ErrConflict) {
			remaining, filterErr := s.unmutedSubjects(ctx, parentID, part.Subjects)
			if filterErr != nil {
				return filterErr
			}
			if len(remaining) < len(part.Subjects) {
				chunks = append([][]AgentSubject{remaining}, chunks...)
				continue
			}
		}
		if errors.Is(err, errNotificationContextBudget) {
			left, right := splitNotificationSubjects(part.Subjects)
			if len(right) > 0 {
				chunks = append([][]AgentSubject{left, right}, chunks...)
				continue
			}
			err = fmt.Errorf("%w for a single thread (%s)", err, part.Subjects[0].Event.URL)
		}
		if firstFailure == nil {
			firstFailure = err
		}
	}
	return firstFailure
}

// Scope the frozen task catalog the same way as an independent request. A
// larger project's unrelated task details should not fill every chunk.
func notificationChunkTasks(subjects []AgentSubject, tasks []AgentTask) []AgentTask {
	projectByTask := make(map[int64]int64, len(tasks))
	for _, task := range tasks {
		projectByTask[task.ID] = task.ProjectID
	}
	projects := make(map[int64]bool)
	includeOpenTasks := false
	for _, sub := range subjects {
		includeOpenTasks = includeOpenTasks || sub.ProjectID == 0
		if sub.ProjectID > 0 {
			projects[sub.ProjectID] = true
		}
		for _, work := range sub.Event.RelatedWork {
			if project, ok := projectByTask[work.Link.TaskID]; ok {
				projects[project] = true
			}
		}
	}
	result := []AgentTask{}
	for _, task := range tasks {
		if projects[task.ProjectID] || (includeOpenTasks && task.Status != "done") {
			result = append(result, task)
		}
	}
	return result
}

// A restart can interrupt the parent after a child has committed. Preserve
// that result and recover the parent from the durable child publications.
func (s *Service) recoverNotificationBatches(ctx context.Context) error {
	now := time.Now().UnixMilli()
	return s.journalWrite(ctx, "recover_notification_batches", func(c context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(c, `WITH progress AS MATERIALIZED (
			SELECT parent.id,
				(SELECT count(*) FROM notification_batch_events b JOIN notification_events e ON e.id=b.event_id
				 WHERE b.batch_id=parent.id AND NOT e.muted) AS total,
				(SELECT count(DISTINCT e.event_id) FROM notification_batches done JOIN notification_batch_events e ON e.batch_id=done.id
				 WHERE done.parent_batch_id=parent.id AND done.status='completed') AS processed,
				(SELECT COALESCE(sum(action_count),0) FROM notification_batches done WHERE done.parent_batch_id=parent.id AND done.status='completed') AS actions
			FROM notification_batches parent WHERE parent.status='running'
			AND EXISTS(SELECT 1 FROM notification_batches child WHERE child.parent_batch_id=parent.id)
		)
		UPDATE notification_batches AS parent
		SET status=CASE WHEN progress.processed=progress.total THEN 'completed' ELSE 'failed' END,
			error=CASE WHEN progress.processed=progress.total THEN '' ELSE
				format('Processing was interrupted after %d of %d notifications.',progress.processed,progress.total) END,
			action_count=progress.actions,updated_at=?
		FROM progress WHERE progress.id=parent.id`, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(c, `UPDATE notification_batches SET status='failed',
			error='Processing was interrupted. Notifications remain pending; start processing again.',updated_at=? WHERE status='running'`, now)
		return err
	})
}

// When a set exceeds the rendered context budget, bisect at project boundaries
// first. Only bisect a single project when it cannot fit by itself.
func splitNotificationSubjects(subjects []AgentSubject) ([]AgentSubject, []AgentSubject) {
	projects := groupNotificationSubjects(subjects, func(sub AgentSubject) string {
		if sub.ProjectID > 0 {
			return strconv.FormatInt(sub.ProjectID, 10)
		}
		return "repo:" + strings.ToLower(sub.Event.Repository)
	})
	if len(projects) > 1 {
		return joinNotificationSubjects(projects[:len(projects)/2]), joinNotificationSubjects(projects[len(projects)/2:])
	}
	threads := groupNotificationSubjects(subjects, func(sub AgentSubject) string {
		if sub.Event.URL != "" {
			return sub.Event.URL
		}
		return subjectKey("", sub.Event)
	})
	if len(threads) <= 1 {
		return subjects, nil
	}
	return joinNotificationSubjects(threads[:len(threads)/2]), joinNotificationSubjects(threads[len(threads)/2:])
}

func groupNotificationSubjects(subjects []AgentSubject, key func(AgentSubject) string) [][]AgentSubject {
	var groups [][]AgentSubject
	index := map[string]int{}
	for _, sub := range subjects {
		k := key(sub)
		i, ok := index[k]
		if !ok {
			i = len(groups)
			index[k] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], sub)
	}
	return groups
}

func joinNotificationSubjects(groups [][]AgentSubject) []AgentSubject {
	var result []AgentSubject
	for _, group := range groups {
		result = append(result, group...)
	}
	return result
}
