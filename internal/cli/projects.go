package cli

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

func newProjectsCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "Create and inspect Projects",
	}
	cmd.AddCommand(newProjectsCreateCmd(env), newProjectsLogCmd(env),
		newProjectsArchiveCmd(env, true), newProjectsArchiveCmd(env, false),
		newProjectsUpgradeCmd(env), newProjectsForgetCmd(env), newProjectsListCmd(env))
	return cmd
}

func newProjectsCreateCmd(env Env) *cobra.Command {
	var environments []string
	var member string
	cmd := &cobra.Command{
		Use:   "create <slug>",
		Short: "Create a Project with you as its founding Admin",
		Long: "Create a Project: its first Change names you as the founding Admin Member\n" +
			"and this computer as that Member's Machine. Initializes the Machine first\n" +
			"if needed. The founding Member is --member, else asked for, defaulting\n" +
			"to $USER. --environments creates Environments in the same Change, each\n" +
			"granted to this machine.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := args[0]
			if err := project.ValidateSlug(slug); err != nil {
				return err
			}
			for _, e := range environments {
				if err := project.ValidateEnvironment(e); err != nil {
					return err
				}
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
			if slices.ContainsFunc(known, func(p *project.State) bool { return p.Slug == slug }) {
				return fmt.Errorf("project %q already exists on this machine", slug)
			}
			member, err := foundingMember(env, member)
			if err != nil {
				return err
			}
			m, keys, err := loadOrInitMachine(env, dir, true)
			if err != nil {
				return err
			}
			genesis, err := project.Create(project.Founding{
				Slug:         slug,
				Member:       member,
				MachineName:  m.Name,
				Recipient:    m.Recipient.String(),
				Environments: environments,
				Now:          env.Now(),
			}, keys.Signing)
			if err != nil {
				return err
			}
			id := genesis.Header().Project
			if err := s.Log(id, change.ConfigID{}).Put(genesis); err != nil {
				return err
			}
			st, err := project.Replay([]change.Change{genesis})
			if err != nil {
				return err
			}
			w := &workspace{env: env, store: s, machine: m, keys: keys, proj: st}
			if err := w.createConfigLogs(st.Configs); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"project:     %s\nid:          %s\nmember:      %s (admin)\nmachine:     %s\n",
				slug, id, member, m.Name)
			if err == nil && len(environments) > 0 {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "environments: %s\n", strings.Join(environments, ", "))
			}
			return err
		},
	}
	cmd.Flags().StringSliceVar(&environments, "environments", nil, "Environments to create with the Project, comma-separated")
	cmd.Flags().StringVar(&member, "member", "", "name of the founding Member (default: asked, suggesting $USER)")
	return cmd
}

// foundingMember is the founding Member's name: flag if given, else the
// answer to a prompt suggesting $USER. With neither a terminal nor $USER
// there is nothing to go on, so it says how to give one.
func foundingMember(env Env, flag string) (string, error) {
	name := flag
	if name == "" {
		def := ""
		if u := env.userName(); u != "" {
			def = machine.Slugify(u)
		}
		var err error
		if name, err = env.ask("Member name", def); err != nil {
			return "", err
		}
	}
	if name == "" {
		return "", errors.New("no name for the founding Member: pass --member <name>, or set $USER")
	}
	if err := project.ValidateMemberName(name); err != nil {
		return "", err
	}
	return name, nil
}

// loadOrInitMachine returns this computer's Machine, running `kith init`
// first when there is none, and then, if offer, offering the Agent as init
// does.
func loadOrInitMachine(env Env, dataDir string, offer bool) (machine.Machine, machine.Keys, error) {
	m, keys, err := machine.Load(dataDir, env.Keyring)
	if !errors.Is(err, machine.ErrNotInitialized) {
		return m, keys, err
	}
	host, _ := env.Hostname()
	res, err := machine.Init(dataDir, env.Keyring, machine.InitOptions{Hostname: host})
	if err != nil {
		return machine.Machine{}, machine.Keys{}, err
	}
	warnKeyFile(env.Stderr, res)
	fmt.Fprintf(env.Stderr, "Initialized machine %q (fingerprint %s).\n", res.Machine.Name, res.Machine.Fingerprint)
	if offer {
		env.offerAgent()
	}
	return machine.Load(dataDir, env.Keyring)
}

