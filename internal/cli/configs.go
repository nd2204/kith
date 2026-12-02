package cli

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/resolve"
	"github.com/nd2204/kith/internal/store"
)

// workspace is what a command working on one Project needs: the store, this
// Machine and the Project's state.
type workspace struct {
	env     Env
	store   *store.Store
	machine machine.Machine
	keys    machine.Keys
	proj    *project.State
	setup   *setupFile
}

func openWorkspace(env Env, projectFlag string) (*workspace, error) {
	sf := newSetupFile(env)
	proj, err := selectProject(env, projectFlag, sf)
	if err != nil {
		return nil, err
	}
	dir, err := env.dataDir()
	if err != nil {
		return nil, err
	}
	s, err := env.openStore(dir)
	if err != nil {
		return nil, err
	}
	m, keys, err := machine.Load(dir, env.Keyring)
	if err != nil {
		return nil, err
	}
	return &workspace{env: env, store: s, machine: m, keys: keys, proj: proj, setup: sf}, nil
}

func (w *workspace) self() ed25519.PublicKey { return w.machine.SigningKey }

// writeProject signs ops as the next Change of the Project log, stores it
// and refreshes w.proj.
func (w *workspace) writeProject(ops []project.Op) error {
	c, err := project.Build(w.proj.NextDraft(ops, w.env.Now()), w.keys.Signing)
	if err != nil {
		return err
	}
	return w.putProject(c)
}

func (w *workspace) putProject(c change.Change) error {
	log := w.store.Log(w.proj.ID, change.ConfigID{})
	if err := log.Put(c); err != nil {
		return err
	}
	cs, err := log.All()
	if err != nil {
		return err
	}
	st, err := project.Replay(cs)
	if err != nil {
		return err
	}
	for _, e := range st.Log {
		if e.Change.Hash() == c.Hash() && e.Status != project.Valid {
			return fmt.Errorf("the Project log rejected the change: %s", e.Reason)
		}
	}
	w.proj = st
	return nil
}

// createConfigLogs writes the first Change of each Config's log: its data
// key wrapped to the Machines with a Grant.
func (w *workspace) createConfigLogs(cfgs []project.Config) error {
	for _, cfg := range cfgs {
		c, err := config.Create(w.proj, cfg, w.env.Now(), w.keys.Signing)
		if err != nil {
			return err
		}
		if err := w.store.Log(w.proj.ID, cfg.ID).Put(c); err != nil {
			return err
		}
	}
	return nil
}

// selectConfig picks the Config a command works on (PRD 5.4): -c, then
// $KITH_CONFIG, then the Active config set by `kith use`, then the config
// of the nearest kith.yaml when it names this Project, then the only Config
// of the Project.
func (w *workspace) selectConfig(flag string) (project.Config, error) {
	name, from := flag, ""
	if name == "" {
		name, from = w.env.Getenv("KITH_CONFIG"), "KITH_CONFIG"
	}
	if name == "" {
		active, err := w.env.activeConfig(w.proj.ID)
		if err != nil {
			return project.Config{}, err
		}
		if _, ok := w.proj.ConfigByName(active); ok || active == "" {
			name, from = active, "the Active config set by `kith use`"
		} else {
			fmt.Fprintf(w.env.Stderr, "kith: warning: the Active config %q of project %q no longer exists; ignoring it\n", active, w.proj.Slug)
		}
	}
	if name == "" {
		s, err := w.setup.get()
		if err != nil {
			return project.Config{}, err
		}
		if s != nil && s.Project == w.proj.Slug {
			name, from = s.Config, s.Path
		}
	}
	if name == "" {
		live := w.liveConfigs()
		switch {
		case len(w.proj.Configs) == 0:
			return project.Config{}, fmt.Errorf("project %q has no configs; create one with `kith environments create <slug>`", w.proj.Slug)
		case len(live) == 0:
			return project.Config{}, fmt.Errorf("every config of project %q is archived; see them with `kith configs list --archived`", w.proj.Slug)
		case len(live) == 1:
			return live[0], nil
		}
		return project.Config{}, fmt.Errorf("several configs in project %q; choose one with -c, KITH_CONFIG, `kith use` or kith.yaml:\n%s", w.proj.Slug, w.listConfigs())
	}
	if cfg, ok := w.proj.ConfigByName(name); ok {
		return cfg, nil
	}
	if flag == "" {
		return project.Config{}, fmt.Errorf("unknown config %q (from %s) in project %q; configs:\n%s", name, from, w.proj.Slug, w.listConfigs())
	}
	return project.Config{}, fmt.Errorf("unknown config %q in project %q; configs:\n%s", name, w.proj.Slug, w.listConfigs())
}

