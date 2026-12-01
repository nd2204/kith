package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/invite"
	"github.com/nd2204/kith/internal/ipc"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/replicate"
	"github.com/nd2204/kith/internal/store"
	"github.com/nd2204/kith/internal/transport"
)

// Soft state files in the state dir.
const (
	addressBookFile = "addresses.json"
	invitesFile     = "invites.json"
)

func newAgentCmd(info BuildInfo, env Env) *cobra.Command {
	var port int
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run the Agent in the foreground: serve other Machines and sync with them",
		Long: "Run the Agent in the foreground until interrupted. It listens on this\n" +
			"computer's tailnet addresses only, waiting for tailscaled if it is not up\n" +
			"yet, and syncs with every Machine it knows an address for when it starts\n" +
			"and every --interval.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if port < 1 || port > 65535 {
				return fmt.Errorf("--port %d: must be between 1 and 65535", port)
			}
			if interval <= 0 {
				return errors.New("--interval must be positive")
			}
			ctx, stop := env.context()
			defer stop()
			tr := env.transportOrTailnet()
			node, err := newNode(info, env, tr, port)
			if err != nil {
				return err
			}
			state, err := env.stateDir()
			if err != nil {
				return err
			}
			node.Lobby = &replicate.Lobby{Invites: invite.OpenLedger(filepath.Join(state, invitesFile))}
			node.WhoIs = tr.WhoIs
			ipcLn, err := ipc.Listen(state)
			if err != nil {
				return err
			}
			agent := &ipc.Agent{
				Status: ipc.Status{PID: os.Getpid(), Version: info.Version, Port: port},
				Lobby:  node.Lobby,
				Now:    env.Now,
			}
			logf := node.Logf
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				serveTailnet(ctx, node, tr, port, logf)
			}()
			go func() {
				defer wg.Done()
				if err := agent.Serve(ctx, ipcLn); err != nil {
					logf("local commands: %v", err)
				}
			}()
			for {
				results, err := node.SyncAll(ctx)
				if err != nil {
					logf("sync: %v", err)
				}
				for _, r := range results {
					logf("%s", describeResult(r))
				}
				select {
				case <-ctx.Done():
					wg.Wait()
					return nil
				case <-time.After(interval):
				}
			}
		},
	}
	cmd.Flags().IntVar(&port, "port", transport.DefaultPort, "port to listen on")
	cmd.Flags().DurationVar(&interval, "interval", 5*time.Minute, "how often to sync with every known Machine")
	return cmd
}

// serveTailnet keeps node listening on the transport until ctx ends,
// binding again whenever the listener fails, as when the tailnet address
// changes.
func serveTailnet(ctx context.Context, node *replicate.Node, tr transport.Transport, port int, logf func(string, ...any)) {
	for ctx.Err() == nil {
		ln, err := tr.Listen(ctx, port)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logf("listen: %v; retrying", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		logf("listening on %s", ln.Addr())
		if err := node.Serve(ctx, ln); err != nil && ctx.Err() == nil {
			logf("stopped listening: %v; binding again", err)
		}
	}
}

func newSyncCmd(info BuildInfo, env Env) *cobra.Command {
	var addrs []string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync once with every reachable Machine, then exit",
		Long: "Sync once, in the foreground, with every Machine this computer knows an\n" +
			"address for, and with each --addr; for computers without an Agent.\n" +
			"Progress goes to stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var extra []string
			for _, a := range addrs {
				addr, err := withDefaultPort(a)
				if err != nil {
					return err
				}
				extra = append(extra, addr)
			}
			ctx, stop := env.context()
			defer stop()
			node, err := newNode(info, env, env.transportOrTailnet(), 0)
			if err != nil {
				return err
			}
			results, err := node.SyncAll(ctx, extra...)
			if err != nil {
				return err
			}
			if len(results) == 0 {
				return errors.New("no address known for any Machine yet; pass --addr <host[:port]>")
			}
			failed := 0
			for _, r := range results {
				fmt.Fprintln(env.Stderr, describeResult(r))
				if r.Err != nil {
					failed++
				}
			}
			if failed == len(results) {
				return errors.New("could not sync with any Machine")
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&addrs, "addr", nil, "host[:port] of another Machine's Agent to sync with (repeatable)")
	return cmd
}

// newNode sets up this Machine's end of the sync protocol. port is where
// its Agent listens, zero for none.
func newNode(info BuildInfo, env Env, tr transport.Transport, port int) (*replicate.Node, error) {
	dir, err := env.dataDir()
	if err != nil {
		return nil, err
	}
	_, keys, err := machine.Load(dir, env.Keyring)
	if err != nil {
		return nil, err
	}
	s, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	state, err := env.stateDir()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return &replicate.Node{
		Store:    s,
		Key:      keys.Signing,
		Identity: keys.Identity,
		Version:  info.Version,
		Port:     port,
		Book:     replicate.OpenBook(filepath.Join(state, addressBookFile)),
		Dial:     tr.Dial,
		Now:      env.Now,
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(env.Stderr, "%s %s\n", env.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
		},
	}, nil
}

func describeResult(r replicate.Result) string {
	who := r.Addr
	if r.Name != "" {
		who = r.Name + " (" + r.Addr + ")"
	}
	if r.Err != nil {
		return fmt.Sprintf("could not sync with %s: %v", who, r.Err)
	}
	refused := 0
	for _, l := range r.Report.Logs {
		if l.Refused {
			refused++
		}
	}
	msg := fmt.Sprintf("synced with %s: %d changes in, %d out", who, r.Report.Fetched(), r.Report.Pushed())
	if refused > 0 {
		msg += fmt.Sprintf(" (%d logs not shared from its side)", refused)
	}
	return msg
}

// withDefaultPort adds the Agent's default port to a bare host.
func withDefaultPort(addr string) (string, error) {
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr, nil
	}
	if addr == "" {
		return "", errors.New("--addr: empty address")
	}
	return net.JoinHostPort(addr, strconv.Itoa(transport.DefaultPort)), nil
}

// context ends long-running commands: env.Context if set, else on SIGINT
// or SIGTERM.
func (env Env) context() (context.Context, context.CancelFunc) {
	if env.Context != nil {
		return context.WithCancel(env.Context)
	}
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func (env Env) transportOrTailnet() transport.Transport {
	if env.Transport != nil {
		return env.Transport
	}
	return transport.NewTailnet()
}
