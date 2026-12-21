package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"kamacu/internal/notifications"
	"kamacu/internal/store"
)

func notificationRuleRoutes(mux *http.ServeMux, s *notifications.Service) {
	mux.HandleFunc("GET /api/notifications/usage", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Metrics.Snapshot()) })
	fail := func(w http.ResponseWriter, err error) {
		code := 400
		if errors.Is(err, notifications.ErrRulesChanged) {
			code = 409
		}
		writeError(w, code, err.Error())
	}
	mux.HandleFunc("GET /api/notifications/config", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Config(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, c)
	})
	mux.HandleFunc("PUT /api/notifications/config", func(w http.ResponseWriter, r *http.Request) {
		var c notifications.Config
		if !ruleDecode(w, r, &c) {
			return
		}
		c, err := s.SaveConfig(r.Context(), c)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, c)
	})
	mux.HandleFunc("POST /api/notifications/config/test", func(w http.ResponseWriter, r *http.Request) {
		err := s.TestModel(r.Context())
		if err != nil {
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		sets, err := s.RuleSets(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeArrayPage(w, r, sets)
	})
	mux.HandleFunc("GET /api/notifications/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		set, err := s.RuleSet(r.Context(), r.PathValue("id"))
		if err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, set)
	})
	mux.HandleFunc("PUT /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			FutureOnly bool                             `json:"future_only"`
			Base       int64                            `json:"base_revision"`
			Rules      []notifications.NotificationRule `json:"rules"`
		}
		if !ruleDecode(w, r, &body) {
			return
		}
		save := s.SaveRules
		if body.FutureOnly {
			save = s.SaveFutureRules
		}
		set, err := save(r.Context(), body.Base, body.Rules)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, set)
	})
	mux.HandleFunc("POST /api/notifications/rules/improvements", func(w http.ResponseWriter, r *http.Request) {
		var req notifications.RuleImprovementRequest
		if !ruleDecode(w, r, &req) {
			return
		}
		out, err := s.ImproveRules(r.Context(), req)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST /api/notifications/rules/previews", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID        string                           `json:"rule_set_id"`
			Events    []int64                          `json:"event_ids"`
			Rules     []notifications.NotificationRule `json:"rules"`
			ProjectID int64                            `json:"project_id"`
		}
		if !ruleDecode(w, r, &body) {
			return
		}
		out, err := s.QueueDraftPreview(r.Context(), body.ID, body.Events, body.Rules, body.ProjectID)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 202, out)
	})
	mux.HandleFunc("GET /api/notifications/rules/previews/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.RulePreview(r.Context(), r.PathValue("id"))
		if err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/notifications/batches/{id}", func(w http.ResponseWriter, r *http.Request) {
		details, err := notificationBatchDetails(r.Context(), s.DB, r.PathValue("id"), r.URL.Query().Get("input") == "1")
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, 404, "batch not found")
			return
		}
		if err != nil {
			writeError(w, 500, "could not read notification batch")
			return
		}
		writeJSON(w, 200, details)
	})
}

func notificationBatchDetails(ctx context.Context, db *sql.DB, id string, input bool) (map[string]any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var result, config, trace, status, activityMetrics, chunks string
	err = tx.QueryRowContext(ctx, `SELECT processor_result,processor_config,processor_trace,status,activity_metrics,
			(SELECT json_group_array(json_object(
				'id',chunk.id,'status',chunk.status,'error',chunk.error,'action_count',chunk.action_count,
				'notification_count',(SELECT count(*) FROM notification_batch_events e WHERE e.batch_id=chunk.id)
			) ORDER BY chunk.rowid) FROM notification_batches chunk WHERE chunk.parent_batch_id=notification_batches.id)
			FROM notification_batches WHERE id=?`, id).Scan(&result, &config, &trace, &status, &activityMetrics, &chunks)
	if err != nil {
		return nil, err
	}
	snapshot := []byte("{}")
	if input {
		snapshot, err = store.NotificationBatchSnapshot(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if !json.Valid(snapshot) {
			return nil, errors.New("invalid notification batch input")
		}
	}
	return map[string]any{"status": status, "snapshot": json.RawMessage(snapshot), "result": json.RawMessage(result), "config": json.RawMessage(config), "reads": json.RawMessage(trace), "activity_metrics": json.RawMessage(activityMetrics), "chunks": json.RawMessage(chunks)}, nil
}

func ruleDecode(w http.ResponseWriter, r *http.Request, target any) bool {
	// Up to 100 rules of 8000 bytes each, allowing JSON escape expansion.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 6<<20))
	if err != nil {
		writeError(w, 400, "request exceeds limits")
		return false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		writeError(w, 400, "request must be an object")
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid request")
		return false
	}
	return true
}
