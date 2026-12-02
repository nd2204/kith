package cli

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

func newProjectsForgetCmd(env Env) *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "forget <project>",
		Short: "Remove a Project from this machine only",
		Long: "Remove a Project from this machine: its logs and cache in the local store,\n" +
			"its Active config and this machine's live Invites for it. Nothing is written\n" +
			"to the Project and nothing is sent anywhere: other machines, Recovery\n" +
			"machines and `kith backup export` files keep their copies, and this machine\n" +
			"stays a Machine of the Project in their logs. The slug is free on this\n" +
			"machine afterwards. Refused while this machine is the Project's last Admin\n" +
			"machine and other machines remain.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := env.dataDir()
			if err != nil {
				return err
			}
			s, err := env.openStore(dir)
			if err != nil {
				return err
			}
			st, err := projectBySlug(s, args[0])
			if err != nil {
				return err
			}
			m, _, err := machine.Load(dir, env.Keyring)
			if err != nil {
				return err
			}
			others := otherMachines(st, m.SigningKey)
			if err := lastAdmin(st, m, others, force); err != nil {
				return err
			}
			u, err := usageOf(s, st)
			if err != nil {
				return err
			}
			writeForgetConsequences(env.Stderr, st, m, others, u)
			ok, err := env.confirm(fmt.Sprintf("Forget project %q on this machine?", st.Slug), yes)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("project not forgotten")
			}
			if err := s.Forget(st.ID); err != nil {
				return err
			}
			if err := env.dropActiveConfig(st.ID); err != nil {
				return err
			}
			ledger, err := env.invites()
			if err != nil {
				return err
			}
			if _, err := ledger.Revoke(st.ID, env.Now()); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "forgot project %s on this machine\n", st.Slug)
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	// --force lifts nothing; it is taken only to say so.
	cmd.Flags().BoolVar(&force, "force", false, "")
	cmd.Flags().MarkHidden("force")
	return cmd
}

// projectBySlug returns the Project this machine knows by slug.
func projectBySlug(s *store.Store, slug string) (*project.State, error) {
	known, err := knownProjects(s)
	if err != nil {
		return nil, err
	}
	for _, p := range known {
		if p.Slug == slug {
			return p, nil
		}
	}
	if len(known) == 0 {
		return nil, fmt.Errorf("unknown project %q; there are no projects on this machine", slug)
	}
	return nil, fmt.Errorf("unknown project %q; projects on this machine:\n%s", slug, listSlugs(known))
}

func otherMachines(st *project.State, self ed25519.PublicKey) []project.Machine {
	return slices.DeleteFunc(slices.Clone(st.Machines), func(m project.Machine) bool { return m.Key.Equal(self) })
}

// lastAdmin refuses to forget a Project on its last Admin machine while
// other machines remain: they would be left without an Admin.
func lastAdmin(st *project.State, self machine.Machine, others []project.Machine, force bool) error {
	if len(others) == 0 || !st.IsAdmin(self.SigningKey) ||
		slices.ContainsFunc(others, func(m project.Machine) bool { return st.IsAdmin(m.Key) }) {
		return nil
	}
	msg := fmt.Sprintf("this machine is the last Admin machine of project %s, which has other machines (%s);\n"+
		"forgetting it here would leave them without an Admin. First make another Member an Admin\n"+
		"with `kith members promote <member>`, or remove the other machines with `kith machines remove`",
		st.Slug, machineNames(others))
	if force {
		msg += "; --force does not lift this"
	}
	return errors.New(msg)
}

func machineNames(ms []project.Machine) string {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name
	}
	return strings.Join(names, ", ")
}

// usage is what a Project takes in the local store.
type usage struct {
	configs, changes int
	bytes            int64
}

func usageOf(s *store.Store, st *project.State) (usage, error) {
	var u usage
	logs := []change.ConfigID{{}}
	for _, c := range st.Configs {
		logs = append(logs, c.ID)
	}
	for _, id := range logs {
		cs, err := s.Log(st.ID, id).All()
		if err != nil {
			return u, err
		}
		if !id.IsZero() && len(cs) > 0 {
			u.configs++
		}
		u.changes += len(cs)
		for _, c := range cs {
			u.bytes += int64(len(c.Bytes()))
		}
	}
	return u, nil
}

func writeForgetConsequences(w io.Writer, st *project.State, self machine.Machine, others []project.Machine, u usage) {
	fmt.Fprintf(w, "Forgetting project %s removes from this machine only:\n", st.Slug)
	fmt.Fprintf(w, "  %d %s, %d %s, %s in the local store\n",
		u.configs, plural(u.configs, "config", "configs"), u.changes, plural(u.changes, "change", "changes"), byteSize(u.bytes))
	fmt.Fprintln(w, "  its Active config and this machine's live Invites")
	if len(others) > 0 {
		fmt.Fprintf(w, "Other machines of %s keep their copies: %s.\n", st.Slug, machineNames(others))
		fmt.Fprintf(w, "This machine stays a Machine of %s in their logs; to take it out, run\n"+
			"`kith machines remove %s --retired` on an Admin's machine.\n", st.Slug, self.Name)
	}
	fmt.Fprintln(w, "Recovery machines and `kith backup export` files keep their copies too.")
	fmt.Fprintln(w, "Secrets this machine held stay valid: if one leaked, rotate it at its source.")
}

func byteSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}
