package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/keywrap"
	"github.com/nd2204/kith/internal/project"
)

func newGrantsRevokeCmd(env Env) *cobra.Command {
	var projectFlag, memberName string
	var all, yes bool
	cmd := &cobra.Command{
		Use:   "revoke (<machine> | --member <member>) (<config>… | --all)",
		Short: "Take Grants on Configs away from a Machine (Admin)",
		Long: "Take a Machine's Grants on Configs away, in one Change of the Project log.\n" +
			"--all revokes every Grant the Machine has, and keeps it in the Project,\n" +
			"unlike `kith machines remove`. --member revokes from every Machine the\n" +
			"Member has now.\n\n" +
			"The other Machines stop sending the Config to it at once. The first kith on\n" +
			"a Machine holding the Config to see the revocation, this one included,\n" +
			"rotates the Config's data key, so the Machine cannot read what is written\n" +
			"next; the values it held are flagged as needing rotation at their source.\n" +
			"kith says what will happen and asks first; --yes answers for you.",
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin("revoke Grants"); err != nil {
				return err
			}
			var targets []project.Machine
			if memberName != "" {
				if targets, err = machinesOf(w.proj, memberName); err != nil {
					return err
				}
			} else {
				if len(args) == 0 {
					return errors.New("name the machine to revoke from, or --member <member>")
				}
				m, err := resolveMachine(w.proj, args[0])
				if err != nil {
					return err
				}
				targets, args = []project.Machine{m}, args[1:]
			}
			switch {
			case all && len(args) > 0:
				return errors.New("give a list of configs or --all, not both")
			case !all && len(args) == 0:
				return errors.New("name the configs to revoke, or pass --all")
			}
			var named []project.Config
			for _, n := range args {
				c, ok := w.proj.ConfigByName(n)
				if !ok {
					return fmt.Errorf("unknown config %q in project %q; nothing revoked; configs:\n%s", n, w.proj.Slug, w.listConfigs())
				}
				named = append(named, c)
			}
			return w.revoke(cmd, targets, named, all, yes)
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringVar(&memberName, "member", "", "revoke from every Machine this Member has now, instead of one machine")
	cmd.Flags().BoolVar(&all, "all", false, "revoke every Grant the Machine has, instead of a list")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

// revoke revokes the Grants of targets on cfgs (every Grant they have with
// all), after saying what follows and asking; then rotates what this
// Machine can.
func (w *workspace) revoke(cmd *cobra.Command, targets []project.Machine, cfgs []project.Config, all, yes bool) error {
	p, err := w.planRevoke(targets, cfgs, all)
	if err != nil {
		return err
	}
	for _, l := range p.lines {
		fmt.Fprintln(w.env.Stderr, l)
	}
	ok, err := w.env.confirm("Revoke?", yes)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("nothing revoked")
	}
	return w.writeRevoke(cmd.OutOrStdout(), p)
}

// grantOf is one Grant: a Machine's on a Config.
type grantOf struct {
	m   project.Machine
	cfg project.Config
}

// revokePlan is a revocation worked out, ready to show and write.
type revokePlan struct {
	ops  []project.Op
	gone []grantOf
	// rotate are the Configs whose data key must rotate.
	rotate []project.Config
	// lines say what it does, for the user to confirm.
	lines []string
}

// planRevoke works out revoking the Grants of targets on cfgs (every Grant
// they have with all). A Grant that does not exist is told on stderr.
func (w *workspace) planRevoke(targets []project.Machine, cfgs []project.Config, all bool) (revokePlan, error) {
	var p revokePlan
	for _, m := range targets {
		list := cfgs
		if all {
			list = grantsOf(w.proj, m.Key)
		}
		for _, c := range list {
			if !w.proj.HasGrant(c.ID, m.Key) {
				fmt.Fprintf(w.env.Stderr, "%s has no Grant on %s\n", m.Name, c.Name)
				continue
			}
			p.gone = append(p.gone, grantOf{m, c})
			p.ops = append(p.ops, project.RevokeGrant{Config: c.ID, Machine: m.Key})
		}
	}
	if len(p.ops) == 0 {
		return p, errors.New("nothing to revoke: no Grant asked for exists")
	}

	// The Configs whose data key must rotate: each one revoked, and the
	// root of a Branch config the Machine can no longer read.
	revoked := func(c change.ConfigID, m project.Machine) bool {
		return slices.ContainsFunc(p.gone, func(g grantOf) bool { return g.cfg.ID == c && g.m.Key.Equal(m.Key) })
	}
	readsAfter := func(root project.Config, m project.Machine) bool {
		return slices.ContainsFunc(w.proj.Configs, func(c project.Config) bool {
			return (c.ID == root.ID || c.Root == root.ID) && w.proj.HasGrant(c.ID, m.Key) && !revoked(c.ID, m)
		})
	}
	add := func(c project.Config) {
		if !slices.ContainsFunc(p.rotate, func(o project.Config) bool { return o.ID == c.ID }) {
			p.rotate = append(p.rotate, c)
		}
	}
	for _, g := range p.gone {
		add(g.cfg)
		if root, ok := w.proj.Config(g.cfg.Root); ok && g.cfg.IsBranch() && !readsAfter(root, g.m) {
			add(root)
		}
	}

	p.lines = append(p.lines, "This revokes:")
	for _, g := range p.gone {
		p.lines = append(p.lines, fmt.Sprintf("  %s from %s", g.cfg.Name, g.m.Name))
	}
	for _, c := range p.rotate {
		flagged := "its keys will be flagged as needing rotation"
		if st, err := w.readConfig(c); err == nil {
			n := len(st.Keys())
			flagged = fmt.Sprintf("%d %s will be flagged as needing rotation", n, plural(n, "key", "keys"))
		}
		p.lines = append(p.lines, fmt.Sprintf("  %s's data key will be rotated; %s", c.Name, flagged))
	}
	return p, nil
}

// writeRevoke signs p as one Change of the Project log, then rotates what
// this Machine can and says what is left for a holder to rotate.
func (w *workspace) writeRevoke(out io.Writer, p revokePlan) error {
	if err := w.writeProject(p.ops); err != nil {
		return err
	}
	for _, g := range p.gone {
		fmt.Fprintf(out, "revoked %s from %s\n", g.cfg.Name, g.m.Name)
	}
	wrapped, err := keywrap.Run(w.store, w.proj, w.keys, w.env.Now())
	if err != nil {
		return fmt.Errorf("revocation recorded, but rotating the data key failed: %w", err)
	}
	for _, c := range p.rotate {
		if slices.ContainsFunc(wrapped, func(k keywrap.Wrapped) bool { return k.Config.ID == c.ID && k.Rotated }) {
			fmt.Fprintf(out, "rotated the data key of %s\n", c.Name)
		} else {
			fmt.Fprintf(w.env.Stderr, "revocation recorded; key will be rotated when a machine holding `%s` syncs\n", c.Name)
		}
	}
	return nil
}

func newSecretsFlagCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var all bool
	cmd := &cobra.Command{
		Use:   "flag (<KEY> | --all)",
		Short: "Flag a key as needing rotation at its source",
		Long: "Flag a key as needing rotation at its source, without changing its value.\n" +
			"The flag shows as `rotate` in `kith secrets` until the key is set again,\n" +
			"or unflagged. A revocation flags every key of the Config by itself.",
		Args: maximumArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return errors.New("name the key to flag, or pass --all")
			}
			return writeOps(env, flags, func(cfg project.Config, st *config.State) ([]config.Op, error) {
				if all {
					var ops []config.Op
					for _, k := range st.Keys() {
						ops = append(ops, config.Flag{Key: k})
					}
					if len(ops) == 0 {
						return nil, fmt.Errorf("config %q has no keys to flag", cfg.Name)
					}
					return ops, nil
				}
				if _, ok := st.Get(args[0]); !ok {
					return nil, fmt.Errorf("key %q not found in config %q", args[0], cfg.Name)
				}
				return []config.Op{config.Flag{Key: args[0]}}, nil
			})
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&all, "all", false, "flag every key of the Config")
	return cmd
}

func newSecretsUnflagCmd(env Env) *cobra.Command {
	var flags secretsFlags
	cmd := &cobra.Command{
		Use:   "unflag <KEY>",
		Short: "Clear a key's rotation flag without changing its value",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeOps(env, flags, func(cfg project.Config, st *config.State) ([]config.Op, error) {
				if _, ok := st.Get(args[0]); !ok {
					return nil, fmt.Errorf("key %q not found in config %q", args[0], cfg.Name)
				}
				return []config.Op{config.Unflag{Key: args[0]}}, nil
			})
		},
	}
	flags.add(cmd)
	return cmd
}