// liveConfigs returns the Configs of the Project not archived.
func (w *workspace) liveConfigs() []project.Config {
	var out []project.Config
	for _, c := range w.proj.Configs {
		if !c.Archived() {
			out = append(out, c)
		}
	}
	return out
}

// listConfigs lists the names of the Configs not archived, for an error.
func (w *workspace) listConfigs() string {
	var names []string
	for _, c := range w.liveConfigs() {
		names = append(names, "  "+c.Name)
	}
	slices.Sort(names)
	return strings.Join(names, "\n")
}

// readConfig replays cfg's log as this Machine reads it.
func (w *workspace) readConfig(cfg project.Config) (*config.State, error) {
	return w.readConfigIn(w.proj, cfg)
}

// readConfigIn replays the log of cfg, a Config of proj, as this Machine
// reads it. It fails when the Machine may not read cfg, since even the key
// names are encrypted: it needs a Grant on cfg or on a Branch config of it.
func (w *workspace) readConfigIn(proj *project.State, cfg project.Config) (*config.State, error) {
	if !proj.CanRead(cfg.ID, w.self()) {
		return nil, w.noGrant(cfg)
	}
	cs, err := w.store.Log(proj.ID, cfg.ID).All()
	if err != nil {
		return nil, err
	}
	st, err := config.Replay(proj, cfg, cs, w.keys.Identity)
	if err != nil {
		return nil, err
	}
	if n := st.Unreadable(); n > 0 {
		if _, warned := w.env.call.frozen.LoadOrStore(cfg.ID, true); !warned {
			fmt.Fprintf(w.env.Stderr, "kith: warning: config %q has %d %s written by a newer kith; using it as it was before them. Run `kith self-update`.\n",
				cfg.Name, n, plural(n, "change", "changes"))
		}
	}
	if !st.CanRead() {
		return nil, fmt.Errorf("no Grant yet: config %q's data key has not been wrapped for this machine; it will be once a machine holding %q syncs", cfg.Name, cfg.Name)
	}
	return st, nil
}

func (w *workspace) noGrant(cfg project.Config) error {
	return fmt.Errorf("no Grant: this machine (%s) has no Grant on config %q", w.machine.Name, cfg.Name)
}

// value is one key of a Config as this Machine reads it.
type value struct {
	raw string
	// from is the root Config a Branch config inherits the key from, ""
	// when the Config sets it.
	from string
	// override is set on a key a Branch config sets over its root.
	override bool
}

// source is where the value comes from, as `kith secrets` shows it: "ref"
// (holds a reference), "↳ <root>" (inherited), "override" (set in the
// Branch config) or "" (set in a root Config).
func (v value) source() string {
	switch {
	case resolve.HasReference(v.raw):
		return "ref"
	case v.from != "":
		return "↳ " + v.from
	case v.override:
		return "override"
	}
	return ""
}

