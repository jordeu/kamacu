-- +goose Up
-- Each agent keeps its own startup prompt when the user switches agents.
-- Until the first save the assistant follows the default voice-capable agent.
CREATE TABLE assistant_settings (
    agent_id INTEGER PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    prompt TEXT NOT NULL,
    selected INTEGER NOT NULL CHECK (selected IN (0, 1))
);
CREATE UNIQUE INDEX assistant_selected ON assistant_settings(selected) WHERE selected = 1;

-- A conversation outlives each individual terminal. The UUID also isolates
-- working directories when switching agents or reusing a deleted agent ID.
CREATE TABLE assistant_conversations (
    id TEXT PRIMARY KEY NOT NULL,
    agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    engine TEXT NOT NULL,
    conversation_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (agent_id, engine)
);

-- A single selection follows the assistant across agent changes. NULL follows
-- global Always rules. An explicit empty list starts without library sources.
CREATE TABLE assistant_context (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    selection TEXT,
    instructions TEXT NOT NULL DEFAULT ''
);
INSERT INTO assistant_context(id) VALUES (1);

-- +goose Down
DROP TABLE assistant_context;
DROP TABLE assistant_conversations;
DROP TABLE assistant_settings;
