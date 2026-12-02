package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
)

// rollbackFlags are the flags that say what a rollback goes back to.
type rollbackFlags struct {
	to, at string
	yes    bool
}

func (f *rollbackFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.to, "to", "", "go back to the state as of this change (a hash or a prefix of one)")
	cmd.Flags().StringVar(&f.at, "at", "", "go back to the state as of this time (RFC 3339, or local 2006-01-02 15:04:05)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "do not ask for confirmation")
}

// snapshot returns the state of st the flags name; ok is false when they
// name none.
func (f rollbackFlags) snapshot(st *config.State, cfg project.Config) (snap config.Snapshot, ok bool, err error) {
	switch {
	case f.to != "" && f.at != "":
		return snap, false, errors.New("give --to or --at, not both")
	case f.to != "":
		h, err := findChange(st, f.to)
		if err != nil {
			return snap, false, err
		}
		snap, err = st.At(h)
		if errors.Is(err, config.ErrNotValid) {
			return snap, false, fmt.Errorf("%w; a rejected change is written again with `kith secrets reapply %s -c %s`", err, f.to, cfg.Name)
		}
		return snap, true, err
	case f.at != "":
		t, err := parseTime(f.at)
		if err != nil {
			return snap, false, err
		}
		snap = st.AsOf(t)
		if len(snap.Heads) == 0 {
			return snap, false, fmt.Errorf("config %q has no change at or before %s", cfg.Name, f.at)
		}
		return snap, true, nil
	}
	return snap, false, nil
}

// parseTime reads --at: RFC 3339, or a local date and time.
func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation(time.DateTime, s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--at %q: want RFC 3339 (2006-01-02T15:04:05Z07:00) or a local 2006-01-02 15:04:05", s)
}

// findChange returns the Change of st's log whose hash starts with ref.
func findChange(st *config.State, ref string) (change.Hash, error) {
	ref = strings.ToLower(ref)
	if len(ref) < 4 {
		return change.Hash{}, fmt.Errorf("change %q: give at least 4 hex digits of its hash", ref)
	}
	var found []change.Hash
	for _, e := range st.Log {
		if h := e.Change.Hash(); strings.HasPrefix(h.String(), ref) {
			found = append(found, h)
		}
	}
	switch len(found) {
	case 0:
		return change.Hash{}, fmt.Errorf("no change %s in the log; see `kith configs log`", ref)
	case 1:
		return found[0], nil
	}
	return change.Hash{}, fmt.Errorf("change %s is ambiguous: %d changes start with it", ref, len(found))
}

func newSecretsRollbackCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var rf rollbackFlags
	cmd := &cobra.Command{
		Use:   "rollback <KEY> [--to <change> | --at <time>]",
		Short: "Give a key back an earlier value",
		Long: "Give a key back the value it had before its latest change, or as of a change\n" +
			"(--to) or a time (--at). The rollback is a new change: history keeps\n" +
			"everything. It settles a Conflict on the key, and does not clear a flag;\n" +
			"restoring a value once flagged for rotation flags it again. On a Branch\n" +
			"config, going back to when the key was inherited removes the override.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := config.ValidateKey(key); err != nil {
				return err
			}
			w, cfg, st, err := flags.openWritable(env)
			if err != nil {
				return err
			}
			p, err := w.keyRollback(cfg, st, key, rf)
			if err != nil {
				return err
			}
			return w.confirmPlan(cmd, p, rf.yes)
		},
	}
	flags.add(cmd)
	rf.add(cmd)
	return cmd
}

func newConfigsRollbackCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var rf rollbackFlags
	cmd := &cobra.Command{
		Use:   "rollback [config] (--to <change> | --at <time>)",
		Short: "Give every key of a Config the value it had as of a change or a time",
		Long: "Give every key of a Config the value it had as of a change (--to) or a time\n" +
			"(--at), in one new change: history keeps everything. Every key in Conflict\n" +
			"is written, which settles it. Flags are not cleared; a value once flagged\n" +
			"for rotation is flagged again. On a Branch config only its overrides\n" +
			"change; a root's rollback leaves its branches' overrides alone.",
		Args: maximumArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if flags.config != "" && flags.config != args[0] {
					return fmt.Errorf("config given twice: %q and -c %q", args[0], flags.config)
				}
				flags.config = args[0]
			}
			if rf.to == "" && rf.at == "" {
				return errors.New("say what to roll back to with --to <change> or --at <time>")
			}
			w, cfg, st, err := flags.openWritable(env)
			if err != nil {
				return err
			}
			p, err := w.configRollback(cfg, st, rf)
			if err != nil {
				return err
			}
			return w.confirmPlan(cmd, p, rf.yes)
		},
	}
	flags.add(cmd)
	rf.add(cmd)
	return cmd
}

func newSecretsReapplyCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var yes bool
	cmd := &cobra.Command{
		Use:   "reapply <change>",
		Short: "Write again the keys of a rejected change",
		Long: "Write again, in a new change, the keys a rejected change wrote, with its\n" +
			"values: a change from a machine whose Grant was revoked, say, that\n" +
			"someone with a Grant has checked. A value once flagged for rotation is\n" +
			"flagged again.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, cfg, st, err := flags.openWritable(env)
			if err != nil {
				return err
			}
			p, err := w.reapply(cfg, st, args[0])
			if err != nil {
				return err
			}
			return w.confirmPlan(cmd, p, yes)
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

// openWritable opens the selected Config for a command that writes to it:
// not archived, with a Grant on it.
func (f *secretsFlags) openWritable(env Env) (*workspace, project.Config, *config.State, error) {
	w, cfg, err := f.open(env)
	if err != nil {
		return nil, cfg, nil, err
	}
	st, err := w.writable(cfg)
	if err != nil {
		return nil, cfg, nil, err
	}
	return w, cfg, st, nil
}

// writable reads cfg for a write to it: not archived, with a Grant on it.
func (w *workspace) writable(cfg project.Config) (*config.State, error) {
	if err := w.usable(cfg); err != nil {
		return nil, err
	}
	if !w.proj.HasGrant(cfg.ID, w.self()) {
		return nil, w.noGrant(cfg)
	}
	return w.readConfig(cfg)
}

// pendingPlan is a rollback or reapply of cfg, worked out from st, to show
// and then write. Title heads what it shows, question asks before writing,
// done says it is written.
type pendingPlan struct {
	cfg                   project.Config
	st                    *config.State
	plan                  config.Plan
	title, question, done string
}

// keyRollback plans giving key of cfg its value as of rf, or the one before
// its latest change when rf names nothing.
func (w *workspace) keyRollback(cfg project.Config, st *config.State, key string, rf rollbackFlags) (pendingPlan, error) {
	snap, ok, err := rf.snapshot(st, cfg)
	if err != nil {
		return pendingPlan{}, err
	}
	if !ok {
		if snap, err = st.Before(key); err != nil {
			return pendingPlan{}, err
		}
	}
	p := st.RollbackTo(snap, key)
	if len(p.Restores) == 0 {
		return pendingPlan{}, fmt.Errorf("%s already has that value in config %q; nothing to roll back", key, cfg.Name)
	}
	to := w.shorts(st, snap.Heads)
	return pendingPlan{
		cfg: cfg, st: st, plan: p,
		title:    fmt.Sprintf("Roll back %s in config %q to %s:", key, cfg.Name, to),
		question: "Roll back?",
		done:     fmt.Sprintf("rolled back %s in %s to %s", key, cfg.Name, to),
	}, nil
}

// configRollback plans giving every key of cfg its value as of rf.
func (w *workspace) configRollback(cfg project.Config, st *config.State, rf rollbackFlags) (pendingPlan, error) {
	snap, _, err := rf.snapshot(st, cfg)
	if err != nil {
		return pendingPlan{}, err
	}
	p := st.RollbackTo(snap)
	to := w.shorts(st, snap.Heads)
	if len(p.Restores) == 0 {
		return pendingPlan{}, fmt.Errorf("config %q already is as of %s; nothing to roll back", cfg.Name, to)
	}
	done := fmt.Sprintf("rolled back %s to %s: %d %s", cfg.Name, to, len(p.Restores), plural(len(p.Restores), "key", "keys"))
	if n := conflictsSettled(p); n > 0 {
		done += fmt.Sprintf(", resolves %d %s", n, plural(n, "conflict", "conflicts"))
	}
	return pendingPlan{
		cfg: cfg, st: st, plan: p,
		title: fmt.Sprintf("Roll back config %q to %s:", cfg.Name, to), question: "Roll back?", done: done,
	}, nil
}

// reapply plans writing again the rejected Change of cfg that ref names.
func (w *workspace) reapply(cfg project.Config, st *config.State, ref string) (pendingPlan, error) {
	h, err := findChange(st, ref)
	if err != nil {
		return pendingPlan{}, err
	}
	p, err := st.Reapply(h)
	if err != nil {
		return pendingPlan{}, err
	}
	short := w.shorts(st, []change.Hash{h})
	if len(p.Restores) == 0 {
		return pendingPlan{}, fmt.Errorf("config %q already has the values of %s; nothing to reapply", cfg.Name, short)
	}
	return pendingPlan{
		cfg: cfg, st: st, plan: p,
		title:    fmt.Sprintf("Reapply %s to config %q:", short, cfg.Name),
		question: "Reapply?",
		done:     fmt.Sprintf("reapplied %s to %s: %d %s", short, cfg.Name, len(p.Restores), plural(len(p.Restores), "key", "keys")),
	}, nil
}

// rootName names the root of cfg when it is a Branch config, else "".
func (w *workspace) rootName(cfg project.Config) string {
	if r, ok := w.proj.Config(cfg.Root); ok && cfg.IsBranch() {
		return r.Name
	}
	return ""
}

// writePlan writes p as one Change of its Config.
func (w *workspace) writePlan(p pendingPlan) error {
	c, err := p.st.Write(p.plan.Ops(), w.env.Now(), w.keys.Signing)
	if err != nil {
		return err
	}
	return w.store.Log(w.proj.ID, p.cfg.ID).Put(c)
}

// shorts abbreviates hashes as history does for st's log.
func (w *workspace) shorts(st *config.State, hashes []change.Hash) string {
	short := newShortener(changeHashes(st.Log))
	out := make([]string, len(hashes))
	for i, h := range hashes {
		out[i] = short.of(h)
	}
	return strings.Join(out, ", ")
}

func conflictsSettled(p config.Plan) int {
	n := 0
	for _, r := range p.Restores {
		if r.Conflict {
			n++
		}
	}
	return n
}

// confirmPlan shows p on stderr, warns of every value flagged for rotation
// it restores, asks unless yes, then writes it and prints what it did.
func (w *workspace) confirmPlan(cmd *cobra.Command, p pendingPlan, yes bool) error {
	stderr := w.env.Stderr
	fmt.Fprintln(stderr, p.title)
	root := w.rootName(p.cfg)
	for _, r := range p.plan.Restores {
		line := "  set " + r.Key
		if r.ToUnset {
			line = "  unset " + r.Key
			if root != "" {
				line += fmt.Sprintf(" (%s: inherit %s's current value)", r.Key, root)
			}
		}
		if r.Conflict {
			line += " (resolves its conflict)"
		}
		fmt.Fprintln(stderr, line)
	}
	for _, r := range p.plan.Restores {
		if r.Flagged {
			fmt.Fprintf(stderr, "kith: warning: %s: restoring a value flagged for rotation\n", r.Key)
		}
	}
	ok, err := w.env.confirm(p.question, yes)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("nothing written")
	}
	if err := w.writePlan(p); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), p.done)
	return err
}