// configView is a Config as this Machine reads it: a Branch config laid
// over its root, key by key.
type configView struct {
	// values are raw, references unexpanded.
	values map[string]value
	// conflicts are the Conflicts behind the view's keys, by key: the
	// Config's own and, for a Branch config, its root's on the keys it
	// inherits. A key whose value in use is an unset has a Conflict but no
	// value.
	conflicts map[string]keyConflict
	// flagged are the keys flagged as needing rotation: the Config's own
	// and, for a Branch config, its root's on the keys it inherits.
	flagged map[string]bool
	// rejected are the Changes of the Config's log, and its root's, that
	// a Machine wrote after its Grant was revoked: the root's first, the
	// first rootRejected of them.
	rejected     []config.Entry
	rootRejected int
	// frozen counts the Changes of the Config's log, and its root's, that
	// a newer kith wrote.
	frozen int
}

// keyConflict is a Conflict with the Config whose log holds it.
type keyConflict struct {
	in project.Config
	config.Conflict
}

// view reads cfg, a Config of proj.
func (w *workspace) view(proj *project.State, cfg project.Config) (configView, error) {
	own, err := w.readConfigIn(proj, cfg)
	if err != nil {
		return configView{}, err
	}
	out := configView{values: map[string]value{}, conflicts: map[string]keyConflict{}, flagged: map[string]bool{}}
	if cfg.IsBranch() {
		root, ok := proj.Config(cfg.Root)
		if !ok {
			return configView{}, fmt.Errorf("config %q: its root is missing", cfg.Name)
		}
		rst, err := w.readConfigIn(proj, root)
		if err != nil {
			return configView{}, err
		}
		for _, k := range rst.Keys() {
			v, _ := rst.Get(k)
			out.values[k] = value{raw: v, from: root.Name}
		}
		for _, c := range rst.Conflicts() {
			if _, overridden := own.Get(c.Key); !overridden {
				out.conflicts[c.Key] = keyConflict{in: root, Conflict: c}
			}
		}
		for _, k := range rst.Flagged() {
			if _, overridden := own.Get(k); !overridden {
				out.flagged[k] = true
			}
		}
		out.rejected = append(out.rejected, rst.RejectedFromRevoked()...)
		out.rootRejected = len(out.rejected)
		out.frozen += rst.Unreadable()
	}
	for _, k := range own.Keys() {
		v, _ := own.Get(k)
		out.values[k] = value{raw: v, override: cfg.IsBranch()}
	}
	for _, c := range own.Conflicts() {
		out.conflicts[c.Key] = keyConflict{in: cfg, Conflict: c}
	}
	for _, k := range own.Flagged() {
		out.flagged[k] = true
	}
	out.rejected = append(out.rejected, own.RejectedFromRevoked()...)
	out.frozen += own.Unreadable()
	return out, nil
}

// source reads Configs for resolve, in this Machine's Projects by slug.
// It keeps the Conflicts behind every key a lookup read, for warn.
type source struct {
	w     *workspace
	known []*project.State
	views map[string]configView
	read  []keyConflict
}

func (s *source) Read(r resolve.Ref) {
	if c, ok := s.views[r.Project+"."+r.Config].conflicts[r.Key]; ok {
		s.note(c)
	}
}

// note keeps c once.
func (s *source) note(c keyConflict) {
	if !slices.ContainsFunc(s.read, func(o keyConflict) bool { return o.in.ID == c.in.ID && o.Key == c.Key }) {
		s.read = append(s.read, c)
	}
}

// warn tells on stderr about every Conflict noted: the value in use was
// chosen by kith, not by a person (PRD 12.5).
func (s *source) warn() {
	for _, c := range s.read {
		in := c.Values[0]
		from := "an unknown machine"
		if m, ok := s.w.proj.Machine(in.Author); ok {
			from = m.Name
		}
		what := "the value from " + from
		if in.Unset {
			what = "the unset from " + from
		}
		fmt.Fprintf(s.w.env.Stderr, "kith: warning: conflict on %s in config %q: %d concurrent values; using %s. Settle it with `kith secrets resolve %s -c %s`.\n",
			c.Key, c.in.Name, len(c.Values), what, c.Key, c.in.Name)
	}
}

