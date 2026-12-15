-- +goose Up
ALTER TABLE projects ADD COLUMN automation_board_key TEXT NOT NULL DEFAULT '';
UPDATE projects SET automation_board_key=lower(hex(randomblob(16)));
-- +goose StatementBegin
CREATE TRIGGER init_automation_board_key AFTER INSERT ON projects WHEN NEW.automation_board_key=''
 BEGIN UPDATE projects SET automation_board_key=lower(hex(randomblob(16))) WHERE id=NEW.id; END;
-- +goose StatementEnd
ALTER TABLE inbox_agent_settings ADD COLUMN replies_paused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbox_agent_settings ADD COLUMN snooze_review_paused INTEGER NOT NULL DEFAULT 0;

-- A future-only edit preserves the policy already attached to existing work.
ALTER TABLE notification_rule_sets ADD COLUMN retained INTEGER NOT NULL DEFAULT 0;
ALTER TABLE notification_events ADD COLUMN captured_rules TEXT REFERENCES notification_rule_sets(id);
CREATE VIEW executable_notification_rules AS
 SELECT id FROM notification_rule_sets WHERE retained OR id=(SELECT active_set_id FROM notification_rule_state WHERE id=1);

-- Project scope is known only when every participating source and task agrees.
CREATE VIEW automation_message_boards AS
 SELECT q.id AS question_id,t.project_id FROM inbox_questions q JOIN tasks t ON t.id=q.task_id
 UNION ALL SELECT l.question_id,t.project_id FROM notification_task_links l JOIN tasks t ON t.id=l.task_id
 UNION ALL SELECT qe.question_id,COALESCE(p.id,0) FROM notification_question_events qe
 JOIN notification_events e ON e.id=qe.event_id
 LEFT JOIN projects p ON lower(p.github_repo)=lower(json_extract(e.payload,'$.repository'))
 UNION ALL SELECT q.id,COALESCE(p.id,0) FROM inbox_questions q
 JOIN notification_events e ON e.id=q.notification_id
 LEFT JOIN projects p ON lower(p.github_repo)=lower(json_extract(e.payload,'$.repository'))
 WHERE NOT EXISTS(SELECT 1 FROM notification_question_events qe WHERE qe.question_id=q.id);

CREATE VIEW automation_message_scope AS
 SELECT question_id,CASE WHEN min(project_id)=max(project_id) THEN min(project_id) ELSE 0 END AS project_id
 FROM automation_message_boards GROUP BY question_id;

ALTER TABLE notification_rule_previews ADD COLUMN draft_rules TEXT;
ALTER TABLE notification_card_plans ADD COLUMN batch_id TEXT REFERENCES notification_batches(id);
-- +goose Down
DROP TRIGGER init_automation_board_key;
ALTER TABLE projects DROP COLUMN automation_board_key;
ALTER TABLE notification_rule_previews DROP COLUMN draft_rules;
ALTER TABLE notification_card_plans DROP COLUMN batch_id;
DROP VIEW automation_message_scope;
DROP VIEW automation_message_boards;
DROP VIEW executable_notification_rules;
ALTER TABLE notification_events DROP COLUMN captured_rules;
ALTER TABLE notification_rule_sets DROP COLUMN retained;
ALTER TABLE inbox_agent_settings DROP COLUMN snooze_review_paused;
ALTER TABLE inbox_agent_settings DROP COLUMN replies_paused;
