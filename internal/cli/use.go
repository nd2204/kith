package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/setup"
)

func newUseCmd(env Env) *cobra.Command {
	var projectFlag string
	var all bool
	cmd := &cobra.Command{
		Use:   "use <config>",
		Short: "Set the Active config of a Project on this machine",
		Long: "Set the Config this machine uses for a Project when a command names none.\n" +
			"It is kept per Project, not per directory, so it applies to every worktree.\n" +
			"-c and KITH_CONFIG still win over it; it wins over kith.yaml.\n\n" +
			"With --all, set it for every Project whose kith.yaml lies under the git\n" +
			"root and which has a Config of that name; the others are reported.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := setup.ValidateConfigName(name); err != nil {
				return err
			}
			if all {
				if projectFlag != "" {
					return fmt.Errorf("--all and -p do not go together")
				}
				return useAll(env, cmd, name)
			}
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			cfg, ok := w.proj.ConfigByName(name)
			if !ok {
				return fmt.Errorf("unknown config %q in project %q; configs:\n%s", name, w.proj.Slug, w.listConfigs())
			}
			if err := useConfig(w, cfg); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", w.proj.Slug, name)
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().BoolVar(&all, "all", false, "set it for every Project with a kith.yaml under the git root")
	return cmd
}

// useConfig makes cfg the Active config of its Project on this machine.
func useConfig(w *workspace, cfg project.Config) error {
	if err := w.usable(cfg); err != nil {
		return err
	}
	if err := w.env.setActiveConfigs(map[change.ProjectID]string{w.proj.ID: cfg.Name}); err != nil {
		return err
	}
	if !w.proj.CanRead(cfg.ID, w.self()) {
		fmt.Fprintf(w.env.Stderr, "kith: warning: %v\n", w.noGrant(cfg))
	}
	return nil
}

// useAll sets name as the Active config of every Project named by a
// kith.yaml under the git root that has such a Config.
func useAll(env Env, cmd *cobra.Command, name string) error {
	paths, err := setup.Scan(env.Dir)
	if err != nil {
		return err
	}
	dir, err := env.dataDir()
	if err != nil {
		return err
	}
	s, err := env.openStore(dir)
	if err != nil {
		return err
	}
	known, err := knownProjects(s)
	if err != nil {
		return err
	}
	var slugs []string
	for _, p := range paths {
		st, err := setup.Read(p)
		if err != nil {
			fmt.Fprintf(env.Stderr, "kith: skipped: %v\n", err)
			continue
		}
		if st.Project != "" && !slices.Contains(slugs, st.Project) {
			slugs = append(slugs, st.Project)
		}
	}
	if len(slugs) == 0 {
		return fmt.Errorf("no kith.yaml naming a project under %s", setupRoot(env.Dir))
	}
	slices.Sort(slugs)
	set := map[change.ProjectID]string{}
	var done []string
	for _, slug := range slugs {
		i := slices.IndexFunc(known, func(p *project.State) bool { return p.Slug == slug })
		if i < 0 {
			fmt.Fprintf(env.Stderr, "kith: %s: not a project on this machine\n", slug)
			continue
		}
		cfg, ok := known[i].ConfigByName(name)
		if !ok {
			fmt.Fprintf(env.Stderr, "kith: %s: has no config %q\n", slug, name)
			continue
		}
		if cfg.Archived() {
			fmt.Fprintf(env.Stderr, "kith: %s: config %q is archived; bring it back with `%s`\n", slug, name, unarchiveCommand(known[i], cfg, true))
			continue
		}
		set[known[i].ID] = name
		done = append(done, slug)
	}
	if err := env.setActiveConfigs(set); err != nil {
		return err
	}
	for _, slug := range done {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", slug, name); err != nil {
			return err
		}
	}
	return nil
}

// setupRoot is where `use --all` and the TUI look for kith.yaml files.
func setupRoot(dir string) string {
	if r := setup.GitRoot(dir); r != "" {
		return r
	}
	return dir
}
