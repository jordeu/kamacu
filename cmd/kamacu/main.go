package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/subcommands"

	"kamacu/internal/isolation"
	"kamacu/internal/session"
)

// version is injected at build time by goreleaser
// (-ldflags "-X main.version={{.Version}}"); plain `go build` yields "dev".
var version = "dev"

// printVersion writes the version string for the --version flag.
func printVersion(w io.Writer) {
	fmt.Fprintln(w, version)
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "__vm_guest" {
		if err := isolation.GuestMain(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if name := filepath.Base(os.Args[0]); name == "gh" || name == "aws" {
		os.Exit(isolation.LinkedCommand(name, os.Args[1:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "__session" {
		if err := session.RunWorker(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	serve := &serveCmd{}
	if len(os.Args) > 1 && os.Args[1] == "__serve" {
		os.Args[1] = "serve"
		serve.supervisor = supervisorSocket()
	}
	subcommands.Register(subcommands.HelpCommand(), "")
	subcommands.Register(serve, "")
	subcommands.Register(mcpCmd{}, "")
	subcommands.Register(integrationCmd{}, "")
	subcommands.Register(&expandSnapshotsCmd{}, "")

	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		printVersion(os.Stdout)
		return
	}
	os.Exit(int(subcommands.Execute(context.Background())))
}
