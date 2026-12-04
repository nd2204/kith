package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/replicate"
)

// Format floor (PRD 14.2, ADR 0008): a newer kith keeps writing the format
// the Project's floor names, so one upgraded Machine never freezes the
// others. Raising the floor is the one deliberate cut between versions,
// and an Admin makes it, having seen which Machines can follow.

func newProjectsUpgradeCmd(env Env) *cobra.Command {
	var projectFlag string
	var to uint16
	var yes bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Raise the Project's format floor (Admin)",
		Long: "Raise the Project's format floor, so that every Machine writes the newer\n" +
			"format from now on. Machines whose kith cannot read it keep reading and\n" +
			"running secrets as they were, but cannot write to the Project until they\n" +
			"run `kith self-update`. Lists the Machines ready, not ready and never\n" +
			"seen, from what each last said in hello, then asks to confirm.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin("raise the format floor"); err != nil {
				return err
			}
			floor := w.proj.FormatFloor
			if to == 0 {
				to = env.MaxFormat
			}
			switch {
			case to > env.MaxFormat:
				return fmt.Errorf("this kith writes up to format %d, not %d; run `kith self-update` first", env.MaxFormat, to)
			case to <= floor:
				return fmt.Errorf("project %q is already at format floor %d; the floor only rises", w.proj.Slug, floor)
			}
			state, err := env.stateDir()
			if err != nil {
				return err
			}
			addrs, err := replicate.OpenBook(filepath.Join(state, addressBookFile)).Addresses()
			if err != nil {
				return err
			}
			out := cmd.ErrOrStderr()
			fmt.Fprintf(out, "Raising the format floor of project %q from %d to %d.\n", w.proj.Slug, floor, to)
			notReady := w.writeReadiness(out, addrs, to)
			if notReady {
				fmt.Fprintln(out, "Machines not ready keep reading and running their secrets, but cannot write\n"+
					"to the project until they run `kith self-update`.")
			}
			ok, err := env.confirm(fmt.Sprintf("Raise the format floor of %q to %d?", w.proj.Slug, to), yes)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("format floor not raised")
			}
			if err := w.writeProject([]project.Op{project.RaiseFormatFloor{Floor: to}}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "project %s: format floor %d\n", w.proj.Slug, w.proj.FormatFloor)
			return nil
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().Uint16Var(&to, "to", 0, "format to raise the floor to (default: the highest this kith writes)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

// writeReadiness lists the Machines of the Project in three groups by the
// highest format each said it reads in its last hello: ready for format,
// not ready, never seen. It reports whether any is not ready or never seen.
func (w *workspace) writeReadiness(out io.Writer, addrs []replicate.Address, format uint16) bool {
	var ready, notReady, never []string
	for _, m := range w.proj.Machines {
		i := slices.IndexFunc(addrs, func(a replicate.Address) bool { return a.Machine.Equal(m.Key) })
		switch {
		case m.Key.Equal(w.self()):
			ready = append(ready, fmt.Sprintf("%s (this machine)", m.Name))
		case i < 0 || addrs[i].Seen.IsZero(): // only heard of, never said hello
			never = append(never, m.Name)
		case addrs[i].Hello.Format >= format:
			ready = append(ready, fmt.Sprintf("%s  kith %s", m.Name, addrs[i].Hello.Version))
		default:
			h := addrs[i].Hello
			notReady = append(notReady, fmt.Sprintf("%s  kith %s, reads up to format %d", m.Name, h.Version, h.Format))
		}
	}
	for _, g := range []struct {
		title string
		names []string
	}{{"ready", ready}, {"not ready", notReady}, {"never seen", never}} {
		fmt.Fprintf(out, "%s (%d):\n", g.title, len(g.names))
		for _, n := range g.names {
			fmt.Fprintf(out, "  %s\n", n)
		}
	}
	return len(notReady)+len(never) > 0
}
