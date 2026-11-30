package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/setup"
	"github.com/nd2204/kith/internal/store"
)

func newSetupCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Create or edit kith.yaml for this directory",
		Long: "Ask for the Project, the Config and the keys this app requires, and write\n" +
			"them to the nearest kith.yaml, or to a new one in the current directory.\n" +
			"Named commands and comments already in the file are kept. Only Projects\n" +
			"this machine knows can be chosen; setup never changes a Project.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			existing, err := newSetupFile(env).get()
			if err != nil {
				return err
			}
			path := filepath.Join(env.Dir, setup.FileName)
			var cur setup.Defaults
			if existing != nil {
				path = existing.Path
				cur = setup.Defaults{Project: existing.Project, Config: existing.Config, Requires: existing.Requires}
				fmt.Fprintf(env.Stderr, "Editing %s\n", path)
			}
			dir, err := env.dataDir()
			if err != nil {
				return err
			}
			s, err := store.Open(dir)
			if err != nil {
				return err
			}
			known, err := knownProjects(s)
			if err != nil {
				return err
			}
			if len(known) == 0 {
				return errors.New("no projects on this machine; create one with `kith projects create <slug>` or join one with `kith join <invite>`, then run `kith setup` again")
			}
			proj, err := askProject(env, known, cur.Project)
			if err != nil {
				return err
			}
			d := setup.Defaults{Project: proj.Slug}
			if d.Config, err = askConfig(env, proj, cur); err != nil {
				return err
			}
			if d.Requires, err = askRequires(env, proj, d.Config, cur); err != nil {
				return err
			}
			if err := setup.WriteDefaults(path, d); err != nil {
				return err
			}
			fmt.Fprintf(env.Stderr, "Wrote %s\n", path)
			return nil
		},
	}
}

func askProject(env Env, known []*project.State, cur string) (*project.State, error) {
	slugs := make([]string, 0, len(known))
	for _, p := range known {
		slugs = append(slugs, p.Slug)
	}
	def := ""
	if slices.Contains(slugs, cur) {
		def = cur
	} else if len(slugs) == 1 {
		def = slugs[0]
	}
	answer, err := env.ask(fmt.Sprintf("Project (%s)", strings.Join(slugs, ", ")), def)
	if err != nil {
		return nil, err
	}
	if i := slices.Index(slugs, answer); i >= 0 {
		return known[i], nil
	}
	if answer == "" {
		return nil, fmt.Errorf("no project chosen; projects on this machine:\n%s", listSlugs(known))
	}
	return nil, fmt.Errorf("unknown project %q; projects on this machine:\n%s", answer, listSlugs(known))
}

// askConfig asks for the Setup's Config; "-" or no answer without a default
// leaves it unset.
func askConfig(env Env, proj *project.State, cur setup.Defaults) (string, error) {
	var names []string
	for _, c := range proj.Configs {
		names = append(names, c.Name)
	}
	slices.Sort(names)
	def := ""
	switch {
	case cur.Project == proj.Slug && slices.Contains(names, cur.Config):
		def = cur.Config
	case slices.Contains(names, "dev"):
		def = "dev"
	case len(names) == 1:
		def = names[0]
	}
	answer, err := env.ask(fmt.Sprintf("Config (%s; - for none)", strings.Join(names, ", ")), def)
	if err != nil || answer == "-" || answer == "" {
		return "", err
	}
	if !slices.Contains(names, answer) {
		return "", fmt.Errorf("unknown config %q in project %q", answer, proj.Slug)
	}
	return answer, nil
}

// askRequires asks for the keys the app requires, suggesting those already
// listed, else every key of the chosen Config this machine can read.
func askRequires(env Env, proj *project.State, cfgName string, cur setup.Defaults) ([]string, error) {
	def := cur.Requires
	if len(def) == 0 && cfgName != "" {
		if keys, err := configKeys(env, proj, cfgName); err == nil {
			def = keys
			fmt.Fprintf(env.Stderr, "Keys in %s: %s\n", cfgName, strings.Join(keys, ", "))
		}
	}
	answer, err := env.ask("Requires (comma-separated keys; - for none)", strings.Join(def, ", "))
	if err != nil || answer == "-" || answer == "" {
		return nil, err
	}
	var out []string
	for _, k := range strings.Split(answer, ",") {
		k = strings.TrimSpace(k)
		if k == "" || slices.Contains(out, k) {
			continue
		}
		if err := config.ValidateKey(k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

// configKeys lists the keys of a Config, sorted, when this machine can
// read it.
func configKeys(env Env, proj *project.State, name string) ([]string, error) {
	w, err := openWorkspace(env, proj.Slug)
	if err != nil {
		return nil, err
	}
	cfg, ok := w.proj.ConfigByName(name)
	if !ok {
		return nil, fmt.Errorf("no config %q", name)
	}
	view, err := w.view(w.proj, cfg)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(view))
	for k := range view {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys, nil
}
