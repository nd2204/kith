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
	"github.com/nd2204/kith/internal/store"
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
		Args: cobra.NoArgs,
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
			ctx, stop := env.context()
			defer stop()
			host, err := env.transportOrTailnet().Name(ctx)
			if err != nil {
				return err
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
			secret, err := ledger.Issue(w.proj.ID, ttl, env.Now())
			if err != nil {
				return err
			}
			code := invite.Code{Project: w.proj.ID, Admin: w.machine.Fingerprint, Secret: secret, Host: host, Port: uint16(port)}
			fmt.Fprintf(env.Stderr, "Invite to project %s, valid until %s. On the new computer, run:\n  kith join <invite>\n",
				w.proj.Slug, env.Now().Add(ttl).Format("2006-01-02 15:04 MST"))
			_, err = fmt.Fprintln(cmd.OutOrStdout(), code)
			return err
		},
	}
	addProjectFlag(cmd, &projectFlag)
	cmd.Flags().DurationVar(&ttl, "ttl", 24*time.Hour, "how long the Invite stays valid")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "end every live Invite this machine made for the Project")
	return cmd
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
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			code, err := invite.Parse(args[0])
			if err != nil {
				return err
			}
			dir, err := env.dataDir()
			if err != nil {
				return err
			}
			// join offers the Agent once it is in, not when it makes the
			// Machine: a Machine made earlier without one gets the offer too.
			m, _, err := loadOrInitMachine(env, dir, false)
			if err != nil {
				return err
			}
			ctx, stop := env.context()
			defer stop()
			node, err := newNode(info, env, env.transportOrTailnet(), 0)
			if err != nil {
				return err
			}
			node.Logf = nil
			fmt.Fprintf(env.Stderr, "This machine is %s.\nfingerprint: %s\n", m.Name, m.Fingerprint)
			waiting := false
			for {
				res, err := node.Join(ctx, code, m.Name, m.Recipient.String())
				switch {
				case err == nil && res.Approved:
					if err := joinedMessage(cmd, node.Store, code.Project, m); err != nil {
						return err
					}
					env.offerAgent()
					return nil
				case errors.Is(err, replicate.ErrJoinRefused):
					return err
				case err != nil && !waiting:
					return fmt.Errorf("could not reach the Admin's machine at %s: %w", code.Addr(), err)
				case err != nil:
					fmt.Fprintf(env.Stderr, "kith: warning: %v; trying again\n", err)
				case !waiting:
					waiting = true
					fmt.Fprintf(env.Stderr, "Asked to join. The Admin approves with:\n"+
						"  kith machines approve %s --member <member>\n"+
						"after checking the fingerprint above. Waiting (Ctrl-C stops waiting; the request stays pending)...\n",
						m.Fingerprint.String()[:16])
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

func joinedMessage(cmd *cobra.Command, s *store.Store, id change.ProjectID, m machine.Machine) error {
	cs, err := s.Log(id, change.ConfigID{}).All()
	if err != nil {
		return err
	}
	st, err := project.Replay(cs)
	if err != nil {
		return err
	}
	pm, ok := st.Machine(m.SigningKey)
	if !ok {
		return errors.New("approved, but the Project log fetched does not list this machine; run `kith sync`")
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "joined project %s as machine %s (member %s)\n", st.Slug, pm.Name, memberLabel(st, pm.Member))
	return err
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