func (s *source) Keys(slug, name string) (map[string]string, error) {
	proj := s.w.proj
	if slug != proj.Slug {
		if s.known == nil {
			known, err := knownProjects(s.w.store)
			if err != nil {
				return nil, err
			}
			s.known = known
		}
		i := slices.IndexFunc(s.known, func(p *project.State) bool { return p.Slug == slug })
		if i < 0 {
			return nil, errors.New("no such project on this machine")
		}
		proj = s.known[i]
	}
	cfg, ok := proj.ConfigByName(name)
	if !ok {
		return nil, errors.New("no such config")
	}
	view, err := s.w.view(proj, cfg)
	if err != nil {
		return nil, err
	}
	if s.views == nil {
		s.views = map[string]configView{}
	}
	s.views[slug+"."+name] = view
	out := make(map[string]string, len(view.values))
	for k, v := range view.values {
		out[k] = v.raw
	}
	return out, nil
}

// resolveMachine finds a Machine by name or by a fingerprint prefix of at
// least 8 hex digits (PRD 10.8). A name match wins over a prefix match.
func resolveMachine(st *project.State, ref string) (project.Machine, error) {
	for _, m := range st.Machines {
		if m.Name == ref {
			return m, nil
		}
	}
	if len(ref) >= 8 {
		var found []project.Machine
		for _, m := range st.Machines {
			if strings.HasPrefix(fingerprint(m.Key), strings.ToLower(ref)) {
				found = append(found, m)
			}
		}
		switch len(found) {
		case 1:
			return found[0], nil
		case 0:
		default:
			return project.Machine{}, fmt.Errorf("machine %q is ambiguous: it prefixes several fingerprints; give more digits", ref)
		}
	}
	return project.Machine{}, fmt.Errorf("no machine %q in project %q (give a name or at least 8 hex digits of a fingerprint)", ref, st.Slug)
}

func newEnvironmentsCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "environments",
		Short: "Create Environments",
	}
	cmd.AddCommand(newEnvironmentsCreateCmd(env))
	return cmd
}

func newEnvironmentsCreateCmd(env Env) *cobra.Command {
	var projectFlag string
	var grants []string
	cmd := &cobra.Command{
		Use:   "create <slug>",
		Short: "Create an Environment and its root Config (Admin)",
		Long: "Create an Environment and its root Config of the same name, in one Change\n" +
			"of the Project log. The Config is granted to this machine, or to the\n" +
			"machines given with --grant, which replaces that list: a machine left out\n" +
			"does not keep the Config's data key.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := args[0]
			if err := project.ValidateEnvironment(slug); err != nil {
				return err
			}
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if !w.proj.IsAdmin(w.self()) {
				return fmt.Errorf("only an Admin can create Environments; this machine (%s) is not a machine of an Admin Member of %q", w.machine.Name, w.proj.Slug)
			}
			if w.proj.Archived() {
				return fmt.Errorf("project %q is archived; bring it back with `kith projects unarchive %s`", w.proj.Slug, w.proj.Slug)
			}
			if _, ok := w.proj.ConfigByName(slug); ok {
				return fmt.Errorf("config %q already exists in project %q", slug, w.proj.Slug)
			}
			granted, err := grantList(w, grants)
			if err != nil {
				return err
			}
			id := project.NewConfigID()
			ops := []project.Op{project.CreateEnvironment{Config: id, Slug: slug}}
			var names []string
			for _, m := range granted {
				ops = append(ops, project.AddGrant{Config: id, Machine: m.Key})
				names = append(names, m.Name)
			}
			if err := w.writeProject(ops); err != nil {
				return err
			}
			cfg, _ := w.proj.ConfigByName(slug)
			if err := w.createConfigLogs([]project.Config{cfg}); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "environment: %s\nconfig:      %s\ngrants:      %s\n",
				slug, slug, strings.Join(names, ", "))
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringArrayVar(&grants, "grant", nil, "machine to grant the Config to, by name or fingerprint prefix (repeatable; default: this machine)")
	return cmd
}

