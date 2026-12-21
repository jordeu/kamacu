package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestAntigravityMigrationPreservesCustomAgent(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "existing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 74); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agents (name,command) VALUES ('google antigravity','my-wrapper'),('Google Antigravity (built-in)','another')`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM agents WHERE engine='antigravity' AND command='agy' AND is_system=1 AND is_default=0 AND model_argument='--model {{model}}'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM agents WHERE engine='custom' AND name='google antigravity' AND command='my-wrapper'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
