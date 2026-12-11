package api

import (
	"database/sql"
	"net/http"
	"strconv"
)

// One row per Inbox handoff. Its source, rule assessment, and delivery refer to
// the same message even when both automations participated.
func automationActivityRoute(mux *http.ServeMux, db *sql.DB) {
	type entry struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		Origin       string `json:"origin"`
		Assessment   string `json:"assessment"`
		Reason       string `json:"reason"`
		Status       string `json:"status"`
		AnswerSource string `json:"answer_source"`
		Delivery     string `json:"delivery"`
		BatchID      string `json:"batch_id,omitempty"`
		At           int64  `json:"at"`
	}
	mux.HandleFunc("GET /api/automations/activity", func(w http.ResponseWriter, r *http.Request) {
		board, offset := int64(0), 0
		var err error
		if raw := r.URL.Query().Get("project_id"); raw != "" {
			board, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || board < 0 {
				writeError(w, 400, "invalid board")
				return
			}
		}
		if raw := r.URL.Query().Get("offset"); raw != "" {
			offset, err = strconv.Atoi(raw)
			if err != nil || offset < 0 {
				writeError(w, 400, "invalid offset")
				return
			}
		}
		rows, err := db.QueryContext(r.Context(), `SELECT q.id,COALESCE(NULLIF(q.summary,''),q.question),q.origin,
        COALESCE(d.outcome,''),COALESCE(NULLIF(d.error,''),json_extract(d.decision,'$.reason'),''),
        CASE WHEN q.status='pending' AND q.snoozed_until IS NOT NULL THEN 'snoozed' ELSE q.status END,q.answer_source,COALESCE(run.state,NULLIF(q.delivery_status,''),''),max(q.updated_at,coalesce(run.updated_at,0)) AS activity_time,COALESCE((SELECT p.batch_id FROM notification_card_plans p WHERE p.question_id=q.id),'')
        FROM inbox_questions q LEFT JOIN notification_runs run ON run.id=q.id
        LEFT JOIN inbox_agent_decisions d ON d.id=(SELECT id FROM inbox_agent_decisions WHERE question_id=q.id ORDER BY question_revision DESC LIMIT 1)
        WHERE q.publishing=0 AND q.hidden=0 AND (q.origin='notification' OR d.id IS NOT NULL)
        AND (?=0 OR EXISTS(SELECT 1 FROM automation_message_scope WHERE question_id=q.id AND project_id=?))
        ORDER BY activity_time DESC,q.id LIMIT 31 OFFSET ?`, board, board, offset)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		defer rows.Close()
		items := []entry{}
		for rows.Next() {
			var e entry
			if err := rows.Scan(&e.ID, &e.Title, &e.Origin, &e.Assessment, &e.Reason, &e.Status, &e.AnswerSource, &e.Delivery, &e.At, &e.BatchID); err != nil {
				writeError(w, 500, err.Error())
				return
			}
			items = append(items, e)
		}
		if err := rows.Err(); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		more := len(items) > 30
		if more {
			items = items[:30]
		}
		writeJSON(w, 200, map[string]any{"items": items, "has_more": more})
	})
}
