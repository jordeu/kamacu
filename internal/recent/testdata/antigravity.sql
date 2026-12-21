CREATE TABLE conversation_summaries (
  conversation_id TEXT PRIMARY KEY, title TEXT, workspace_uris TEXT,
  last_modified_time DATETIME, step_count INTEGER DEFAULT 1,
  parent_conversation_id TEXT DEFAULT '', nesting_depth INTEGER DEFAULT 0,
  app_data_dir TEXT DEFAULT 'antigravity-cli'
);