func newProjectsLogCmd(env Env) *cobra.Command {
	var slug string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "log [project]",
		Short: "List the Changes of a Project's log, newest first",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if slug != "" && slug != args[0] {
					return fmt.Errorf("project given twice: %q and -p %q", args[0], slug)
				}
				slug = args[0]
			}
			st, err := selectProject(env, slug, newSetupFile(env))
			if err != nil {
				return err
			}
			entries := slices.Clone(st.Log)
			slices.Reverse(entries)
			var hashes []change.Hash
			for _, e := range entries {
				hashes = append(hashes, e.Change.Hash())
			}
			short := newShortener(hashes)
			if asJSON {
				return writeLogJSON(cmd.OutOrStdout(), st, entries, short)
			}
			return writeLogText(cmd.OutOrStdout(), st, entries, short)
		},
	}
	addProjectFlag(cmd, &slug)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

// projectJSON is one Project in `projects list --json`; stable for kith
// 1.x. Admin says whether this machine signs as an Admin of it; Configs
// counts those not archived.
type projectJSON struct {
	Name     string   `json:"name"`
	ID       string   `json:"id"`
	Admin    bool     `json:"admin"`
	Configs  int      `json:"configs"`
	Machines int      `json:"machines"`
	Status   []string `json:"status"`
}

func newProjectsListCmd(env Env) *cobra.Command {
	var asJSON, withArchived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the Projects on this machine",
		Long:  "List the Projects whose log this machine holds; archived ones only with --archived.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			var self ed25519.PublicKey
			if m, _, err := machine.Load(dir, env.Keyring); err == nil {
				self = m.SigningKey
			} else if !errors.Is(err, machine.ErrNotInitialized) {
				return err
			}
			out := make([]projectJSON, 0, len(known))
			for _, p := range known {
				if p.Archived() && !withArchived {
					continue
				}
				j := projectJSON{Name: p.Slug, ID: p.ID.String(), Admin: self != nil && p.IsAdmin(self),
					Machines: len(p.Machines), Status: []string{}}
				for _, c := range p.Configs {
					if !c.Archived() {
						j.Configs++
					}
				}
				if p.Archived() {
					j.Status = append(j.Status, "archived")
				} else {
					j.Status = append(j.Status, "active")
				}
				out = append(out, j)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			if len(out) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "No projects on this machine.")
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tROLE\tCONFIGS\tMACHINES\tSTATUS")
			for _, p := range out {
				role := "-"
				if p.Admin {
					role = "admin"
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n", p.Name, role, p.Configs, p.Machines, strings.Join(p.Status, ", "))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	cmd.Flags().BoolVar(&withArchived, "archived", false, "include archived Projects")
	return cmd
}

func addProjectFlag(cmd *cobra.Command, slug *string) {
	cmd.Flags().StringVarP(slug, "project", "p", "", "Project to use (default: $KITH_PROJECT, else kith.yaml, else the only Project on this machine)")
}

// knownProjects replays every Project log in s. A log without a valid
// genesis is no Project and is skipped.
func knownProjects(s *store.Store) ([]*project.State, error) {
	ids, err := s.Projects()
	if err != nil {
		return nil, err
	}
	var out []*project.State
	for _, id := range ids {
		cs, err := s.Log(id, change.ConfigID{}).All()
		if err != nil {
			return nil, err
		}
		st, err := project.Replay(cs)
		if errors.Is(err, project.ErrNoGenesis) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", id, err)
		}
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b *project.State) int { return strings.Compare(a.Slug, b.Slug) })
	return out, nil
}

