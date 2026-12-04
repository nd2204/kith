package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/invite"
	"github.com/nd2204/kith/internal/ipc"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/replicate"
	"github.com/nd2204/kith/internal/transport"
)

// joinPoll is how often `kith join` asks whether it was approved.
var joinPoll = 2 * time.Second

// agentClient returns a client for this computer's Agent.
func (env Env) agentClient() (*ipc.Client, error) {
	state, err := env.stateDir()
	if err != nil {
		return nil, err
	}
	return ipc.Dial(state)
}

func (env Env) invites() (*invite.Ledger, error) {
	state, err := env.stateDir()
	if err != nil {
		return nil, err
	}
	return invite.OpenLedger(filepath.Join(state, invitesFile)), nil
}

func newInviteCmd(env Env) *cobra.Command {
	var projectFlag string
	var ttl time.Duration
	var revoke bool
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Print an Invite for a new computer to join the Project (Admin)",
		Long: "Print an Invite: a code naming this machine and the Project, for a new\n" +
			"computer to pass to `kith join`. It can be used several times until it\n" +
			"expires, and grants nothing by itself: you approve each request with\n" +
			"`kith machines approve`. This machine's Agent must be running for the new\n" +
			"computer to reach it. --revoke ends every live Invite this machine made\n" +
			"for the Project.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, err := openWorkspace(env, projectFlag)
			if err != nil {
				return err
			}
			if err := w.requireAdmin("invite machines"); err != nil {
				return err
			}
			ledger, err := env.invites()
			if err != nil {
				return err
			}
			if revoke {
				n, err := ledger.Revoke(w.proj.ID, env.Now())
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "revoked %d %s for project %s\n", n, plural(n, "invite", "invites"), w.proj.Slug)
				return err
			}
			if ttl <= 0 {
				return errors.New("--ttl must be positive")
			}
			code, until, err := issueInvite(env, w, ttl)
			if err != nil {
				return err
			}
			fmt.Fprintf(env.Stderr, "Invite to project %s, valid until %s. On the new computer, run:\n  kith join <invite>\n",
				w.proj.Slug, until.Format("2006-01-02 15:04 MST"))
			_, err = fmt.Fprintln(cmd.OutOrStdout(), code)
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().DurationVar(&ttl, "ttl", 24*time.Hour, "how long the Invite stays valid")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "end every live Invite this machine made for the Project")
	return cmd
}

// issueInvite issues an Invite to the Project of w, which the caller has
// checked this Machine is an Admin of, live for ttl: its code and until
// when it is live. With the Agent down it warns on stderr and names the
// default port.
func issueInvite(env Env, w *workspace, ttl time.Duration) (invite.Code, time.Time, error) {
	ledger, err := env.invites()
	if err != nil {
		return invite.Code{}, time.Time{}, err
	}
	ctx, stop := env.context()
	defer stop()
	host, err := env.transportOrTailnet().Name(ctx)
	if err != nil {
		return invite.Code{}, time.Time{}, err
	}
	port := transport.DefaultPort
	if st, err := env.agentStatus(); err == nil {
		port = st.Port
	} else {
		if !errors.Is(err, ipc.ErrNoAgent) {
			fmt.Fprintf(env.Stderr, "kith: warning: %v\n", err)
		}
		fmt.Fprintf(env.Stderr, "kith: warning: the Agent is not running; start it with `kith agent install` so the new computer can reach this one (assuming port %d)\n", port)
	}
	now := env.Now()
	secret, err := ledger.Issue(w.proj.ID, ttl, now)
	if err != nil {
		return invite.Code{}, time.Time{}, err
	}
	code := invite.Code{Project: w.proj.ID, Admin: w.machine.Fingerprint, Secret: secret, Host: host, Port: uint16(port)}
	return code, now.Add(ttl), nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func newJoinCmd(info BuildInfo, env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "join <invite>",
		Short: "Ask to join a Project with an Invite, and wait for approval",
		Long: "Ask the Admin's machine named in the Invite to let this computer into\n" +
			"its Project, then wait until the Admin approves. Initializes this machine\n" +
			"first if needed. The Admin checks the fingerprint printed here against\n" +
			"the request. Interrupting leaves the request pending: run the same\n" +
			"command again to go on waiting.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := newJoinAttempt(info, env, args[0])
			if err != nil {
				return err
			}
			ctx, stop := env.context()
			defer stop()
			fmt.Fprintf(env.Stderr, "This machine is %s.\nfingerprint: %s\n", j.m.Name, j.m.Fingerprint)
			told := false
			for {
				approved, retry, err := j.try(ctx)
				switch {
				case err != nil:
					return err
				case approved:
					in, err := j.joined()
					if err != nil {
						return err
					}
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "joined project %s as machine %s (member %s)\n", in.slug, in.machine, in.member); err != nil {
						return err
					}
					env.offerAgent()
					return nil
				case retry != nil:
					fmt.Fprintf(env.Stderr, "kith: warning: %v; trying again\n", retry)
				case !told:
					told = true
					fmt.Fprintf(env.Stderr, "Asked to join. The Admin approves with:\n"+
						"  kith machines approve %s --member <member>\n"+
						"after checking the fingerprint above. Waiting (Ctrl-C stops waiting; the request stays pending)...\n",
						j.m.Fingerprint.String()[:16])
				}
				select {
				case <-ctx.Done():
					return errors.New("stopped waiting; the request stays pending until the Invite expires: run `kith join` again to pick it up")
				case <-time.After(joinPoll):
				}
			}
		},
	}
}

