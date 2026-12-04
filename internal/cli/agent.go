package cli

import (
	"context"
	"encoding/hex"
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
	"github.com/nd2204/kith/internal/mount"
	"github.com/nd2204/kith/internal/replicate"
	"github.com/nd2204/kith/internal/secretfile"
	"github.com/nd2204/kith/internal/service"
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
		Long: "Run the Agent in the foreground until interrupted; `kith agent install`\n" +
			"runs it in the background instead. It listens on this computer's tailnet\n" +
			"addresses only, waiting for tailscaled if it is not up yet, and syncs with\n" +
			"every Machine it knows an address for: when it starts, when a command here\n" +
			"writes, when another computer on the tailnet comes online, and every\n" +
			"--interval. When it starts, it removes the Mounts and Secret files that\n" +
			"killed `kith run`s left behind.\n\n" +
			"Once a day at most, it asks for the latest kith release, checking its\n" +
			"signature, so `kith version` can tell of a new one; it never installs it.\n" +
			"Turn this off with update_check: false in settings.yaml, or\n" +
			"KITH_NO_UPDATE_CHECK=1 in the Agent's environment.",
		Args: noArgs,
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
			sweep(env, state, node.Logf)
			// kick asks for a sync round; rounds asked for while one runs
			// fold into the next.
			kick := make(chan struct{}, 1)
			wake := func() {
				select {
				case kick <- struct{}{}:
				default:
				}
			}
			// An address another Machine told of is tried at once, not at
			// the next tick.
			node.OnAddress = wake
			agent := &ipc.Agent{
				Status: ipc.Status{PID: os.Getpid(), Version: info.Version, Port: port},
				Lobby:  node.Lobby,
				Nudged: wake,
				Peers:  func() ([]ipc.Peer, error) { return agentPeers(node) },
				Now:    env.Now,
			}
			logf := node.Logf
			var wg sync.WaitGroup
			wg.Add(4)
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
			go func() {
				defer wg.Done()
				watchPeers(ctx, tr, wake, logf)
			}()
			go func() {
				defer wg.Done()
				checkForUpdates(ctx, env, info, state, logf)
			}()
			timer := time.NewTimer(interval)
			defer timer.Stop()
			for {
				results, err := node.SyncAll(ctx)
				if err != nil {
					logf("sync: %v", err)
				}
				for _, r := range results {
					// A round that moved nothing is not worth a line in a
					// log nobody rotates.
					if r.Err != nil || r.Report.Fetched()+r.Report.Pushed() > 0 {
						logf("%s", describeResult(r))
					}
				}
				select {
				case <-ctx.Done():
					wg.Wait()
					return nil
				case <-kick:
				case <-timer.C:
				}
				timer.Reset(interval)
			}
		},
	}
	cmd.Flags().IntVar(&port, "port", transport.DefaultPort, "port to listen on")
	cmd.Flags().DurationVar(&interval, "interval", 5*time.Minute, "how often to sync with every known Machine")
	cmd.AddCommand(newAgentInstallCmd(env), newAgentUninstallCmd(env))
	return cmd
}

func newAgentInstallCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Run the Agent in the background, from now on and whenever you log in",
		Long: "Register the Agent as a service of your user, without admin rights: a\n" +
			"LaunchAgent on macOS, a systemd --user unit on Linux, a Scheduled Task at\n" +
			"logon on Windows. It starts now, replacing an Agent the service ran before.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return env.installAgent()
		},
	}
}

func newAgentUninstallCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the Agent and stop starting it when you log in",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := env.service()
			if err != nil {
				return err
			}
			if err := m.Uninstall(); err != nil {
				return err
			}
			fmt.Fprintln(env.Stderr, "The Agent is stopped and no longer starts when you log in.")
			return nil
		},
	}
}

func (env Env) service() (service.Manager, error) {
	if env.Service != nil {
		return env.Service, nil
	}
	state, err := env.stateDir()
	if err != nil {
		return nil, err
	}
	return service.Native(state)
}

// installAgent registers this kith binary's Agent with the OS and starts it.
func (env Env) installAgent() error {
	m, err := env.service()
	if err != nil {
		return err
	}
	exe, err := env.Executable()
	if err != nil {
		return err
	}
	exe = realPath(exe)
	if err := m.Install(exe); err != nil {
		return fmt.Errorf("installing the Agent: %w", err)
	}
	fmt.Fprintln(env.Stderr, "The Agent is running, and starts whenever you log in.")
	return nil
}

// offerAgent asks whether to install the Agent, yes by default, when it
// is not installed yet (PRD 10.1, 10.2). The Machine works without it, so
// a no or a failure is only reported.
func (env Env) offerAgent() {
	const later = "Run `kith agent install` to sync this Machine in the background."
	m, err := env.service()
	if err != nil {
		fmt.Fprintf(env.Stderr, "kith: warning: %v. %s\n", err, later)
		return
	}
	if ok, err := m.Installed(); err == nil && ok {
		return
	}
	if !env.interactive() {
		fmt.Fprintln(env.Stderr, later)
		return
	}
	yes, err := env.confirmYes("Install the Agent, which syncs this Machine in the background?")
	if err != nil || !yes {
		fmt.Fprintln(env.Stderr, later)
		return
	}
	if err := env.installAgent(); err != nil {
		fmt.Fprintf(env.Stderr, "kith: warning: %v. %s\n", err, later)
	}
}

// sweep removes what `run`s killed with SIGKILL left behind: their Mounts
// and Secret files (PRD 7.3, 7.4). Only the first Agent gets here, so two
// never sweep at once.
func sweep(env Env, state string, logf func(string, ...any)) {
	if err := mount.Sweep(env.mountDir()); err != nil {
		logf("sweeping mounts: %v", err)
	}
	warn := func(msg string) { logf("%s", msg) }
	if err := secretfile.Sweep(filepath.Join(state, secretFileLedger), warn); err != nil {
		logf("sweeping secret files: %v", err)
	}
}

// agentPeers is what node learned of the other Machines, as IPC carries it.
func agentPeers(node *replicate.Node) ([]ipc.Peer, error) {
	ps, err := node.Peers()
	if err != nil {
		return nil, err
	}
	out := make([]ipc.Peer, 0, len(ps))
	for _, p := range ps {
		ip := ipc.Peer{Machine: hex.EncodeToString(p.Machine), Seen: p.Seen, Failed: p.Failed, Err: p.Err}
		for id, n := range p.Behind {
			if ip.Behind == nil {
				ip.Behind = map[string]int{}
			}
			ip.Behind[id.String()] = n
		}
		out = append(out, ip)
	}
	return out, nil
}

// watchPeers asks for a sync whenever the network says a Machine came
// online, until ctx ends (PRD 11.3).
func watchPeers(ctx context.Context, tr transport.Transport, wake func(), logf func(string, ...any)) {
	for ctx.Err() == nil {
		err := tr.WatchPeers(ctx, wake)
		if ctx.Err() != nil {
			return
		}
		logf("watching for peers: %v; retrying", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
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
		Args: noArgs,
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
