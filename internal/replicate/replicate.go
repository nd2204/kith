// Package replicate exchanges Changes between Machines: the sync protocol
// of PRD 11.4, 11.5 and 14.4, over HTTP/2 on mTLS (ADR 0006).
//
// Each side proves it is a Machine with a self-signed certificate from its
// Ed25519 key, and is let in only if that key is a Machine of a Project the
// other side holds. Each log is synced on its own: the Project log with
// every Machine of the Project, a Config log only between Machines that may
// hold it (a Grant on it, or on a Branch config of it), judged by each
// side's own view of the Project log. The one exception is a Config's
// creator without a Grant, which sends the log's first Change and receives
// nothing.
//
// One sync pulls, then pushes. The client asks for the other side's heads,
// fetches the Changes it lacks by hash, walking back along parent hashes in
// batches, and stores them parents first. It then holds everything the
// other side had, so it sends exactly the Changes the other side lacks.
//
// A Change that does not decode (malformed, bad signature, not the hash
// asked for) is dropped: it cannot be pinned on any Machine. Anything else
// is stored, even if replay will reject it: rejected Changes stay in the
// DAG and replicate like the rest (PRD 11.5, 12.3).
//
// Endpoints, under ALPN "kith/1" (bodies are JSON; Changes are envelopes):
//
//	POST /join                          join request in, {"status": "pending"|"approved"} out
//	POST /hello                         Hello in, Hello out
//	POST /addresses                     {"addresses": [{machine, addr}…]} both ways (minor ≥ 1, addresses.go)
//	GET  /logs/<project>/<log>/heads    {"heads": [hash…]}
//	POST /logs/<project>/<log>/fetch    {"hashes": [hash…]} → {"changes": [envelope…]}
//	POST /logs/<project>/<log>/push     {"changes": [envelope…]} → {"stored": n, "dropped": n}
//
// <log> is "project" or a Config id in hex, as in the store; a log the
// caller may not hold answers 403. A key that is no Machine of a Project
// held here passes the handshake but reaches only /join, which takes a
// request only with a live Invite (join.go); everything else answers 403.
package replicate

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/keywrap"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

// ALPN names the protocol's major version; a Machine speaking another major
// fails the TLS handshake (PRD 14.4).
const ALPN = "kith/1"

// The protocol minors this kith speaks. A minor only adds endpoints or
// optional fields: minor 1 adds POST /addresses.
const (
	MinorMin = 0
	MinorMax = 1
)

// batchSize caps the Changes asked for or sent in one request. Tests
// shrink it.
var batchSize = 256

// Node is one Machine's end of the protocol: it serves other Machines and
// syncs with them. It is safe to use from several goroutines.
type Node struct {
	// Store holds the logs this Machine replicates.
	Store *store.Store
	// Key is this Machine's signing key; its certificate is made from it.
	Key ed25519.PrivateKey
	// Version is the running kith's version, told in hello.
	Version string
	// Minors is the range of protocol minors spoken, [min, max]; nil means
	// [MinorMin, MinorMax]. Tests set it to play another kith.
	Minors *[2]int
	// Port is the port this Machine's Agent listens on, told in hello so the
	// other side can call back; zero when nothing listens.
	Port int
	// Book remembers where Machines were reached and what they said in
	// hello; nil remembers nothing.
	Book *Book
	// OnAddress, when set, is called when another Machine told of an
	// address not known here, so that it is tried soon (the Agent syncs
	// again).
	OnAddress func()
	// Lobby takes join requests from computers holding an Invite this
	// Machine issued; nil takes none. Only the Agent sets it.
	Lobby *Lobby
	// WhoIs says who the network thinks is at a remote address, for join
	// requests; nil leaves it unknown.
	WhoIs func(ctx context.Context, remote net.Addr) string
	// Dial connects to a host:port; Sync uses it.
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// Logf reports what happened to connections and Changes; nil is quiet.
	Logf func(format string, args ...any)
	// Now defaults to time.Now.
	Now func() time.Time
	// Identity, when set, unwraps this Machine's Config data keys, so that
	// whenever a Project log may have brought a Grant, the Node wraps the
	// keys it holds for the newly granted Machines (package keywrap).
	Identity *age.X25519Identity

	certOnce sync.Once
	cert     certResult
	wrapMu   sync.Mutex
	peers    peers
}

