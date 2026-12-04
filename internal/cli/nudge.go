package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nd2204/kith/internal/ipc"
	"github.com/nd2204/kith/internal/store"
)

// openStore opens the store under dataDir for a command, noting each
// Change it stores so that kith nudges the Agent once the command is done.
// The Agent and `sync` open theirs without it: they are the sync.
func (env Env) openStore(dataDir string) (*store.Store, error) {
	s, err := store.Open(dataDir)
	if err != nil {
		return nil, err
	}
	if call := env.call; call != nil {
		s.OnPut = func() { call.wrote.Store(true) }
	}
	return s, nil
}

// nudgeTimeout bounds the wait for the Agent to take a nudge. The Agent
// answers at once and syncs afterwards; a slow answer means it is stuck.
const nudgeTimeout = 2 * time.Second

// nudge tells the Agent that this run wrote Changes, so it syncs them now
// (PRD 11.2). Without an Agent, the Changes stay on this computer until
// one runs, or `kith sync`; kith says so.
func (env Env) nudge() {
	switch err := env.nudgeAgent(); {
	case err == nil:
	case errors.Is(err, ipc.ErrNoAgent):
		fmt.Fprintln(env.Stderr, "not synced: the Agent is not running; start it with `kith agent install`, or run `kith sync`")
	default:
		fmt.Fprintf(env.Stderr, "not synced: could not reach the Agent: %v\n", err)
	}
}

// nudgeAgent tells the Agent to sync now, saying nothing: ipc.ErrNoAgent
// when none runs.
func (env Env) nudgeAgent() error {
	c, err := env.agentClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), nudgeTimeout)
	defer cancel()
	return c.Nudge(ctx)
}

// pullTimeout bounds --sync (PRD 22): long enough for a sync with a peer
// that is online, short enough that an offline one barely delays the read.
const pullTimeout = 3 * time.Second

// pull syncs with every Machine this computer knows an address for, for at
// most pullTimeout, before a command reads (--sync, PRD 11.2). What cannot
// be pulled in time is left to the next sync: the command goes on with the
// local copy and says so.
func (env Env) pull() {
	warn := func(format string, args ...any) {
		fmt.Fprintf(env.Stderr, "kith: warning: "+format+"; reading the local copy\n", args...)
	}
	var info BuildInfo
	if env.call != nil {
		info = env.call.info
	}
	node, err := newNode(info, env, env.transportOrTailnet(), 0)
	if err != nil {
		warn("could not sync: %v", err)
		return
	}
	node.Logf = nil
	ctx, stop := env.context()
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	results, err := node.SyncAll(ctx)
	switch {
	case err != nil:
		warn("could not sync: %v", err)
		return
	case len(results) == 0:
		warn("no address known for any other Machine")
		return
	}
	var failed []string
	for _, r := range results {
		if r.Err != nil {
			who := r.Name
			if who == "" {
				who = r.Addr
			}
			failed = append(failed, who)
		}
	}
	if len(failed) > 0 {
		warn("could not sync with %s within %v", strings.Join(failed, ", "), pullTimeout)
	}
}
