package store

import (
	"database/sql"
	"embed"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate applies all pending embedded migrations to db.
// Idempotent: goose's version table makes Up a no-op when current.
func Migrate(db *sql.DB) error {
	if err := configureMigrations(); err != nil {
		return err
	}
	return goose.Up(db, "migrations")
}

func configureMigrations() error {
	goose.SetBaseFS(migrationsFS)
	return goose.SetDialect("sqlite3") // dialect is "sqlite3", driver is "sqlite"
}