// selectProject picks the Project a command works on (PRD 19.1): -p, then
// $KITH_PROJECT, then the nearest kith.yaml, then the only Project this
// machine knows.
func selectProject(env Env, flag string, sf *setupFile) (*project.State, error) {
	dir, err := env.dataDir()
	if err != nil {
		return nil, err
	}
	s, err := env.openStore(dir)
	if err != nil {
		return nil, err
	}
	known, err := knownProjects(s)
	if err != nil {
		return nil, err
	}
	if len(known) == 0 {
		return nil, errors.New("no projects on this machine; create one with `kith projects create <slug>` or join one with `kith join <invite>`")
	}
	slug, from := flag, ""
	if slug == "" {
		slug = env.Getenv("KITH_PROJECT")
	}
	if slug == "" {
		if slug, from, err = sf.project(); err != nil {
			return nil, err
		}
	}
	if slug == "" {
		if len(known) == 1 {
			return known[0], nil
		}
		return nil, fmt.Errorf("several projects on this machine; choose one with -p or KITH_PROJECT, or in kith.yaml:\n%s", listSlugs(known))
	}
	for _, p := range known {
		if p.Slug == slug {
			return p, nil
		}
	}
	if from != "" {
		return nil, fmt.Errorf("unknown project %q, named in %s; projects on this machine:\n%s", slug, from, listSlugs(known))
	}
	return nil, fmt.Errorf("unknown project %q; projects on this machine:\n%s", slug, listSlugs(known))
}