// wrap wraps the data keys this Machine holds for the Machines of the
// Project id that may read a Config but lack its keys. A failure is
// reported, not returned: the next sync tries again.
func (n *Node) wrap(id change.ProjectID) {
	if n.Identity == nil {
		return
	}
	n.wrapMu.Lock()
	defer n.wrapMu.Unlock()
	st, err := n.project(id)
	if err != nil {
		n.logf("wrapping data keys: project %s: %v", id, err)
		return
	}
	done, err := keywrap.Run(n.Store, st, machine.Keys{Signing: n.Key, Identity: n.Identity}, n.now())
	for _, w := range done {
		var names []string
		for _, m := range w.Machines {
			names = append(names, m.Name)
		}
		if w.Rotated {
			n.logf("rotated the data key of %s; wrapped for %s", w.Config.Name, strings.Join(names, ", "))
		} else {
			n.logf("wrapped the data key of %s for %s", w.Config.Name, strings.Join(names, ", "))
		}
	}
	if err != nil {
		n.logf("wrapping data keys: project %s: %v", st.Slug, err)
	}
}

func (n *Node) self() ed25519.PublicKey { return n.Key.Public().(ed25519.PublicKey) }

func (n *Node) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *Node) logf(format string, args ...any) {
	if n.Logf != nil {
		n.Logf(format, args...)
	}
}

func (n *Node) hello() Hello {
	minors := [2]int{MinorMin, MinorMax}
	if n.Minors != nil {
		minors = *n.Minors
	}
	return Hello{Version: n.Version, Protocol: minors, Format: change.MaxFormat, Port: n.Port}
}

// Hello is what two Machines tell each other first (PRD 14.4).
type Hello struct {
	// Version is the kith version.
	Version string `json:"version"`
	// Protocol is the range of protocol minors spoken, [min, max].
	Protocol [2]int `json:"protocol"`
	// Format is the highest Change format readable.
	Format uint16 `json:"format"`
	// Port is where the Machine's Agent listens; zero if it does not.
	Port int `json:"port,omitempty"`
}

// Minor returns the highest protocol minor both sides speak.
func (h Hello) Minor(other Hello) (int, error) {
	lo, hi := max(h.Protocol[0], other.Protocol[0]), min(h.Protocol[1], other.Protocol[1])
	if lo > hi {
		return 0, fmt.Errorf("no common protocol minor: %v and %v", h.Protocol, other.Protocol)
	}
	return hi, nil
}

// view is this Machine's view of every Project it holds.
type view []*project.State

func (n *Node) view() (view, error) {
	ids, err := n.Store.Projects()
	if err != nil {
		return nil, err
	}
	var out view
	for _, id := range ids {
		st, err := n.project(id)
		if errors.Is(err, project.ErrNoGenesis) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", id, err)
		}
		out = append(out, st)
	}
	return out, nil
}

func (n *Node) project(id change.ProjectID) (*project.State, error) {
	cs, err := n.Store.Log(id, change.ConfigID{}).All()
	if err != nil {
		return nil, err
	}
	return project.Replay(cs)
}

// knows reports whether key is a Machine of some Project in v.
func (v view) knows(key ed25519.PublicKey) bool {
	for _, st := range v {
		if _, ok := st.Machine(key); ok {
			return true
		}
	}
	return false
}

func (v view) project(id change.ProjectID) *project.State {
	for _, st := range v {
		if st.ID == id {
			return st
		}
	}
	return nil
}

// name returns how to call key in messages: its Machine name, else a
// fingerprint prefix.
func (v view) name(key ed25519.PublicKey) string {
	for _, st := range v {
		if m, ok := st.Machine(key); ok {
			return m.Name
		}
	}
	return describe(key)
}

func describe(key ed25519.PublicKey) string {
	if len(key) != ed25519.PublicKeySize {
		return "(no key)"
	}
	return "machine " + machine.FingerprintOf(key).String()[:16]
}

// mayHold reports whether the Machine with key may hold the log of config
// (the Project log when config is zero), as st sees it: every Machine of
// the Project holds the Project log; a Config log only Machines that may
// read the Config (PRD 9.4, 11.4).
func mayHold(st *project.State, key ed25519.PublicKey, config change.ConfigID) bool {
	if config.IsZero() {
		_, ok := st.Machine(key)
		return ok
	}
	return st.CanRead(config, key)
}

// flows reports whether the log of config may go from the Machine with key
// from to the one with key to, as st sees it: to may hold it, and from
// holds it or created it. A Config's creator without a Grant on it still
// holds the log's first Change, which nobody else can hand on (PRD 10.1):
// it sends the log but never receives it.
func flows(st *project.State, from, to ed25519.PublicKey, config change.ConfigID) bool {
	if !mayHold(st, to, config) {
		return false
	}
	if mayHold(st, from, config) {
		return true
	}
	c, ok := st.Config(config)
	return ok && c.Creator.Equal(from)
}

// shared reports whether the log goes either way between this Machine and
// the one with key, as st sees it: only then is it synced.
func (n *Node) shared(st *project.State, key ed25519.PublicKey, config change.ConfigID) bool {
	return flows(st, n.self(), key, config) || flows(st, key, n.self(), config)
}
