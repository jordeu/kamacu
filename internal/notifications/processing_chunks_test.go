package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

func TestOversizedNotificationRunProcessesIndependentChunks(t *testing.T) {
	for _, mode := range []string{"success", "no lookups", "model failure", "oversized thread"} {
		t.Run(mode, func(t *testing.T) {
			s, model, _, source := fixture(t)
			ctx := context.Background()
			config, err := s.Config(ctx)
			if err != nil {
				t.Fatal(err)
			}
			config.ContextBytes = 64000
			const unrelatedTask = "Task details from the other project. "
			if mode == "no lookups" {
				config.MaxReads = 0
				config.ContextBytes = 80000
				if _, err := s.DB.Exec(`UPDATE tasks SET description=? WHERE id=2`, strings.Repeat(unrelatedTask, 500)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.SaveConfig(ctx, config); err != nil {
				t.Fatal(err)
			}
			first := event()
			firstSize := 11000
			if mode == "oversized thread" {
				firstSize = 40000
			}
			first = chunkTestActivity(t, s, source, first, 1, firstSize)
			const background = "The PR description contains a separate request."
			first.Evidence = append(first.Evidence, SubjectEvidence{ID: "description", Text: background, Complete: true})
			firstID := seed(t, s, source, first)
			other := event()
			other.ExternalID, other.Repository, other.URL = "other", "acme/other", "https://github.com/acme/other/pull/7"
			other = chunkTestActivity(t, s, source, other, 2, 14000)
			otherID := seed(t, s, source, other)
			first.Version = "v2"
			firstRepeatID := seed(t, s, source, first)
			third := event()
			third.ExternalID, third.URL = "third", "https://github.com/acme/repo/pull/9"
			third = chunkTestActivity(t, s, source, third, 3, 11000)
			thirdID := seed(t, s, source, third)

			request, err := s.RequestProcessing(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var batches [][]int64
			model.respond = func(prompt string) (any, error) {
				part := chunkTestSnapshot(t, prompt, config.ContextBytes)
				var ids []int64
				for _, sub := range part.Subjects {
					ids = append(ids, sub.EventIDs...)
				}
				slices.Sort(ids)
				batches = append(batches, ids)
				if mode == "no lookups" && slices.Contains(ids, firstID) {
					if !strings.Contains(prompt, background) || strings.Contains(prompt, unrelatedTask) {
						t.Fatal("expected full source evidence and the selected project's tasks with lookups disabled")
					}
				}
				repeated, err := s.RequestProcessing(ctx)
				if err != nil || repeated.ID != request.ID || repeated.NotificationCount != 4 {
					t.Fatalf("concurrent request did not return the full active run: %+v, %v", repeated, err)
				}
				if mode == "model failure" && slices.Contains(ids, firstID) {
					return nil, errors.New("model unavailable for this chunk")
				}
				out := finalResponse(part, true)
				for i, sub := range part.Subjects {
					for _, ref := range sub.Event.ActivityDelta.Activities {
						out.Decisions[i].ActivityRefs = append(out.Decisions[i].ActivityRefs, ref.Ref)
					}
				}
				return out, nil
			}
			if err := s.processNext(ctx); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(ctx)
			if err != nil || status.Processing == nil || status.Processing.ID != request.ID {
				t.Fatalf("status lost the full run: %+v, %v", status, err)
			}
			firstBatch := []int64{firstID, firstRepeatID, thirdID}
			expectedPending, expectedProcessedActivity, expectedActions, expectedStatus := 0, 3, 2, "completed"
			switch mode {
			case "oversized thread":
				firstBatch = []int64{thirdID}
				expectedPending, expectedProcessedActivity, expectedStatus = 2, 2, "failed"
			case "model failure":
				expectedPending, expectedProcessedActivity, expectedActions, expectedStatus = 3, 1, 1, "failed"
			}
			if len(batches) != 2 || !slices.Equal(batches[0], firstBatch) || !slices.Equal(batches[1], []int64{otherID}) {
				t.Fatalf("expected project grouping and whole threads in two fitting calls, got %v", batches)
			}
			if status.PendingCount != expectedPending || status.Processing.Status != expectedStatus || status.Processing.ActionCount != expectedActions {
				t.Fatalf("unexpected run outcome: %+v", status.Processing)
			}
			var acknowledged, parentAcknowledged int
			if err := s.DB.QueryRow(`SELECT count(processed_batch_id),
				count(CASE WHEN processed_batch_id=? THEN 1 END) FROM notification_activity_versions`, request.ID).Scan(&acknowledged, &parentAcknowledged); err != nil {
				t.Fatal(err)
			}
			if acknowledged != expectedProcessedActivity || parentAcknowledged != 0 {
				t.Fatalf("incorrect activity acknowledgement: %d processed, %d by parent", acknowledged, parentAcknowledged)
			}
			var firstStatus, otherStatus string
			if err := s.DB.QueryRow(`SELECT (SELECT raw_status FROM notification_events WHERE id=?),
				(SELECT raw_status FROM notification_events WHERE id=?)`, firstID, otherID).Scan(&firstStatus, &otherStatus); err != nil {
				t.Fatal(err)
			}
			if otherStatus != "archived" || (firstStatus == "pending") != (expectedPending > 0) {
				t.Fatalf("incorrect raw statuses: first=%s other=%s", firstStatus, otherStatus)
			}
			if s.Providers["github"].(*fakeProvider).enrichCalls != 3 {
				t.Fatal("splitting refetched frozen GitHub evidence")
			}
			if inputs := packAndCheckInputs(t, s); len(inputs) < 2 {
				t.Fatal("expected independently stored chunk inputs")
			}
			// Simulate a restart after child publication but before the full
			// run summary was written.
			if _, err := s.DB.Exec(`UPDATE notification_batches SET status='running',error='',action_count=0 WHERE id=?`, request.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			recovered, err := s.Status(ctx)
			if err != nil || recovered.Processing == nil || recovered.Processing.Status != expectedStatus ||
				recovered.Processing.ActionCount != expectedActions || recovered.PendingCount != expectedPending {
				t.Fatalf("recovery lost committed chunks: %+v, %v", recovered, err)
			}
		})
	}
}

func chunkTestActivity(t *testing.T, s *Service, source Source, event Event, id int64, size int) Event {
	t.Helper()
	event.ActivityDelta = &store.NotificationDelta{
		Complete: true, SourceID: source.ID, SubjectURL: event.URL, ScanID: id,
		Activities: []store.NotificationActivityRef{{ID: id, Revision: 1, Ref: "A" + formatID(id) + "/V1"}},
	}
	event.Evidence = []SubjectEvidence{{ID: "original", ActivityRef: event.ActivityDelta.Activities[0].Ref, Text: strings.Repeat("x", size), Complete: true}}
	for _, row := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO notification_activity_subjects(source_id, subject_url, account) VALUES(?,?,'alice')`, []any{source.ID, event.URL}},
		{`INSERT INTO notification_activities(id,source_id,subject_url,resource_url,kind,digest,revision) VALUES(?,?,?,?,'comment','digest',1)`, []any{id, source.ID, event.URL, event.URL + "#comment"}},
		{`INSERT INTO notification_activity_versions(activity_id,revision,digest,payload,context_only,fetched_at) VALUES(?,1,'digest','{}',0,1)`, []any{id}},
		{`INSERT INTO notification_activity_scans(id,source_id,subject_url,started_at,complete,manifest,history_ceiling) VALUES(?,?,?,'2026-11-12',1,?,1)`, []any{id, source.ID, event.URL, mustJSON(event.ActivityDelta.Activities)}},
	} {
		if _, err := s.DB.Exec(row.query, row.args...); err != nil {
			t.Fatal(err)
		}
	}
	return event
}

func chunkTestSnapshot(t *testing.T, prompt string, budget int) AgentSnapshot {
	t.Helper()
	if len(prompt) > budget {
		t.Fatalf("model input exceeded configured limit: %d", len(prompt))
	}
	_, raw, _ := strings.Cut(prompt, "\nBATCH:\n")
	raw, _, _ = strings.Cut(raw, "\nREAD-ONLY TOOLS:\n")
	var compact struct {
		Subjects []struct {
			AgentSubject
			URL              string                   `json:"url"`
			ActivityEvidence []SubjectEvidence        `json:"activity_evidence"`
			ActivityDelta    *store.NotificationDelta `json:"activity_delta"`
		} `json:"subjects"`
	}
	if err := json.Unmarshal([]byte(raw), &compact); err != nil {
		t.Fatal(err)
	}
	var part AgentSnapshot
	for _, sub := range compact.Subjects {
		if sub.Event.ActivityDelta == nil {
			sub.Event.URL, sub.Event.Evidence, sub.Event.ActivityDelta = sub.URL, sub.ActivityEvidence, sub.ActivityDelta
		}
		if len(sub.Event.Evidence) == 0 || sub.Event.ActivityDelta == nil {
			t.Fatalf("missing required thread evidence for %v", sub.EventIDs)
		}
		part.Subjects = append(part.Subjects, sub.AgentSubject)
	}
	return part
}

func TestChangedInboxDependencyStopsPolicySplitBeforeFirstChunk(t *testing.T) {
	s, model, _, source := fixture(t)
	ctx := context.Background()
	id := seed(t, s, source, event())
	q := publish(t, s, id)
	parent, err := s.RequestProcessing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := s.batchRuleSet(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := s.batchEvents(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.agentSnapshot(ctx, events, rules)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Inbox.Dismiss(ctx, q.ID, q.Revision); err != nil {
		t.Fatal(err)
	}
	err = s.processNotificationChunks(ctx, parent.ID, snapshot, Config{}, "", snapshot.Subjects)
	if !errors.Is(err, inbox.ErrConflict) || len(model.prompts) != 0 {
		t.Fatal(err, model.prompts)
	}
}