// grantList resolves --grant values; none means this machine.
func grantList(w *workspace, refs []string) ([]project.Machine, error) {
	if len(refs) == 0 {
		m, ok := w.proj.Machine(w.self())
		if !ok {
			return nil, errors.New("this machine is not in the Project")
		}
		return []project.Machine{m}, nil
	}
	var out []project.Machine
	for _, ref := range refs {
		m, err := resolveMachine(w.proj, ref)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(out, func(o project.Machine) bool { return o.Key.Equal(m.Key) }) {
			out = append(out, m)
		}
	}
	return out, nil
}

func addConfigFlag(cmd *cobra.Command, name *string) {
	cmd.Flags().StringVarP(name, "config", "c", "", "Config to use (default: $KITH_CONFIG, else the Active config set by kith use, else kith.yaml, else the only Config of the Project)")
}

func newConfigsCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "configs",
		Short: "Inspect Configs",
	}
	cmd.AddCommand(newConfigsCreateCmd(env), newConfigsListCmd(env),
		newConfigsArchiveCmd(env, true), newConfigsArchiveCmd(env, false), newConfigsLogCmd(env), newConfigsRollbackCmd(env))
	return cmd
}

func newConfigsCreateCmd(env Env) *cobra.Command {
	var projectFlag string
	var grants []string
	cmd := &cobra.Command{
		Use:   "create <env>_<suffix>",
		Short: "Create a Branch config (Admin)",
		Long: "Create a Branch config inheriting from the root Config named before the\n" +
			"first `_`: it overrides the root key by key, and `unset` in it drops the\n" +
			"override. The Config is granted to this machine, or to the machines given\n" +
			"with --grant; a Grant on it includes reading its root.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			rootName, err := project.ValidateBranch(name)
			if err != nil {
				return err
			}
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if !w.proj.IsAdmin(w.self()) {
				return fmt.Errorf("only an Admin can create Configs; this machine (%s) is not a machine of an Admin Member of %q", w.machine.Name, w.proj.Slug)
			}
			if _, ok := w.proj.ConfigByName(name); ok {
				return fmt.Errorf("config %q already exists in project %q", name, w.proj.Slug)
			}
			root, ok := w.proj.ConfigByName(rootName)
			if !ok {
				return fmt.Errorf("root config %q does not exist in project %q; create it with `kith environments create %s`", rootName, w.proj.Slug, rootName)
			}
			if root.Archived() {
				return fmt.Errorf("root config %q is archived; bring it back with `%s`", root.Name, unarchiveCommand(w.proj, root, false))
			}
			granted, err := grantList(w, grants)
			if err != nil {
				return err
			}
			id := project.NewConfigID()
			ops := []project.Op{project.CreateBranch{Config: id, Root: root.ID, Name: name}}
			var names []string
			for _, m := range granted {
				ops = append(ops, project.AddGrant{Config: id, Machine: m.Key})
				names = append(names, m.Name)
			}
			if err := w.writeProject(ops); err != nil {
				return err
			}
			cfg, _ := w.proj.ConfigByName(name)
			if err := w.createConfigLogs([]project.Config{cfg}); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "config:      %s\ninherits:    %s\ngrants:      %s\n",
				name, root.Name, strings.Join(names, ", "))
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringArrayVar(&grants, "grant", nil, "machine to grant the Config to, by name or fingerprint prefix (repeatable; default: this machine)")
	return cmd
}

// configJSON is one Config in `configs list --json`; stable for kith 1.x.
type configJSON struct {
	Name        string   `json:"name"`
	ID          string   `json:"id"`
	Environment string   `json:"environment"`
	Inherits    string   `json:"inherits,omitempty"`
	Grants      int      `json:"grants"`
	Granted     bool     `json:"granted"`
	Status      []string `json:"status"`
}

