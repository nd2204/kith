package cli

import (
	"crypto/ed25519"
	"encoding/hex"
	"path/filepath"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/ipc"
	"github.com/nd2204/kith/internal/replicate"
)

// onlineWindow is how recently a Machine must have been heard from to
// count as online.
const onlineWindow = 10 * time.Minute

// peerBook is what this computer knows of the other Machines: the address
// book, and what the Agent learned by syncing with them, if it runs.
type peerBook struct {
	addrs map[string]replicate.Address
	// agent is what the Agent said by key in hex; nil when it could not be
	// asked.
	agent map[string]ipc.Peer
	now   time.Time
}

// readPeers reads the address book and asks the Agent, if it runs.
func (env Env) readPeers() (peerBook, error) {
	b := peerBook{addrs: map[string]replicate.Address{}, now: env.Now()}
	state, err := env.stateDir()
	if err != nil {
		return b, err
	}
	addrs, err := replicate.OpenBook(filepath.Join(state, addressBookFile)).Addresses()
	if err != nil {
		return b, err
	}
	for _, a := range addrs {
		b.addrs[hex.EncodeToString(a.Machine)] = a
	}
	if c, err := env.agentClient(); err == nil {
		ctx, stop := env.agentContext()
		ps, err := c.Peers(ctx)
		stop()
		// An Agent older than this kith has no /peers: as good as none.
		if err == nil {
			b.agent = map[string]ipc.Peer{}
			for _, p := range ps {
				b.agent[p.Machine] = p
			}
		}
	}
	return b, nil
}

// peerStatus is how another Machine stands, seen from here.
type peerStatus struct {
	online bool
	// seen is when it was last heard from; zero if never.
	seen time.Time
	// behind is how many Changes of the Project it lacks; -1 when unknown.
	behind int
	// version is the kith it last said it runs; addr where it was reached.
	version, addr string
}

// status is how the Machine with key stands in project. Online means heard
// from lately, and, when the Agent runs, its last sync with it did not
// fail since.
func (b peerBook) status(key ed25519.PublicKey, project change.ProjectID) peerStatus {
	k := hex.EncodeToString(key)
	a := b.addrs[k]
	s := peerStatus{seen: a.Seen, behind: -1, version: a.Hello.Version, addr: a.Addr}
	p, told := b.agent[k]
	if p.Seen.After(s.seen) {
		s.seen = p.Seen
	}
	if n, ok := p.Behind[project.String()]; ok {
		s.behind = n
	}
	s.online = !s.seen.IsZero() && b.now.Sub(s.seen) < onlineWindow
	if told && !p.Failed.Before(s.seen) {
		s.online = false
	}
	return s
}