// joinAttempt is `kith join` with one Invite: each try files the join
// request with the Admin's Agent or asks how it stands. `kith join` tries
// every joinPoll; so does the TUI (PRD 15.6).
type joinAttempt struct {
	env  Env
	code invite.Code
	// m is this computer's Machine, made by newJoinAttempt if need be.
	m    machine.Machine
	node *replicate.Node
	// waiting is set once the Admin's Agent holds the request.
	waiting bool
}

// newJoinAttempt reads the Invite raw and readies a join with it, running
// `kith init` first on a computer that is no Machine yet. It offers no
// Agent: join does that once in, so a Machine made earlier without one
// gets the offer too.
func newJoinAttempt(info BuildInfo, env Env, raw string) (*joinAttempt, error) {
	code, err := invite.Parse(raw)
	if err != nil {
		return nil, err
	}
	dir, err := env.dataDir()
	if err != nil {
		return nil, err
	}
	m, _, err := loadOrInitMachine(env, dir, false)
	if err != nil {
		return nil, err
	}
	node, err := newNode(info, env, env.transportOrTailnet(), 0)
	if err != nil {
		return nil, err
	}
	node.Logf = nil
	return &joinAttempt{env: env, code: code, m: m, node: node}, nil
}

// try asks the Admin's Agent once. approved is set once this Machine is in
// the Project, its log fetched, and the Agent here nudged (PRD 11.2). An
// error ends the join: the request turned down, or the Admin's machine out
// of reach before it ever held the request. retry is a try that failed
// after it did: worth another.
func (j *joinAttempt) try(ctx context.Context) (approved bool, retry, err error) {
	res, err := j.node.Join(ctx, j.code, j.m.Name, j.m.Recipient.String())
	switch {
	case err == nil && res.Approved:
		j.nudge()
		return true, nil, nil
	case errors.Is(err, replicate.ErrJoinRefused):
		return false, nil, err
	case err != nil && !j.waiting:
		return false, nil, fmt.Errorf("could not reach the Admin's machine at %s: %w", j.code.Addr(), err)
	case err != nil:
		return false, err, nil
	}
	j.waiting = true
	return false, nil, nil
}

// nudge tells an Agent already running here, which synced before this
// Machine was in the Project, to sync now: its hello gives the Admin's
// machine its address, so Grants and secrets written there come at once
// (PRD 10.2, 11.4). Without an Agent join offers one, so it says nothing.
func (j *joinAttempt) nudge() {
	if err := j.env.nudgeAgent(); err != nil && !errors.Is(err, ipc.ErrNoAgent) {
		fmt.Fprintf(j.env.Stderr, "kith: warning: could not reach the Agent: %v\n", err)
	}
}

// joinedAs is how a join ended: the Project joined, and the names of the
// Machine and the Member it joined as.
type joinedAs struct {
	project               change.ProjectID
	slug, machine, member string
}

// joined says what this Machine joined as, from the Project log fetched
// once approved.
func (j *joinAttempt) joined() (joinedAs, error) {
	cs, err := j.node.Store.Log(j.code.Project, change.ConfigID{}).All()
	if err != nil {
		return joinedAs{}, err
	}
	st, err := project.Replay(cs)
	if err != nil {
		return joinedAs{}, err
	}
	pm, ok := st.Machine(j.m.SigningKey)
	if !ok {
		return joinedAs{}, errors.New("approved, but the Project log fetched does not list this machine; run `kith sync`")
	}
	return joinedAs{project: j.code.Project, slug: st.Slug, machine: pm.Name, member: memberLabel(st, pm.Member)}, nil
}

func (env Env) agentStatus() (ipc.Status, error) {
	c, err := env.agentClient()
	if err != nil {
		return ipc.Status{}, err
	}
	ctx, stop := env.agentContext()
	defer stop()
	return c.Status(ctx)
}

// agentContext bounds a call to the local Agent.
func (env Env) agentContext() (context.Context, context.CancelFunc) {
	ctx, stop := env.context()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	return ctx, func() { cancel(); stop() }
}
