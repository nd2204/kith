package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/ipc"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/replicate"
)

func newMachinesCmd(info BuildInfo, env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "machines",
		Short: "List Machines and handle join requests",
	}
	cmd.AddCommand(newMachinesListCmd(info, env), newMachinesPendingCmd(env),
		newMachinesApproveCmd(env), newMachinesDenyCmd(env))
	return cmd
}

func newMembersCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "members",
		Short: "List Members",
	}
	cmd.AddCommand(newMembersListCmd(env))
	return cmd
}

type machineJSON struct {
	Name        string     `json:"name"`
	Member      string     `json:"member,omitempty"`
	Fingerprint string     `json:"fingerprint"`
	Status      string     `json:"status"`
	Version     string     `json:"version,omitempty"`
	LastSync    *time.Time `json:"last_sync,omitempty"`
	// Behind is how many Changes held here it lacks, when the Agent knows.
	Behind *int `json:"behind,omitempty"`
	Self   bool `json:"self,omitempty"`
}

func newMachinesListCmd(info BuildInfo, env Env) *cobra.Command {
	var projectFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the Machines of a Project",
		Long: "List the Machines of a Project, with what this computer last heard from\n" +
			"each, and the join requests pending with this computer's Agent.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			peers, err := env.readPeers()
			if err != nil {
				return err
			}
			now := env.Now()
			var out []machineJSON
			for _, m := range w.proj.Machines {
				j := machineJSON{Name: m.Name, Member: memberLabel(w.proj, m.Member), Fingerprint: fingerprint(m.Key), Status: "offline"}
				if m.Key.Equal(w.self()) {
					j.Self, j.Status, j.Version = true, "online", info.Version
					out = append(out, j)
					continue
				}
				ps := peers.status(m.Key, w.proj.ID)
				j.Version = ps.version
				if !ps.seen.IsZero() {
					seen := ps.seen
					j.LastSync = &seen
				}
				switch {
				case ps.online:
					j.Status = "online"
				case !ps.seen.IsZero():
					j.Status = "offline " + age(now.Sub(ps.seen))
				}
				if ps.behind >= 0 {
					n := ps.behind
					j.Behind = &n
					if n > 0 {
						j.Status += fmt.Sprintf(" · %d behind", n)
					}
				}
				out = append(out, j)
			}
			// Join requests wait in the Agent; without it there are none to
			// show.
			if c, err := env.agentClient(); err == nil {
				ctx, stop := env.agentContext()
				rs, err := c.JoinRequests(ctx)
				stop()
				if err == nil {
					for _, r := range rs {
						if r.For(w.proj.ID) {
							key, _ := r.Key()
							out = append(out, machineJSON{Name: r.Name, Fingerprint: fingerprint(key), Status: "pending join", Version: r.Version})
						}
					}
				}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tMEMBER\tFINGERPRINT\tSTATUS\tVERSION\tLAST SYNC")
			for _, m := range out {
				last := "-"
				if m.LastSync != nil {
					last = age(now.Sub(*m.LastSync)) + " ago"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Name, orDash(m.Member), m.Fingerprint[:12], m.Status, orDash(m.Version), last)
			}
			return tw.Flush()
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// age writes d coarsely: 40s, 5m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

type memberJSON struct {
	Name     string `json:"name"`
	Admin    bool   `json:"admin"`
	Machines int    `json:"machines"`
}

func newMembersListCmd(env Env) *cobra.Command {
	var projectFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the Members of a Project",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			out := []memberJSON{}
			for _, mb := range w.proj.Members {
				n := 0
				for _, m := range w.proj.Machines {
					if m.Member == mb.ID {
						n++
					}
				}
				out = append(out, memberJSON{Name: mb.Name, Admin: mb.Admin, Machines: n})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tROLE\tMACHINES")
			for _, m := range out {
				role := "-"
				if m.Admin {
					role = "admin"
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\n", m.Name, role, m.Machines)
			}
			return tw.Flush()
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

// joinRequests returns the join requests for w's Project pending with
// this computer's Agent.
func (w *workspace) joinRequests() (*ipc.Client, []ipc.JoinRequest, error) {
	c, err := w.env.agentClient()
	if err != nil {
		return nil, nil, err
	}
	ctx, stop := w.env.agentContext()
	defer stop()
	rs, err := c.JoinRequests(ctx)
	if err != nil {
		if errors.Is(err, ipc.ErrNoAgent) {
			err = errors.New("the Agent is not running on this computer, and join requests wait in it; start it with `kith agent install`")
		}
		return nil, nil, err
	}
	var out []ipc.JoinRequest
	for _, r := range rs {
		if r.For(w.proj.ID) {
			out = append(out, r)
		}
	}
	return c, out, nil
}

// findRequest picks the request whose fingerprint starts with prefix: a
// request is named by fingerprint only, never by the name it gave, so the
// Admin has to check it against what `kith join` printed (PRD 10.2).
func (w *workspace) findRequest(prefix string) (*ipc.Client, ipc.JoinRequest, ed25519.PublicKey, error) {
	prefix = strings.ToLower(prefix)
	if len(prefix) < 8 || strings.Trim(prefix, "0123456789abcdef") != "" {
		return nil, ipc.JoinRequest{}, nil, fmt.Errorf("name a join request by at least 8 hex digits of its fingerprint, as `kith join` printed it, not %q", prefix)
	}
	c, rs, err := w.joinRequests()
	if err != nil {
		return nil, ipc.JoinRequest{}, nil, err
	}
	var found []ipc.JoinRequest
	var keys []ed25519.PublicKey
	for _, r := range rs {
		key, err := r.Key()
		if err == nil && strings.HasPrefix(fingerprint(key), prefix) {
			found, keys = append(found, r), append(keys, key)
		}
	}
	switch len(found) {
	case 0:
		return nil, ipc.JoinRequest{}, nil, fmt.Errorf("no join request for project %q has a fingerprint starting %s; see `kith machines pending`", w.proj.Slug, prefix)
	case 1:
		return c, found[0], keys[0], nil
	}
	return nil, ipc.JoinRequest{}, nil, fmt.Errorf("fingerprint prefix %s matches %d join requests; give more digits", prefix, len(found))
}

type pendingJSON struct {
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"requested_name"`
	WhoIs       string    `json:"whois,omitempty"`
	Version     string    `json:"version,omitempty"`
	Filed       time.Time `json:"filed"`
}

func newMachinesPendingCmd(env Env) *cobra.Command {
	var projectFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "pending",
		Short: "List the join requests waiting in this computer's Agent",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			_, rs, err := w.joinRequests()
			if err != nil {
				return err
			}
			out := []pendingJSON{}
			for _, r := range rs {
				key, err := r.Key()
				if err != nil {
					continue
				}
				out = append(out, pendingJSON{Fingerprint: fingerprint(key), Name: r.Name, WhoIs: r.WhoIs, Version: r.Version, Filed: r.Filed})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "FINGERPRINT\tREQUESTED NAME\tWHOIS\tAGE")
			for _, p := range out {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Fingerprint[:16], p.Name, orDash(p.WhoIs), age(env.Now().Sub(p.Filed)))
			}
			return tw.Flush()
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func newMachinesApproveCmd(env Env) *cobra.Command {
	var projectFlag, memberName, name, sameGrants string
	var yes bool
	cmd := &cobra.Command{
		Use:   "approve <fingerprint>",
		Short: "Let the computer of a join request into the Project (Admin)",
		Long: "Approve a join request, named by at least 8 hex digits of the fingerprint\n" +
			"`kith join` printed on the new computer: sign a Change adding it to the\n" +
			"Project as a Machine of --member. A Member that does not exist yet is\n" +
			"created. The new Machine has no Grant, unless --same-grants-as gives it\n" +
			"every Grant another machine has, in the same Change. A machine cannot\n" +
			"approve a new machine into its own Member.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin("approve machines"); err != nil {
				return err
			}
			c, req, key, err := w.findRequest(args[0])
			if err != nil {
				return err
			}
			if memberName == "" {
				if memberName, err = env.ask("Member for this machine", ""); err != nil {
					return err
				}
				if memberName == "" {
					return errors.New("--member is required: the Member the new machine belongs to")
				}
			}
			p, err := w.planApprove(c, req, key, approval{member: memberName, name: name, sameAs: sameGrants})
			if err != nil {
				return err
			}
			switch {
			case p.newMember:
				ok, err := env.confirm(fmt.Sprintf("Member %q does not exist in project %q. Create new Member?", memberName, w.proj.Slug), yes)
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("not approved: no such Member")
				}
			case p.member.Admin:
				fmt.Fprintf(env.Stderr, "kith: warning: %s is an Admin Member: approving gives this machine Admin signing rights in %s\n", p.member.Name, w.proj.Slug)
			}

			fmt.Fprintf(env.Stderr, "Join request for project %s:\n  fingerprint: %s\n  whois:       %s\n  name:        %s\n  member:      %s\n",
				w.proj.Slug, fingerprint(key), orDash(req.WhoIs), p.added.Name, p.member.Name)
			if sameGrants != "" {
				var names []string
				for _, c := range p.grants {
					names = append(names, c.Name)
				}
				fmt.Fprintf(env.Stderr, "  grants:      same as %s (%s)\n", sameGrants, orDash(strings.Join(names, ", ")))
			}
			ok, err := env.confirm("Approve?", yes)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("not approved")
			}
			return w.writeApprove(cmd.OutOrStdout(), p)
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().StringVar(&memberName, "member", "", "Member the new machine belongs to; created if it does not exist")
	cmd.Flags().StringVar(&name, "name", "", "name for the new machine instead of the one it asked for")
	cmd.Flags().StringVar(&sameGrants, "same-grants-as", "", "also grant the new machine every Config this machine has a Grant on")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

// approval is how to let a join request in: as a Machine of member,
// created if missing, named name (the name it asked for when empty), with
// every Grant of the machine sameAs, if set.
type approval struct {
	member, name, sameAs string
}

// approvePlan is an approval checked against the Project, ready to write.
type approvePlan struct {
	client *ipc.Client
	key    ed25519.PublicKey
	member project.Member
	// newMember is set when member does not exist yet: the Change adds it.
	newMember bool
	added     project.Machine
	ops       []project.Op
	grants    []project.Config
}

// planApprove checks that the request of key may join as a, as `kith
// machines approve` does before asking.
func (w *workspace) planApprove(c *ipc.Client, req ipc.JoinRequest, key ed25519.PublicKey, a approval) (approvePlan, error) {
	p := approvePlan{client: c, key: key}
	if err := w.requireAdmin("approve machines"); err != nil {
		return p, err
	}
	if _, ok := w.proj.Machine(key); ok {
		return p, fmt.Errorf("machine %s is already in project %q", fingerprint(key)[:16], w.proj.Slug)
	}
	if a.member == "" {
		return p, errors.New("--member is required: the Member the new machine belongs to")
	}
	own, _ := w.proj.Machine(w.self())
	mb, exists := memberByName(w.proj, a.member)
	if exists && mb.ID == own.Member {
		return p, fmt.Errorf("this machine cannot approve a new machine into its own Member %q, so that whoever steals it cannot add one of theirs; ask an Admin on another Member's machine, or use `kith recover`", a.member)
	}
	if !exists {
		if err := project.ValidateMemberName(a.member); err != nil {
			return p, err
		}
	}
	name := a.name
	if name == "" {
		name = req.Name
	}
	if err := project.ValidateMachineName(name); err != nil {
		return p, err
	}
	if slices.ContainsFunc(w.proj.Machines, func(m project.Machine) bool { return m.Name == name }) {
		return p, fmt.Errorf("machine name %q is already taken in project %q; choose another with --name", name, w.proj.Slug)
	}
	if !exists {
		rand.Read(mb.ID[:])
		mb.Name = a.member
		p.newMember = true
		p.ops = append(p.ops, project.AddMember{ID: mb.ID, Name: mb.Name})
	}
	p.member = mb
	p.added = project.Machine{Key: key, Recipient: req.Recipient, Name: name, Member: mb.ID}
	p.ops = append(p.ops, project.AddMachine(p.added))
	if a.sameAs != "" {
		other, err := resolveMachine(w.proj, a.sameAs)
		if err != nil {
			return p, err
		}
		p.grants = grantsOf(w.proj, other.Key)
	}
	return p, nil
}

// writeApprove signs p as one Change, with its Grants, and tells the Agent
// the request is settled.
func (w *workspace) writeApprove(out io.Writer, p approvePlan) error {
	if err := w.writeGrants(out, p.ops, []project.Machine{p.added}, p.grants); err != nil {
		return err
	}
	ctx, stop := w.env.agentContext()
	defer stop()
	if err := p.client.ResolveJoin(ctx, p.key, true); err != nil && !errors.Is(err, replicate.ErrNoJoinRequest) {
		fmt.Fprintf(w.env.Stderr, "kith: warning: approved, but could not tell the Agent: %v\n", err)
	}
	_, err := fmt.Fprintf(out, "approved machine %s (%s) as a machine of %s\n", p.added.Name, fingerprint(p.key)[:16], p.member.Name)
	return err
}

func newMachinesDenyCmd(env Env) *cobra.Command {
	var projectFlag string
	cmd := &cobra.Command{
		Use:   "deny <fingerprint>",
		Short: "Turn down a join request; nothing is written to the log",
		Long: "Drop a join request, named by at least 8 hex digits of its fingerprint.\n" +
			"The computer may not ask again with the same Invite. To stop new\n" +
			"requests altogether, run `kith invite --revoke`.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			c, req, key, err := w.findRequest(args[0])
			if err != nil {
				return err
			}
			ctx, stop := env.agentContext()
			defer stop()
			if err := c.ResolveJoin(ctx, key, false); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "denied join request from %s (%s)\n", req.Name, fingerprint(key)[:16])
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	return cmd
}

func memberByName(st *project.State, name string) (project.Member, bool) {
	for _, m := range st.Members {
		if m.Name == name {
			return m, true
		}
	}
	return project.Member{}, false
}
