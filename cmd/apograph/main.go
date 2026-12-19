// Command apograph moves the curated part of one media library to another,
// renaming files on the way, carrying metadata across, and quarantining the
// source copy once the destination copy is verified.
package main

import (
	"os"

	"github.com/Anastylosis/Apograph/internal/cli"
)

// Set at build time with -ldflags "-X main.version=...".
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if err := cli.NewRootCmd(version, commit, date).Execute(); err != nil {
		os.Exit(1)
	}
}