func newConfigsListCmd(env Env) *cobra.Command {
	var projectFlag string
	var asJSON, withArchived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the Configs of a Project",
		Long:  "List the Configs of a Project; archived ones only with --archived.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			cfgs := slices.Clone(w.proj.Configs)
			slices.SortFunc(cfgs, func(a, b project.Config) int { return strings.Compare(a.Name, b.Name) })
			out := make([]configJSON, 0, len(cfgs))
			for _, c := range cfgs {
				if c.Archived() && !withArchived {
					continue
				}
				j := configJSON{
					Name: c.Name, ID: hex.EncodeToString(c.ID[:]), Environment: c.Environment,
					Grants: len(c.Grants), Granted: w.proj.HasGrant(c.ID, w.self()), Status: []string{},
				}
				if root, ok := w.proj.Config(c.Root); ok && c.IsBranch() {
					j.Inherits = root.Name
				}
				if c.Archived() {
					j.Status = append(j.Status, "archived")
				} else if !j.Granted {
					j.Status = append(j.Status, "no grant")
				}
				if !c.Archived() && w.proj.CanRead(c.ID, w.self()) {
					if st, err := w.readConfig(c); err == nil {
						if n := len(st.Conflicts()); n > 0 {
							j.Status = append(j.Status, fmt.Sprintf("⚠%d %s", n, plural(n, "conflict", "conflicts")))
						}
						if len(st.Exposed(w.proj, c)) > 0 {
							j.Status = append(j.Status, "⟳ rotation pending")
						}
					}
				}
				out = append(out, j)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tENVIRONMENT\tINHERITS\tGRANTS\tSTATUS")
			for _, c := range out {
				inherits := c.Inherits
				if inherits == "" {
					inherits = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", c.Name, c.Environment, inherits, c.Grants, strings.Join(c.Status, ", "))
			}
			return tw.Flush()
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	cmd.Flags().BoolVar(&withArchived, "archived", false, "include archived Configs")
	return cmd
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// secretsFlags are the flags every secrets command takes.
type secretsFlags struct {
	project, config string
	// sync is --sync, which only commands that read take.
	sync bool
}

func (f *secretsFlags) add(cmd *cobra.Command) {
	addProjectFlag(cmd, &f.project)
	addConfigFlag(cmd, &f.config)
}

// addRead adds the flags of a command that reads: add's, and --sync.
func (f *secretsFlags) addRead(cmd *cobra.Command) {
	f.add(cmd)
	cmd.Flags().BoolVar(&f.sync, "sync", false,
		fmt.Sprintf("pull from the other Machines first, for at most %v, then read", pullTimeout))
}

// open returns the workspace and the selected Config, pulling first on
// --sync.
func (f *secretsFlags) open(env Env) (*workspace, project.Config, error) {
	if f.sync {
		env.pull()
	}
	w, err := openWorkspace(env, f.project)
	if err != nil {
		return nil, project.Config{}, err
	}
	cfg, err := w.selectConfig(f.config)
	if err != nil {
		return nil, project.Config{}, err
	}
	return w, cfg, nil
}

// secretJSON is one key in `secrets --json`; stable for kith 1.x. Value is
// present only with --reveal.
type secretJSON struct {
	Key    string   `json:"key"`
	Value  *string  `json:"value,omitempty"`
	Source string   `json:"source"`
	Flags  []string `json:"flags"`
}

const masked = "********"

func newSecretsCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var reveal, asJSON bool
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "List and change the keys of a Config",
		Long:  "Without a subcommand, list the keys of a Config with their values masked.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			view, err := w.view(w.proj, cfg)
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(view.values))
			for k := range view.values {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			w.reportRejected(view.rejected)
			var out []secretJSON
			for _, k := range keys {
				j := secretJSON{Key: k, Source: view.values[k].source(), Flags: []string{}}
				if _, ok := view.conflicts[k]; ok {
					j.Flags = append(j.Flags, "conflict")
				}
				if view.flagged[k] {
					j.Flags = append(j.Flags, "rotate")
				}
				if reveal {
					v := view.values[k].raw
					j.Value = &v
				}
				out = append(out, j)
			}
			if asJSON {
				if out == nil {
					out = []secretJSON{}
				}
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE\tFLAGS")
			for _, s := range out {
				v := masked
				if s.Value != nil {
					v = oneLine(*s.Value)
				}
				src := s.Source
				if src == "" {
					src = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Key, v, src, strings.Join(s.Flags, ","))
			}
			return tw.Flush()
		},
	}
	flags.addRead(cmd)
	cmd.Flags().BoolVar(&reveal, "reveal", false, "show values")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	cmd.AddCommand(newSecretsGetCmd(env), newSecretsSetCmd(env), newSecretsUnsetCmd(env),
		newSecretsDownloadCmd(env), newSecretsUploadCmd(env), newSecretsResolveCmd(env),
		newSecretsFlagCmd(env), newSecretsUnflagCmd(env), newSecretsHistoryCmd(env),
		newSecretsRollbackCmd(env), newSecretsReapplyCmd(env))
	return cmd
}

// oneLine keeps a multi-line value on one table row.
func oneLine(v string) string {
	return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(v)
}

func newSecretsGetCmd(env Env) *cobra.Command {
	var flags secretsFlags
	cmd := &cobra.Command{
		Use:   "get <KEY>",
		Short: "Print the value of a key",
		Long: "Print the value of a key, references expanded, exactly as stored otherwise;\n" +
			"a newline is added only when stdout is a terminal.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			view, err := w.view(w.proj, cfg)
			if err != nil {
				return err
			}
			src := &source{w: w}
			if _, ok := view.values[args[0]]; !ok {
				if c, ok := view.conflicts[args[0]]; ok {
					src.note(c)
					src.warn()
				}
				return fmt.Errorf("key %q not found in config %q", args[0], cfg.Name)
			}
			v, err := resolve.Get(src, resolve.Ref{Project: w.proj.Slug, Config: cfg.Name, Key: args[0]})
			src.warn()
			if err != nil {
				return err
			}
			if isTerminal(cmd.OutOrStdout()) && !strings.HasSuffix(v, "\n") {
				v += "\n"
			}
			_, err = io.WriteString(cmd.OutOrStdout(), v)
			return err
		},
	}
	flags.addRead(cmd)
	return cmd
}

func newSecretsSetCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var fromFile string
	var asBase64 bool
	cmd := &cobra.Command{
		Use:   "set <KEY> [value]",
		Short: "Set a key; without a value, read it from stdin",
		Long: "Set a key in a Config. The change is written locally and always succeeds,\n" +
			"offline too. Without a value argument the value is read from stdin: one\n" +
			"hidden line on a terminal, else everything up to end of input, as is.\n\n" +
			"--from-file <path|-> stores a file as is. Values are UTF-8 text without\n" +
			"NUL bytes, so a binary file (a keystore) needs --base64, which stores it\n" +
			"base64-encoded; the 64 KiB limit counts the encoded size. A Secret file\n" +
			"with `decode: base64` writes the bytes back for `kith run`.",
		Args: rangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := config.ValidateKey(key); err != nil {
				return err
			}
			fromFileSet := cmd.Flags().Changed("from-file")
			switch {
			case fromFileSet && len(args) == 2:
				return errors.New("give the value as an argument or with --from-file, not both")
			case asBase64 && !fromFileSet:
				return errors.New("--base64 goes with --from-file")
			}
			var value string
			switch {
			case fromFileSet:
				v, err := readFileValue(env, fromFile, asBase64)
				if err != nil {
					return err
				}
				value = v
			case len(args) == 2:
				value = args[1]
			default:
				v, err := readValue(env, key)
				if err != nil {
					return err
				}
				value = v
			}
			_, err := writeSecrets(env, flags, config.Set{Key: key, Value: value})
			return err
		},
	}
	flags.add(cmd)
	cmd.Flags().StringVar(&fromFile, "from-file", "", "store the contents of `file` (- for stdin) as is")
	cmd.Flags().BoolVar(&asBase64, "base64", false, "with --from-file: store the file base64-encoded, for binary files")
	return cmd
}

