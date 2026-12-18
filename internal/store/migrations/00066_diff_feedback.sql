-- +goose Up
-- Only the last submitted review is needed. Unsent drafts stay in the tab.
CREATE TABLE diff_feedback (
    task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    checkpoint TEXT NOT NULL
);

-- +goose Down
DROP TABLE diff_feedback;
