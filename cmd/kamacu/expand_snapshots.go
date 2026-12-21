package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/google/subcommands"

	"kamacu/internal/settings"
	"kamacu/internal/store"
)

type expandSnapshotsCmd struct{ db string }

func (expandSnapshotsCmd) Name() string { return "expand-notification-snapshots" }
func (expandSnapshotsCmd) Synopsis() string {
	return "Restore full notification inputs before downgrading an offline database"
}
func (expandSnapshotsCmd) Usage() string {
	return `kamacu expand-notification-snapshots --db PATH

Stop Kamacu and back up the database first. This reverses the notification
snapshot migration and requires room for the original JSON and SQLite journal.
`
}
func (c *expandSnapshotsCmd) SetFlags(f *flag.FlagSet) {
	f.StringVar(&c.db, "db", "", "existing offline Kamacu database")
}
func (c *expandSnapshotsCmd) Execute(ctx context.Context, f *flag.FlagSet, _ ...any) subcommands.ExitStatus {
	if c.db == "" || f.NArg() != 0 {
		fmt.Fprint(os.Stderr, c.Usage())
		return subcommands.ExitUsageError
	}
	path, err := settings.ExpandHome(c.db)
	if err == nil {
		err = store.RollbackNotificationSnapshots(ctx, path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return subcommands.ExitFailure
	}
	fmt.Println("Restored all notification batch inputs.")
	return subcommands.ExitSuccess
}
