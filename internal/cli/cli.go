// Package cli holds kith's command tree. Every subcommand plugs into the root
// built by newRoot.
//
// Output rule for every command: stdout carries only the data the user asked
// for; everything else kith prints (errors, warnings, progress) goes to stderr.
package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// BuildInfo describes the running binary. Release builds inject the values at
// link time; a manual build reports Version "dev".
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// Run executes kith with args (without the program name) and returns the
// process exit code.
func Run(args []string, info BuildInfo, stdout, stderr io.Writer) int {
	root := newRoot(info)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(stderr, "kith: %v\n", err)
		return 1
	}
	return 0
}

func newRoot(info BuildInfo) *cobra.Command {
	root := &cobra.Command{
		Use:           "kith",
		Short:         "Distributed secret and environment manager",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newVersionCmd(info))
	return root
}
