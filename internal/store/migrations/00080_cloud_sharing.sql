-- +goose Up
-- The host selects a single server. Sessions stay in a private host file.
CREATE TABLE cloud_settings (
  id INTEGER PRIMARY KEY CHECK(id=1),
  server_url TEXT NOT NULL
);

-- Optional local labels for the active account's online inventory. Keep
-- them across task deletion. No bearer URLs, credentials or email addresses.
CREATE TABLE cloud_artifact_sources (
  scope TEXT NOT NULL,
  id TEXT NOT NULL,
  task_id INTEGER NOT NULL,
  artifact_id TEXT NOT NULL,
  title TEXT NOT NULL,
  revision TEXT NOT NULL,
  PRIMARY KEY(scope, id)
);

-- +goose Down
DROP TABLE cloud_artifact_sources;
DROP TABLE cloud_settings;
