package notifications

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"kamacu/internal/inbox"
	"kamacu/internal/store"
)

// Exercise the actual persisted inputs produced by the notification fixtures,
// including failed calls and independently recorded chunks.
func packAndCheckInputs(t *testing.T, s *Service) map[string]string {
	t.Helper()
	rows, err := s.DB.Query(`SELECT id,processor_snapshot FROM notification_batches
		WHERE json_array_length(processor_snapshot,'$.tasks')>0`)
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		inputs[id] = raw
	}
	if err := rows.Err(); err != nil || len(inputs) == 0 {
		t.Fatal("expected saved task inputs", err)
	}

	var cursor int64
	for {
		cursor, err = store.PackNextNotificationSnapshot(t.Context(), s.DB, cursor)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for id, input := range inputs {
		var offset int
		if err := tx.QueryRow(`SELECT task_offset FROM notification_snapshots WHERE batch_id=?`, id).Scan(&offset); err != nil {
			t.Fatal("snapshot was not packed", id, err)
		}
		got, err := store.NotificationBatchSnapshot(t.Context(), tx, id)
		if err != nil || string(got) != input {
			t.Fatal("changed saved input", id, err)
		}
	}
	return inputs
}

func TestSnapshotPackingWaitsForModelFailureAndPublication(t *testing.T) {
	s, model, _, source := fixture(t)
	seed(t, s, source, event())
	if _, err := s.DB.Exec(`UPDATE tasks SET status='done',description='first input' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	expectUnpacked := func(status, description string) {
		t.Helper()
		if _, err := store.PackNextNotificationSnapshot(t.Context(), s.DB, 0); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("packer selected an in-flight batch", err)
		}
		var raw string
		if err := s.DB.QueryRow(`SELECT processor_snapshot FROM notification_batches WHERE status=?`, status).Scan(&raw); err != nil || !strings.Contains(raw, description) {
			t.Fatal("in-flight input was unavailable", status, err)
		}
	}
	model.respond = func(prompt string) (any, error) {
		expectUnpacked("running", "first input")
		if !strings.Contains(prompt, "first input") {
			t.Fatal("missing done task in model input")
		}
		return nil, errors.New("model unavailable")
	}
	first := processAgent(t, s)
	if first.Status != "failed" {
		t.Fatal(first)
	}
	if _, err := s.DB.Exec(`UPDATE tasks SET description='retry input' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if got := packAndCheckInputs(t, s)[first.ID]; !strings.Contains(got, "first input") {
		t.Fatal("failed batch lost its original task")
	}
	model.respond = func(prompt string) (any, error) {
		expectUnpacked("running", "retry input")
		if !strings.Contains(prompt, "retry input") || strings.Contains(prompt, "first input") {
			t.Fatal("wrong task version in retry")
		}
		return finalResponse(inputSnapshot(t, prompt), true), nil
	}
	published := 0
	s.Inbox.SetBeforePublish(func(context.Context, inbox.Question) error {
		published++
		expectUnpacked("completed", "retry input")
		return nil
	})
	second := processAgent(t, s)
	if second.Status != "completed" || first.ID == second.ID || published != 1 || len(model.prompts) != 2 {
		t.Fatal(second, published, len(model.prompts))
	}
	if got := packAndCheckInputs(t, s)[second.ID]; !strings.Contains(got, "retry input") {
		t.Fatal("retry input was not captured")
	}
}

func TestSnapshotWorkerBackfillsAfterRecovery(t *testing.T) {
	s, _, _, _ := fixture(t)
	if _, err := s.DB.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES('interrupted','running',1,1,'{"tasks":[{"id":1}]}')`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := s.Recover(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var packed bool
		if err := s.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM notification_snapshots WHERE batch_id='interrupted')`).Scan(&packed); err != nil {
			t.Fatal(err)
		}
		if packed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("notification service never packed the recovered failure")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLateModelResultCannotOverwriteRecoveredSnapshot(t *testing.T) {
	s, model, _, source := fixture(t)
	seed(t, s, source, event())
	var saved map[string]string
	model.respond = func(prompt string) (any, error) {
		// Simulate a result arriving after another process recovered the
		// interrupted run and packed its last durable input.
		if err := s.recoverNotificationBatches(t.Context()); err != nil {
			t.Fatal(err)
		}
		saved = packAndCheckInputs(t, s)
		return finalResponse(inputSnapshot(t, prompt), true), nil
	}
	batch := processAgent(t, s)
	if batch.Status != "failed" || batch.ActionCount != 0 || saved[batch.ID] == "" {
		t.Fatal(batch)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	got, err := store.NotificationBatchSnapshot(t.Context(), tx, batch.ID)
	if err != nil || string(got) != saved[batch.ID] {
		t.Fatal("late result changed the recovered input", err)
	}
}
