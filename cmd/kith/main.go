// Command kith is a distributed secret and environment manager.
package main

import (
	"os"

	"github.com/nd2204/kith/internal/cli"
)

// Set at link time by release builds:
//
//	go build -ldflags "-X main.version=v1.0.0 -X main.commit=<sha> -X main.date=<RFC 3339>"
var (
	version = "dev"
	commit  = ""
	date    = ""
)

func main() {
	info := cli.BuildInfo{Version: version, Commit: commit, Date: date}
	os.Exit(cli.Run(os.Args[1:], info, os.Stdout, os.Stderr))
}
