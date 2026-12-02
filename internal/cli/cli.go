// Package cli holds kith's command tree. Every subcommand plugs into the root
// built by newRoot.
//
// Output rule for every command: stdout carries only the data the user asked
// for; everything else kith prints (errors, warnings, progress) goes to stderr.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/release"
	"github.com/nd2204/kith/internal/service"
	"github.com/nd2204/kith/internal/transport"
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
	// Stdin is where answers to prompts come from. kith prompts only when it
	// is a terminal, or not an *os.File at all (tests).
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// DataDir is kith's local store; empty means DefaultDataDir().
	DataDir string
	// StateDir holds this Machine's soft state, such as the Active configs;
	// empty means DefaultStateDir().
	StateDir string
	// MountDir is where `run` writes Mounts; empty means mount.DefaultDir.
	MountDir string
	// Dir is the working directory; empty means os.Getwd.
	Dir string
	// Keyring holds the Machine's private key; nil means the OS keyring.
	Keyring machine.Keyring
	// Hostname defaults to os.Hostname.
	Hostname func() (string, error)
	// Getenv defaults to os.Getenv.
	Getenv func(string) string
	// Environ is the environment `run` hands its child; defaults to
	// os.Environ.
	Environ func() []string
	// Now defaults to time.Now.
	Now func() time.Time
	// Transport reaches other Machines; nil means the tailnet.
	Transport transport.Transport
	// Context ends long-running commands such as `agent`; nil means they
	// run until SIGINT or SIGTERM.
	Context context.Context
	// Service registers the Agent with the OS; nil means this OS's own
	// (launchd, systemd --user, Task Scheduler).
	Service service.Manager
	// Executable is the path of the running kith binary; nil means
	// os.Executable.
	Executable func() (string, error)
	// ConfigDir holds settings.yaml; empty means DefaultConfigDir().
	ConfigDir string
	// ReleaseKeys are the keys a release must be signed with; nil means
	// release.Pinned.
	ReleaseKeys *release.Keys
	// MaxFormat is the highest Change format this kith writes; zero means
	// change.MaxFormat. Tests raise it to play a newer kith.
	MaxFormat uint16

	// call is this invocation of kith, shared by every copy of env.
	call *invocation
}

// invocation is what one run of kith keeps across its commands.
type invocation struct {
	info BuildInfo
	// wrote is set once a command stores a Change new to this computer.
	wrote atomic.Bool
	// frozen holds the Configs already warned about as frozen.
	frozen sync.Map
	// misuse is the misuseError found where cobra would show help instead of
	// returning an error; see guardMisuse.
	misuse error
}

// Run executes kith with args (without the program name) on the real
// computer and returns the process exit code.
func Run(args []string, info BuildInfo, stdout, stderr io.Writer) int {
	return RunEnv(args, info, Env{Stdout: stdout, Stderr: stderr})
}

// RunEnv is Run with the computer's resources supplied by env.
func RunEnv(args []string, info BuildInfo, env Env) int {
	env = env.withDefaults()
	env.call = &invocation{info: info}
	root := newRoot(info, env)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		err = env.call.misuse
	}
	if env.call.wrote.Load() {
		env.nudge()
	}
	var exit *exitError
	var bad *misuseError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	case errors.As(err, &bad):
		bad.print(env.Stderr)
		return 2
	}
	fmt.Fprintf(env.Stderr, "kith: %v\n", err)
	return 1
}

// exitError ends kith with code and no message: the child of `run` has
// already said what went wrong.
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func newRoot(info BuildInfo, env Env) *cobra.Command {
	root := &cobra.Command{
		Use:   "kith",
		Short: "Distributed secret and environment manager",
		Long: "Distributed secret and environment manager.\n\n" +
			"Without a command, on a terminal, kith opens its TUI.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return openTUI(env, cmd)
		},
	}
	// Before the completion command, which keeps the writer it finds.
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	root.SetFlagErrorFunc(flagMisuse)
	root.AddCommand(newVersionCmd(info, env))
	root.AddCommand(newInitCmd(env))
	root.AddCommand(newProjectsCmd(env))
	root.AddCommand(newEnvironmentsCmd(env), newConfigsCmd(env), newSecretsCmd(env))
	root.AddCommand(newUseCmd(env), newRunCmd(env), newSetupCmd(env))
	root.AddCommand(newAgentCmd(info, env), newSyncCmd(info, env))
	root.AddCommand(newInviteCmd(env), newJoinCmd(info, env), newMachinesCmd(info, env), newMembersCmd(env))
	root.AddCommand(newGrantsCmd(env), newConflictsCmd(env))
	root.AddCommand(newSelfUpdateCmd(info, env))
	root.InitDefaultCompletionCmd()
	guardMisuse(root, env.call)
	return root
}