// readFileValue reads the value of `secrets set --from-file`: the file at
// path, or stdin for `-`, as is, or base64-encoded with asBase64. Nothing
// is guessed from the file's name or content.
func readFileValue(env Env, path string, asBase64 bool) (string, error) {
	var r io.Reader = env.Stdin
	name := "stdin"
	if path != "-" {
		f, err := os.Open(env.path(path))
		if err != nil {
			return "", err
		}
		defer f.Close()
		r, name = f, path
	}
	// One byte past the limit is enough to know it is too big.
	data, err := io.ReadAll(io.LimitReader(r, config.MaxValueSize+1))
	if err != nil {
		return "", err
	}
	if asBase64 {
		return base64.StdEncoding.EncodeToString(data), nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("%s is not UTF-8 text without NUL bytes; store a binary file with --base64, and write it back with `decode: base64` in files", name)
	}
	return string(data), nil
}

func newSecretsUnsetCmd(env Env) *cobra.Command {
	var flags secretsFlags
	cmd := &cobra.Command{
		Use:   "unset <KEY>",
		Short: "Remove a key",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := writeSecrets(env, flags, config.Unset{Key: args[0]})
			return err
		},
	}
	flags.add(cmd)
	return cmd
}

// writeSecrets writes ops as one Change of the selected Config and returns
// that Config's name.
func writeSecrets(env Env, flags secretsFlags, ops ...config.Op) (string, error) {
	var name string
	err := writeOps(env, flags, func(cfg project.Config, _ *config.State) ([]config.Op, error) {
		name = cfg.Name
		return ops, nil
	})
	return name, err
}

// writeOps writes the ops build returns, from the selected Config as this
// Machine reads it, as one Change of that Config.
func writeOps(env Env, flags secretsFlags, build func(project.Config, *config.State) ([]config.Op, error)) error {
	w, cfg, err := flags.open(env)
	if err != nil {
		return err
	}
	if err := w.usable(cfg); err != nil {
		return err
	}
	if !w.proj.HasGrant(cfg.ID, w.self()) {
		return w.noGrant(cfg)
	}
	st, err := w.readConfig(cfg)
	if err != nil {
		return err
	}
	ops, err := build(cfg, st)
	if err != nil {
		return err
	}
	c, err := st.Write(ops, env.Now(), w.keys.Signing)
	if err != nil {
		return err
	}
	return w.store.Log(w.proj.ID, cfg.ID).Put(c)
}

// readValue reads a value from stdin: a hidden line on a terminal, else
// everything up to end of input.
func readValue(env Env, key string) (string, error) {
	if f, ok := env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintf(env.Stderr, "Value for %s: ", key)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(env.Stderr)
		return string(b), err
	}
	b, err := io.ReadAll(io.LimitReader(env.Stdin, config.MaxValueSize+1))
	return string(b), err
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// reportRejected warns on stderr of the Changes rejected because a Machine
// wrote them after its Grant was revoked, by Machine (PRD 12.4).
func (w *workspace) reportRejected(rejected []config.Entry) {
	counts := map[string]int{}
	var names []string
	for _, e := range rejected {
		name, ok := w.proj.MachineName(e.Change.Header().Author)
		if !ok {
			name = fingerprint(e.Change.Header().Author)[:16]
		}
		if counts[name] == 0 {
			names = append(names, name)
		}
		counts[name]++
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(w.env.Stderr, "kith: warning: %d %s rejected from revoked machine %s\n",
			counts[n], plural(counts[n], "Change", "Changes"), n)
	}
}
