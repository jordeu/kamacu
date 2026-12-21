package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"kamacu/internal/diagnostics"
	"kamacu/internal/inbox"
)

func (s *Service) processNext(ctx context.Context) error {
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM notification_batches WHERE status='queued' AND parent_batch_id IS NULL ORDER BY created_at LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE notification_batches SET status='running',updated_at=? WHERE id=? AND status='queued'`, time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return nil
	}
	err = s.processBatch(ctx, id)
	if err != nil {
		return s.failNotificationBatch(ctx, id, err)
	}
	return nil
}

func (s *Service) failNotificationBatch(ctx context.Context, id string, failure error) error {
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	return s.journalWrite(recordCtx, "batch_failure", func(c context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(c, `UPDATE notification_batches SET status='failed',error=?,updated_at=? WHERE id=? AND status='running'`, failure.Error(), time.Now().UnixMilli(), id)
		return err
	})
}
func (s *Service) batchEvents(ctx context.Context, id string) ([]RawNotification, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id,e.source_id,s.name,e.raw_status,e.raw_revision,e.created_at,e.payload,e.force_replay,COALESCE(e.captured_rules,''),e.muted FROM notification_batch_events b JOIN notification_events e ON e.id=b.event_id JOIN notification_sources s ON s.id=e.source_id WHERE b.batch_id=? ORDER BY e.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawNotification{}
	for rows.Next() {
		var r RawNotification
		var payload string
		if err = rows.Scan(&r.ID, &r.SourceID, &r.SourceName, &r.Status, &r.Revision, &r.CreatedAt, &payload, &r.ForceReplay, &r.CapturedRules, &r.Muted); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(payload), &r.Event); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) processBatch(ctx context.Context, id string) (resultErr error) {
	start := time.Now()
	ctx = diagnostics.WithGroup(ctx, diagnostics.Group{Kind: "batch", ID: id, StartedAt: start})
	ctx = withNotificationRun(ctx, id)
	s.setProcessingStage(ctx, "preparing", 0)
	defer func() {
		slog.Info("notification batch finished", "batch", id, "duration_ms", time.Since(start).Milliseconds(), "error", resultErr)
	}()
	run, cancel, config, err := s.decisionContext(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	requestCtx := ctx
	ctx = run
	var captured string
	if err = s.DB.QueryRowContext(ctx, `SELECT processor_config FROM notification_batches WHERE id=?`, id).Scan(&captured); err != nil {
		return err
	}
	profile, err := s.notificationProfile(ctx)
	if err != nil {
		return err
	}
	expected := mustJSON(map[string]any{"settings": config, "profile": profile})
	if captured != expected {
		return ErrRulesChanged
	}
	rules, err := s.batchRuleSet(ctx, id)
	if err != nil {
		return err
	}
	if err = s.checkRuleSet(ctx, rules); err != nil {
		return err
	}
	events, err := s.batchEvents(ctx, id)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return ErrNoPending
	}
	// A mute can arrive between queuing the batch and starting the worker.
	// Keep its original membership for history, but only enrich live inputs.
	originalCount := len(events)
	events = slices.DeleteFunc(events, func(e RawNotification) bool { return e.Muted })
	if len(events) == 0 {
		return s.processNotificationChunks(requestCtx, id, AgentSnapshot{}, config, expected)
	}
	if _, err = s.Inbox.NotificationBatchQuestions(ctx, id); err != nil {
		return err
	}
	snapshot, err := s.agentSnapshot(ctx, events, rules)
	if err != nil {
		return err
	}

	groups, err := s.ruleGroups(ctx, snapshot)
	if err != nil {
		return err
	}
	if len(events) != originalCount || len(groups) > 1 || groups[0].rules.ID != snapshot.Rules.ID {
		var chunks [][]AgentSubject
		for _, group := range groups {
			chunks = append(chunks, group.subjects)
		}
		return s.processNotificationChunks(withNotificationModelConfig(requestCtx, config, profile), id, snapshot, config, expected, chunks...)
	}
	snapshot.Rules = groups[0].rules
	err = s.processSnapshot(ctx, id, events, &snapshot, config, expected)
	if errors.Is(err, inbox.ErrConflict) {
		// A proposal can group several repositories. Reassess the unaffected
		// threads together instead of publishing parts of a stale proposal.
		remaining, filterErr := s.unmutedSubjects(ctx, id, snapshot.Subjects)
		if filterErr != nil {
			return filterErr
		}
		if len(remaining) < len(snapshot.Subjects) {
			return s.processNotificationChunks(withNotificationModelConfig(requestCtx, config, profile), id, snapshot, config, expected, remaining)
		}
	}
	if !errors.Is(err, errNotificationContextBudget) {
		return err
	}
	left, right := splitNotificationSubjects(snapshot.Subjects)
	if len(right) == 0 {
		return fmt.Errorf("%w for a single thread", err)
	}
	return s.processNotificationChunks(withNotificationModelConfig(requestCtx, config, profile), id, snapshot, config, expected, left, right)
}

func (s *Service) processSnapshot(ctx context.Context, id string, events []RawNotification, snapshot *AgentSnapshot, config Config, expected string) error {
	var priorMetrics map[string]int64
	if run, ok := ctx.Value(notificationRunKey{}).(*notificationRun); ok && run.batchID != id {
		priorMetrics = run.metrics()
	}
	s.setProcessingStage(ctx, "building_context", 0)
	snapshotJSON := mustJSON(snapshot)
	if err := s.journalWrite(ctx, "batch_snapshot", func(c context.Context, tx *sql.Tx) error {
		// Avoid sending a thread to the model if it was muted while we
		// fetched evidence. Publication also verifies the original revisions.
		result, e := tx.ExecContext(c, `UPDATE notification_batches SET processor_snapshot=?
			WHERE id=? AND status='running' AND NOT EXISTS (`+mutedBatchEvents+`)`, snapshotJSON, id, id)
		return requireBatchRow(result, e)
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return inbox.ErrConflict
		}
		return fmt.Errorf("could not save notification input before model processing: %w", err)
	}
	turn, trace, err := s.runNotificationAgentWithUpdates(ctx, snapshot, config, true)
	s.setProcessingStage(ctx, "saving", 0)
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer recordCancel()
	// Serialize once and retry persistence of the exact completed response. A
	// storage retry never repeats model generation or publishes duplicate cards.
	snapshotJSON, resultJSON, traceJSON := mustJSON(snapshot), mustJSON(turn), mustJSON(trace)
	activityMetrics := notificationActivityMetrics(ctx, *snapshot, trace)
	for key, value := range priorMetrics {
		activityMetrics[key] -= value
	}
	if recordErr := s.journalWrite(recordCtx, "batch_result", func(c context.Context, tx *sql.Tx) error {
		result, e := tx.ExecContext(c, `UPDATE notification_batches SET processor_snapshot=?,processor_result=?,processor_trace=?,activity_metrics=?
			WHERE id=? AND status='running'`, snapshotJSON, resultJSON, traceJSON, mustJSON(activityMetrics), id)
		return requireBatchRow(result, e)
	}); recordErr != nil {
		if err != nil {
			if errors.Is(err, errNotificationContextBudget) {
				return fmt.Errorf("could not save diagnostics after %v: %w", err, recordErr)
			}
			return errors.Join(fmt.Errorf("notification decision processing failed: %w", err), fmt.Errorf("could not save notification failure diagnostics; notifications remain pending: %w", recordErr))
		}
		return fmt.Errorf("could not save notification model results; notifications remain pending: %w", recordErr)
	}

	if err != nil {
		return err
	}
	actions, refs, decisions, err := s.agentActions(ctx, *snapshot, turn)
	if err != nil {
		return err
	}
	if err = s.checkRuleSet(ctx, snapshot.Rules); err != nil {
		return err
	}
	if err = s.checkProcessingConfig(ctx, expected); err != nil {
		return err
	}
	checkedSources := map[string]bool{}
	for _, event := range events {
		if checkedSources[event.SourceID] {
			continue
		}
		checkedSources[event.SourceID] = true
		if err = s.sourceEnabled(ctx, event.SourceID); err != nil {
			return err
		}
		source, err := scanSource(s.DB.QueryRowContext(ctx, `SELECT `+sourceColumns+` FROM notification_sources WHERE id=?`, event.SourceID))
		if err != nil {
			return err
		}
		if err = s.checkIdentity(ctx, source); err != nil {
			return err
		}
	}

	s.setProcessingStage(ctx, "publishing", 0)
	return s.Inbox.ApplyNotificationBatch(ctx, id, actions, refs, decisions...)
}

func (s *Service) checkProcessingConfig(ctx context.Context, expected string) error {
	freshConfig, err := s.Config(ctx)
	if err != nil {
		return err
	}
	freshProfile, err := s.notificationProfile(context.WithValue(ctx, notificationProfileKey{}, nil))
	if err != nil {
		return err
	}
	if mustJSON(map[string]any{"settings": freshConfig, "profile": freshProfile}) != expected {
		return ErrRulesChanged
	}
	return nil
}

// An UPDATE of a missing batch is not a successful durable recording.
func requireBatchRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return sql.ErrNoRows
	}
	return nil
}
