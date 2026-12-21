package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/subcommands"
	"github.com/pressly/goose/v3"

	"kamacu/internal/store"
)

func TestExpandNotificationSnapshotsRequiresOfflineDatabase(t *testing.T) {
	run := func(args ...string) subcommands.ExitStatus {
		t.Helper()
		var cmd expandSnapshotsCmd
		flags := flag.NewFlagSet(cmd.Name(), flag.ContinueOnError)
		cmd.SetFlags(flags)
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		return cmd.Execute(t.Context(), flags)
	}
	if run() != subcommands.ExitUsageError {
		t.Fatal("expected an explicit database path")
	}
	path := filepath.Join(t.TempDir(), "snapshots.db")
	if run("--db", path) != subcommands.ExitFailure {
		t.Fatal("accepted a missing database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a new database", err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(db, "migrations", 77); err != nil {
		t.Fatal(err)
	}
	const input = `{"tasks":[{"id":42, "title":"old"}]}`
	if _, err := db.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES('saved','completed',1,1,?)`, input); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PackNextNotificationSnapshot(t.Context(), db, 0); err != nil {
		t.Fatal(err)
	}
	if run("--db", path) != subcommands.ExitFailure {
		t.Fatal("accepted a database still open by the server")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if run("--db", path) != subcommands.ExitSuccess {
		t.Fatal("failed to restore a packed batch")
	}
	if run("--db", path) != subcommands.ExitFailure {
		t.Fatal("second downgrade would undo an unrelated migration")
	}
	legacy, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	var got string
	if err := legacy.QueryRow(`SELECT processor_snapshot FROM notification_batches WHERE id='saved'`).Scan(&got); err != nil || got != input {
		t.Fatalf("legacy reader got %q: %v", got, err)
	}
}
