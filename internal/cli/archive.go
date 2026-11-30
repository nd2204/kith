package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/project"
)

// Archive (PRD 13.4): an Admin stops a Config or a whole Project from being
// used without losing anything. An archived Config still reads; whatever
// would use it or change it refuses and names the unarchive command.

func newConfigsArchiveCmd(env Env, archive bool) *cobra.Command {
	var projectFlag string
	verb, short, long := "archive", "Archive a Config (Admin)",
		"Archive a Config: run, use, secrets set/unset, download and upload refuse it,\n"+
			"while secrets get and its history still read. Archiving a root Config\n"+
			"archives its Branch configs too; to archive an Environment, archive its\n"+
			"root Config."
	if !archive {
		verb, short, long = "unarchive", "Bring back an archived Config (Admin)",
			"Bring back an archived Config, with every Config archived along with it:\n"+
				"unarchiving a root brings back the Branch configs archived with it, not\n"+
				"those archived on their own before."
	}
	cmd := &cobra.Command{
		Use:   verb + " <config>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin(verb + " Configs"); err != nil {
				return err
			}
			cfg, ok := w.proj.ConfigByName(args[0])
			if !ok {
				return fmt.Errorf("unknown config %q in project %q", args[0], w.proj.Slug)
			}
			var op project.Op
			switch {
			case archive && cfg.Archived():
				return fmt.Errorf("config %q is already archived", cfg.Name)
			case archive:
				op = project.ArchiveConfig{Config: cfg.ID}
			case !cfg.Archived():
				return fmt.Errorf("config %q is not archived", cfg.Name)
			case w.proj.Archived():
				return fmt.Errorf("config %q: project %q is archived; unarchive it first with `kith projects unarchive %s`", cfg.Name, w.proj.Slug, w.proj.Slug)
			default:
				if root, ok := w.proj.Config(cfg.Root); ok && root.Archived() {
					return fmt.Errorf("config %q: its root %q is archived; unarchive the root first with `%s`", cfg.Name, root.Name, unarchiveCommand(w.proj, root, false))
				}
				op = project.UnarchiveConfig{Config: cfg.ID}
			}
			return w.writeArchive(cmd.OutOrStdout(), op)
		},
	}
	addProjectFlag(cmd, &projectFlag)
	return cmd
}

func newProjectsArchiveCmd(env Env, archive bool) *cobra.Command {
	verb, short, long := "archive", "Archive a Project and every Config of it (Admin)",
		"Archive a Project: every Config of it not archived yet is archived with it,\n"+
			"and no Environment can be created in it."
	if !archive {
		verb, short, long = "unarchive", "Bring back an archived Project (Admin)",
			"Bring back an archived Project and the Configs archived with it; Configs\n"+
				"archived on their own before stay archived."
	}
	return &cobra.Command{
		Use:   verb + " <project>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, args[0])
			if err != nil {
				return err
			}
			if err := w.requireAdmin(verb + " Projects"); err != nil {
				return err
			}
			var op project.Op = project.ArchiveProject{}
			switch {
			case archive && w.proj.Archived():
				return fmt.Errorf("project %q is already archived", w.proj.Slug)
			case !archive && !w.proj.Archived():
				return fmt.Errorf("project %q is not archived", w.proj.Slug)
			case !archive:
				op = project.UnarchiveProject{}
			}
			return w.writeArchive(cmd.OutOrStdout(), op)
		},
	}
}

func (w *workspace) requireAdmin(what string) error {
	if w.proj.IsAdmin(w.self()) {
		return nil
	}
	return fmt.Errorf("only an Admin can %s; this machine (%s) is not a machine of an Admin Member of %q", what, w.machine.Name, w.proj.Slug)
}

// writeArchive writes op and prints each Config whose archived state it
// changed, one per line, then the Project's if it changed.
func (w *workspace) writeArchive(out io.Writer, op project.Op) error {
	before := map[string]bool{}
	for _, c := range w.proj.Configs {
		before[c.Name] = c.Archived()
	}
	wasArchived := w.proj.Archived()
	if err := w.writeProject([]project.Op{op}); err != nil {
		return err
	}
	verb := map[bool]string{true: "archived", false: "unarchived"}
	if w.proj.Archived() != wasArchived {
		if _, err := fmt.Fprintf(out, "%s project %s\n", verb[w.proj.Archived()], w.proj.Slug); err != nil {
			return err
		}
	}
	for _, c := range w.proj.Configs {
		if c.Archived() != before[c.Name] {
			if _, err := fmt.Fprintf(out, "%s config %s\n", verb[c.Archived()], c.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// usable refuses an archived Config for anything that uses or changes it.
func (w *workspace) usable(cfg project.Config) error {
	if !cfg.Archived() {
		return nil
	}
	return fmt.Errorf("config %q is archived; bring it back with `%s`", cfg.Name, unarchiveCommand(w.proj, cfg, false))
}

// unarchiveCommand is the first command that brings back cfg, archived in
// st: the Project's, then its root's, then its own. withProject names the
// Project in a configs command too, for when it is not the selected one.
func unarchiveCommand(st *project.State, cfg project.Config, withProject bool) string {
	if st.Archived() {
		return "kith projects unarchive " + st.Slug
	}
	name := cfg.Name
	if root, ok := st.Config(cfg.Root); ok && cfg.IsBranch() && root.Archived() {
		name = root.Name
	}
	if withProject {
		return "kith configs unarchive -p " + st.Slug + " " + name
	}
	return "kith configs unarchive " + name
}
