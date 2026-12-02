package cli

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/keywrap"
	"github.com/nd2204/kith/internal/project"
)

func newGrantsCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grants",
		Short: "Give Machines access to Configs, or take it away",
	}
	cmd.AddCommand(newGrantsAddCmd(env), newGrantsRevokeCmd(env), newGrantsListCmd(env))
	return cmd
}

func newGrantsAddCmd(env Env) *cobra.Command {
	var projectFlag, memberName, sameAs string
	var all bool
	cmd := &cobra.Command{
		Use:   "add (<machine> | --member <member>) (<config>… | --all) [--same-as <machine>]",
		Short: "Grant Configs to a Machine (Admin)",
		Long: "Give a Machine read and write access to Configs, in one Change of the\n" +
			"Project log: every Grant applies, or none. --all grants every Config not\n" +
			"archived right now; Configs created later are not granted. --member grants\n" +
			"to every Machine the Member has now. --same-as adds every Grant another\n" +
			"Machine has, and revokes nothing.\n\n" +
			"The Grant is recorded at once; the Config's data key is wrapped for the\n" +
			"Machine by the first kith on a Machine holding the Config to see it, this\n" +
			"one included.",
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin("grant Configs"); err != nil {
				return err
			}
			var targets []project.Machine
			if memberName != "" {
				if targets, err = machinesOf(w.proj, memberName); err != nil {
					return err
				}
			} else {
				if len(args) == 0 {
					return errors.New("name the machine to grant to, or --member <member>")
				}
				m, err := resolveMachine(w.proj, args[0])
				if err != nil {
					return err
				}
				targets, args = []project.Machine{m}, args[1:]
			}
			cfgs, err := grantConfigs(w, args, all, sameAs)
			if err != nil {
				return err
			}
			return w.writeGrants(cmd.OutOrStdout(), nil, targets, cfgs)
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringVar(&memberName, "member", "", "grant to every Machine this Member has now, instead of one machine")
	cmd.Flags().BoolVar(&all, "all", false, "grant every Config not archived, instead of a list")
	cmd.Flags().StringVar(&sameAs, "same-as", "", "also grant every Config this machine has a Grant on")
	return cmd
}

// machinesOf returns the Machines Member name has now.
func machinesOf(st *project.State, name string) ([]project.Machine, error) {
	mb, ok := memberByName(st, name)
	if !ok {
		return nil, fmt.Errorf("no member %q in project %q", name, st.Slug)
	}
	var out []project.Machine
	for _, m := range st.Machines {
		if m.Member == mb.ID {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("member %q has no machines in project %q", name, st.Slug)
	}
	return out, nil
}

// grantConfigs resolves what `grants add` grants: the Configs named, or
// every Config not archived with all, plus every Config sameAs has a Grant
// on. An unknown name fails the whole command.
func grantConfigs(w *workspace, names []string, all bool, sameAs string) ([]project.Config, error) {
	switch {
	case all && len(names) > 0:
		return nil, errors.New("give a list of configs or --all, not both")
	case !all && len(names) == 0 && sameAs == "":
		return nil, errors.New("name the configs to grant, or pass --all or --same-as <machine>")
	}
	var out []project.Config
	add := func(c project.Config) {
		if !slices.ContainsFunc(out, func(o project.Config) bool { return o.ID == c.ID }) {
			out = append(out, c)
		}
	}
	for _, n := range names {
		c, ok := w.proj.ConfigByName(n)
		if !ok {
			return nil, fmt.Errorf("unknown config %q in project %q; nothing granted; configs:\n%s", n, w.proj.Slug, w.listConfigs())
		}
		add(c)
	}
	if all {
		for _, c := range w.liveConfigs() {
			add(c)
		}
	}
	if sameAs != "" {
		other, err := resolveMachine(w.proj, sameAs)
		if err != nil {
			return nil, err
		}
		for _, c := range grantsOf(w.proj, other.Key) {
			add(c)
		}
	}
	return out, nil
}

// grantsOf returns the Configs the Machine with key has a Grant on.
func grantsOf(st *project.State, key ed25519.PublicKey) []project.Config {
	var out []project.Config
	for _, c := range st.Configs {
		if st.HasGrant(c.ID, key) {
			out = append(out, c)
		}
	}
	return out
}

// writeGrants signs before, then a Grant of each of cfgs to each of
// targets that lacks it, as one Change of the Project log; then wraps what
// this Machine can and says what is left for a holder of each Config to
// wrap.
func (w *workspace) writeGrants(out io.Writer, before []project.Op, targets []project.Machine, cfgs []project.Config) error {
	type grant struct {
		m   project.Machine
		cfg project.Config
	}
	var news []grant
	ops := slices.Clone(before)
	for _, m := range targets {
		for _, c := range cfgs {
			if w.proj.HasGrant(c.ID, m.Key) {
				fmt.Fprintf(w.env.Stderr, "%s already has a Grant on %s\n", m.Name, c.Name)
				continue
			}
			news = append(news, grant{m, c})
			ops = append(ops, project.AddGrant{Config: c.ID, Machine: m.Key})
		}
	}
	if len(ops) == 0 {
		return errors.New("nothing to grant: every Grant asked for exists already")
	}
	// The Configs whose data key a granted Machine cannot read yet: each
	// Config granted, and the root of a Branch config it could not read.
	var unread []project.Config
	for _, g := range news {
		unread = append(unread, g.cfg)
		if root, ok := w.proj.Config(g.cfg.Root); ok && !w.proj.CanRead(root.ID, g.m.Key) {
			unread = append(unread, root)
		}
	}
	if err := w.writeProject(ops); err != nil {
		return err
	}
	for _, g := range news {
		fmt.Fprintf(out, "granted %s to %s\n", g.cfg.Name, g.m.Name)
	}
	wrapped, err := keywrap.Run(w.store, w.proj, w.keys, w.env.Now())
	if err != nil {
		return fmt.Errorf("grant recorded, but wrapping the data key failed: %w", err)
	}
	told := map[string]bool{}
	for _, c := range unread {
		if told[c.Name] || slices.ContainsFunc(wrapped, func(k keywrap.Wrapped) bool { return k.Config.ID == c.ID }) {
			continue
		}
		told[c.Name] = true
		fmt.Fprintf(w.env.Stderr, "grant recorded; key will be wrapped when a machine holding `%s` syncs\n", c.Name)
	}
	return nil
}

// grantJSON is one Grant in `grants list --json`; stable for kith 1.x.
type grantJSON struct {
	Machine string `json:"machine"`
	Member  string `json:"member"`
	Config  string `json:"config"`
}

func newGrantsListCmd(env Env) *cobra.Command {
	var projectFlag, machineRef, memberName, configName string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List who has a Grant on which Config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			keep := func(project.Machine, project.Config) bool { return true }
			if machineRef != "" {
				m, err := resolveMachine(w.proj, machineRef)
				if err != nil {
					return err
				}
				prev := keep
				keep = func(x project.Machine, c project.Config) bool { return x.Key.Equal(m.Key) && prev(x, c) }
			}
			if memberName != "" {
				mb, ok := memberByName(w.proj, memberName)
				if !ok {
					return fmt.Errorf("no member %q in project %q", memberName, w.proj.Slug)
				}
				prev := keep
				keep = func(x project.Machine, c project.Config) bool { return x.Member == mb.ID && prev(x, c) }
			}
			if configName != "" {
				cfg, ok := w.proj.ConfigByName(configName)
				if !ok {
					return fmt.Errorf("unknown config %q in project %q; configs:\n%s", configName, w.proj.Slug, w.listConfigs())
				}
				prev := keep
				keep = func(x project.Machine, c project.Config) bool { return c.ID == cfg.ID && prev(x, c) }
			}
			out := []grantJSON{}
			for _, c := range w.proj.Configs {
				for _, g := range c.Grants {
					m, ok := w.proj.Machine(g)
					if ok && keep(m, c) {
						out = append(out, grantJSON{Machine: m.Name, Member: memberLabel(w.proj, m.Member), Config: c.Name})
					}
				}
			}
			slices.SortFunc(out, func(a, b grantJSON) int {
				if c := strings.Compare(a.Machine, b.Machine); c != 0 {
					return c
				}
				return strings.Compare(a.Config, b.Config)
			})
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "MACHINE\tMEMBER\tCONFIG")
			for _, g := range out {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", g.Machine, orDash(g.Member), g.Config)
			}
			return tw.Flush()
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringVar(&machineRef, "machine", "", "only this machine's Grants")
	cmd.Flags().StringVar(&memberName, "member", "", "only the Grants of this Member's machines")
	cmd.Flags().StringVarP(&configName, "config", "c", "", "only the Grants on this Config")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}