func listSlugs(ps []*project.State) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString("  " + p.Slug + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func fingerprint(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

// machineLabel names the Machine with key: its name in the Project, else a
// short fingerprint.
func machineLabel(st *project.State, key ed25519.PublicKey) string {
	if name, ok := st.MachineName(key); ok {
		return name
	}
	return fingerprint(key)[:12]
}

// configLabel names a Config by its name, else its id.
func configLabel(st *project.State, id change.ConfigID) string {
	for _, c := range st.Configs {
		if c.ID == id {
			return c.Name
		}
	}
	return id.String()
}

func memberLabel(st *project.State, id project.MemberID) string {
	for _, m := range st.Members {
		if m.ID == id {
			return m.Name
		}
	}
	return hex.EncodeToString(id[:])
}

func writeLogText(w io.Writer, st *project.State, entries []project.Entry, short shortener) error {
	dim := isTerminal(w)
	for _, e := range entries {
		var ops []string
		for _, op := range e.Ops {
			ops = append(ops, describeOp(st, op))
		}
		what := strings.Join(ops, "; ")
		when := "-"
		if e.Clock != (hlc.Clock{}) {
			when = e.Clock.Time().Local().Format(time.DateTime)
		}
		switch {
		case e.Status == project.Unreadable && !e.Change.Readable():
			what = fmt.Sprintf("unreadable (format %d)", e.Change.Header().Format)
		case e.Status != project.Valid:
			what += fmt.Sprintf("  %s: %s", e.Status, e.Reason)
		}
		line := strings.Join([]string{short.of(e.Change.Hash()), when, author(st, e.Change.Header().Author).label(), what}, "  ")
		line = strings.TrimRight(line, " ")
		if dim && e.Status == project.Rejected {
			line = "\x1b[2m" + line + "\x1b[0m"
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func describeOp(st *project.State, op project.Op) string {
	switch op := op.(type) {
	case project.CreateProject:
		return fmt.Sprintf("create project %s (format floor %d)", op.Slug, op.FormatFloor)
	case project.AddMember:
		if op.Admin {
			return fmt.Sprintf("add member %s (admin)", op.Name)
		}
		return "add member " + op.Name
	case project.AddMachine:
		return fmt.Sprintf("add machine %s to %s", op.Name, memberLabel(st, op.Member))
	case project.CreateEnvironment:
		return "create environment " + op.Slug
	case project.CreateBranch:
		return fmt.Sprintf("create config %s inheriting %s", op.Name, configLabel(st, op.Root))
	case project.AddGrant:
		return fmt.Sprintf("grant %s to %s", configLabel(st, op.Config), machineLabel(st, op.Machine))
	case project.RevokeGrant:
		return fmt.Sprintf("revoke %s from %s", configLabel(st, op.Config), machineLabel(st, op.Machine))
	case project.ArchiveConfig:
		return "archive config " + configLabel(st, op.Config)
	case project.UnarchiveConfig:
		return "unarchive config " + configLabel(st, op.Config)
	case project.ArchiveProject:
		return "archive project"
	case project.UnarchiveProject:
		return "unarchive project"
	case project.RaiseFormatFloor:
		return fmt.Sprintf("raise format floor to %d", op.Floor)
	}
	return fmt.Sprintf("%T", op)
}

// logEntryJSON is one Change in `projects log --json`. The schema is stable
// for kith 1.x: fields may be added, never removed or changed.
type logEntryJSON struct {
	Hash    string   `json:"hash"`
	Short   string   `json:"short"`
	Parents []string `json:"parents"`
	Time    string   `json:"time,omitempty"`
	Format  uint16   `json:"format"`
	Author  authorOf `json:"author"`
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Ops     []opJSON `json:"ops"`
}

type opJSON struct {
	Op          string `json:"op"`
	Slug        string `json:"slug,omitempty"`
	FormatFloor uint16 `json:"format_floor,omitempty"`
	Member      string `json:"member,omitempty"`
	MemberID    string `json:"member_id,omitempty"`
	Admin       *bool  `json:"admin,omitempty"`
	Machine     string `json:"machine,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Environment string `json:"environment,omitempty"`
	Config      string `json:"config,omitempty"`
	ConfigID    string `json:"config_id,omitempty"`
	Inherits    string `json:"inherits,omitempty"`
	RootID      string `json:"root_id,omitempty"`
}

func writeLogJSON(w io.Writer, st *project.State, entries []project.Entry, short shortener) error {
	out := make([]logEntryJSON, 0, len(entries))
	for _, e := range entries {
		h := e.Change.Header()
		j := logEntryJSON{
			Hash:    e.Change.Hash().String(),
			Short:   short.of(e.Change.Hash()),
			Parents: []string{},
			Format:  h.Format,
			Author:  author(st, h.Author),
			Status:  e.Status.String(),
			Reason:  e.Reason,
			Ops:     []opJSON{},
		}
		if e.Clock != (hlc.Clock{}) {
			j.Time = e.Clock.Time().Format(time.RFC3339Nano)
		}
		for _, p := range h.Parents {
			j.Parents = append(j.Parents, p.String())
		}
		for _, op := range e.Ops {
			j.Ops = append(j.Ops, opToJSON(st, op))
		}
		out = append(out, j)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func opToJSON(st *project.State, op project.Op) opJSON {
	switch op := op.(type) {
	case project.CreateProject:
		return opJSON{Op: "create_project", Slug: op.Slug, FormatFloor: op.FormatFloor}
	case project.AddMember:
		admin := op.Admin
		return opJSON{Op: "add_member", Member: op.Name, MemberID: hex.EncodeToString(op.ID[:]), Admin: &admin}
	case project.AddMachine:
		return opJSON{Op: "add_machine", Machine: op.Name, Member: memberLabel(st, op.Member),
			MemberID: hex.EncodeToString(op.Member[:]), Fingerprint: fingerprint(op.Key)}
	case project.CreateEnvironment:
		return opJSON{Op: "create_environment", Environment: op.Slug, Config: op.Slug, ConfigID: op.Config.String()}
	case project.CreateBranch:
		env, _ := project.ValidateBranch(op.Name)
		return opJSON{Op: "create_branch", Config: op.Name, ConfigID: op.Config.String(), Environment: env,
			Inherits: configLabel(st, op.Root), RootID: op.Root.String()}
	case project.AddGrant:
		j := opJSON{Op: "add_grant", Config: configLabel(st, op.Config), ConfigID: op.Config.String(), Fingerprint: fingerprint(op.Machine)}
		if name, ok := st.MachineName(op.Machine); ok {
			j.Machine = name
		}
		return j
	case project.RevokeGrant:
		j := opJSON{Op: "revoke_grant", Config: configLabel(st, op.Config), ConfigID: op.Config.String(), Fingerprint: fingerprint(op.Machine)}
		if name, ok := st.MachineName(op.Machine); ok {
			j.Machine = name
		}
		return j
	case project.ArchiveConfig:
		return opJSON{Op: "archive_config", Config: configLabel(st, op.Config), ConfigID: op.Config.String()}
	case project.UnarchiveConfig:
		return opJSON{Op: "unarchive_config", Config: configLabel(st, op.Config), ConfigID: op.Config.String()}
	case project.ArchiveProject:
		return opJSON{Op: "archive_project"}
	case project.UnarchiveProject:
		return opJSON{Op: "unarchive_project"}
	case project.RaiseFormatFloor:
		return opJSON{Op: "raise_format_floor", FormatFloor: op.Floor}
	}
	return opJSON{Op: fmt.Sprintf("%T", op)}
}
