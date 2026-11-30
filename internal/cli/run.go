package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/resolve"
	"github.com/nd2204/kith/internal/setup"
)

// maxWindowsEnvValue is the longest value Windows takes in an environment
// variable (PRD 7.6).
const maxWindowsEnvValue = 32767

func newRunCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var allowMissing bool
	cmd := &cobra.Command{
		Use:   "run [name] [-- args...]",
		Short: "Run a command with the secrets of a Config in its environment",
		Long: "Run a Named command of the nearest kith.yaml, or any command after `--`,\n" +
			"with the keys of the Config, references expanded, added to its environment\n" +
			"along with KITH_PROJECT, KITH_CONFIG and KITH_ENVIRONMENT.\n\n" +
			"  kith run <name> [-- args]  run a Named command; args are shell-escaped\n" +
			"                             and appended to its line\n" +
			"  kith run -- <cmd> [args]   run any command\n" +
			"  kith run                   pick a Named command\n\n" +
			"stdout belongs to the command: kith writes only to stderr. The command's\n" +
			"exit code is kith's; Ctrl-C and SIGTERM reach it and kith waits for it.\n" +
			"run never waits for the network and needs no Agent.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, extra, err := splitRunArgs(args, cmd.ArgsLenAtDash())
			if err != nil {
				return err
			}
			w, err := openWorkspace(env, flags.project)
			if err != nil {
				return err
			}
			r := runner{w: w, allowMissing: allowMissing}
			if name == "" && extra == nil {
				if name, err = r.pick(); err != nil {
					return err
				}
			}
			return r.run(flags.config, name, extra)
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&allowMissing, "allow-missing", false, "run even when keys listed in requires are missing")
	return cmd
}

// splitRunArgs tells `run <name> [-- args]` from `run -- <cmd>`: name is
// empty for the latter, extra nil when there is no `--`.
func splitRunArgs(args []string, dash int) (name string, extra []string, err error) {
	switch {
	case dash < 0 && len(args) > 1:
		return "", nil, fmt.Errorf("arguments for a Named command go after `--`: kith run %s -- %s", args[0], strings.Join(args[1:], " "))
	case dash < 0 && len(args) == 1:
		return args[0], nil, nil
	case dash < 0:
		return "", nil, nil
	case dash > 1:
		return "", nil, fmt.Errorf("one Named command at a time, got %s", strings.Join(args[:dash], ", "))
	case dash == 1:
		return args[0], append([]string{}, args[1:]...), nil
	}
	if len(args) == 0 {
		return "", nil, errors.New("no command after `--`")
	}
	return "", args, nil
}

type runner struct {
	w            *workspace
	allowMissing bool
}

// command returns the Named command called name.
func (r runner) command(name string) (*setup.Setup, setup.Command, error) {
	s, err := r.w.setup.get()
	if err != nil {
		return nil, setup.Command{}, err
	}
	if s == nil {
		return nil, setup.Command{}, setup.ErrNotFound
	}
	c, ok := s.Commands[name]
	if !ok {
		if len(s.Commands) == 0 {
			return nil, setup.Command{}, fmt.Errorf("no Named command %q: %s has no commands", name, s.Path)
		}
		return nil, setup.Command{}, fmt.Errorf("no Named command %q in %s; commands: %s", name, s.Path, strings.Join(s.Names(), ", "))
	}
	return s, c, nil
}

// run follows PRD 7.2: name is a Named command, or "" to run extra as is.
func (r runner) run(configFlag, name string, extra []string) error {
	w := r.w
	var named *setup.Command
	if name != "" {
		_, c, err := r.command(name)
		if err != nil {
			return err
		}
		named = &c
	}
	cfg, err := w.selectConfig(configFlag)
	if err != nil {
		return err
	}
	if !w.proj.CanRead(cfg.ID, w.self()) {
		return fmt.Errorf("%w; an Admin can grant it with `kith grants add %s %s`", w.noGrant(cfg), w.machine.Name, cfg.Name)
	}
	if named != nil && len(named.Environments) > 0 && !slices.Contains(named.Environments, cfg.Environment) {
		return fmt.Errorf("command %q runs only in environments %s; config %q is in environment %q",
			name, strings.Join(named.Environments, ", "), cfg.Name, cfg.Environment)
	}
	values, err := resolve.All(&source{w: w}, w.proj.Slug, cfg.Name)
	if err != nil {
		return err
	}
	if err := r.checkRequires(values); err != nil {
		return err
	}
	var reserved []string
	for k := range values {
		if strings.HasPrefix(k, "KITH_") {
			reserved = append(reserved, k)
		}
	}
	if len(reserved) > 0 {
		slices.Sort(reserved)
		return fmt.Errorf("config %q holds keys with the reserved prefix KITH_: %s; rename them", cfg.Name, strings.Join(reserved, ", "))
	}

	var child *exec.Cmd
	if named != nil {
		line := named.Run
		for _, a := range extra {
			line += " " + shellQuote(a)
		}
		child = shellCommand(line)
		child.Dir = named.Dir
	} else {
		child = exec.Command(extra[0], extra[1:]...)
		child.Dir = w.env.Dir
	}
	child.Env = r.childEnv(cfg, values)
	child.Stdin, child.Stdout, child.Stderr = w.env.Stdin, w.env.Stdout, w.env.Stderr
	return r.start(child)
}

// checkRequires stops when keys the Setup requires are missing, unless
// --allow-missing.
func (r runner) checkRequires(values map[string]string) error {
	s, err := r.w.setup.get()
	if err != nil || s == nil || s.Project != r.w.proj.Slug || r.allowMissing {
		return err
	}
	var missing []string
	for _, k := range s.Requires {
		if _, ok := values[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing keys required by %s:\n  %s\nset them, or run with --allow-missing", s.Path, strings.Join(missing, "\n  "))
	}
	return nil
}

// childEnv is the parent's environment, then the Config's keys, then the
// KITH_* variables; later entries replace earlier ones of the same name.
func (r runner) childEnv(cfg project.Config, values map[string]string) []string {
	add := map[string]string{}
	for k, v := range values {
		if runtime.GOOS == "windows" && len(v) > maxWindowsEnvValue {
			fmt.Fprintf(r.w.env.Stderr, "kith: warning: %s is longer than %d characters, which Windows does not allow in the environment; left out\n", k, maxWindowsEnvValue)
			continue
		}
		add[k] = v
	}
	add["KITH_PROJECT"] = r.w.proj.Slug
	add["KITH_CONFIG"] = cfg.Name
	add["KITH_ENVIRONMENT"] = cfg.Environment
	norm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	replaced := map[string]bool{}
	for k := range add {
		replaced[norm(k)] = true
	}
	var out []string
	for _, kv := range r.w.env.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "" && replaced[norm(k)] {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(add))
	for k := range add {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, k+"="+add[k])
	}
	return out
}

// start runs child to its end, forwarding SIGINT and SIGTERM, and ends kith
// the way child ended: same exit code, or the same signal.
func (r runner) start(child *exec.Cmd) error {
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, forwardedSignals...)
	defer signal.Stop(sigs)
	if err := child.Start(); err != nil {
		fmt.Fprintf(r.w.env.Stderr, "kith: %v\n", err)
		return &exitError{code: 127}
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigs:
				if shouldForward(sig, r.w.env.Stdin) {
					_ = child.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()
	err := child.Wait()
	close(done)
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	if sig := killedBy(exit.ProcessState); sig != nil {
		signal.Stop(sigs)
		return &exitError{code: raise(sig)}
	}
	return &exitError{code: exit.ExitCode()}
}
