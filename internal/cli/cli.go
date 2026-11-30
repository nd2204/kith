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

	"github.com/nd2204/kith/internal/machine"
)

// BuildInfo describes the running binary. Release builds inject the values at
// link time; a manual build reports Version "dev".
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// Env is everything kith takes from the computer it runs on. A zero field
// means the real thing; tests set them to run kith in isolation.
type Env struct {
	Stdout, Stderr io.Writer
	// DataDir is kith's local store; empty means DefaultDataDir().
	DataDir string
	// Keyring holds the Machine's private key; nil means the OS keyring.
	Keyring machine.Keyring
	// Hostname defaults to os.Hostname.
	Hostname func() (string, error)
}

// Run executes kith with args (without the program name) on the real
// computer and returns the process exit code.
func Run(args []string, info BuildInfo, stdout, stderr io.Writer) int {
	return RunEnv(args, info, Env{Stdout: stdout, Stderr: stderr})
}

// RunEnv is Run with the computer's resources supplied by env.
func RunEnv(args []string, info BuildInfo, env Env) int {
	env = env.withDefaults()
	root := newRoot(info, env)
	root.SetArgs(args)
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(env.Stderr, "kith: %v\n", err)
		return 1
	}
	return 0
}

func newRoot(info BuildInfo, env Env) *cobra.Command {
	root := &cobra.Command{
		Use:           "kith",
		Short:         "Distributed secret and environment manager",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newVersionCmd(info))
	root.AddCommand(newInitCmd(env))
	return root
}
