package replicate

import (
	"crypto/ed25519"
	"encoding/hex"
	"sync"
	"time"

	"github.com/nd2204/kith/internal/change"
)

// Peer is what a Node learned of another Machine by syncing with it since
// the Node started: soft state, gone with the process (PRD 15.4).
type Peer struct {
	Machine ed25519.PublicKey
	// Seen is when the Machine last took part in a sync, either side
	// calling; Failed when a sync with it last failed, and Err why. Zero
	// when never.
	Seen, Failed time.Time
	Err          string
	// Behind is, by Project, how many Changes held here the Machine lacks
	// of the logs it may hold, as far as this Node knows: what it held
	// after the last sync, plus what it fetched or pushed since. A Project
	// is missing until this Node completed a sync with the Machine.
	Behind map[change.ProjectID]int
}

// peers is what a Node tracks of each Machine it syncs with.
type peers struct {
	mu sync.Mutex
	m  map[string]*peerState
}

type peerState struct {
	key          ed25519.PublicKey
	seen, failed time.Time
	err          string
	// synced is set once this Node completed a sync with the Machine:
	// from then on holds covers every log they share.
	synced bool
	// holds are, by log, Changes the Machine holds along with their
	// ancestors.
	holds map[string]map[change.Hash]bool
}

// get returns the state of key, made if new. p.mu must be held.
func (p *peers) get(key ed25519.PublicKey) *peerState {
	if p.m == nil {
		p.m = map[string]*peerState{}
	}
	k := hex.EncodeToString(key)
	s, ok := p.m[k]
	if !ok {
		s = &peerState{key: key, holds: map[string]map[change.Hash]bool{}}
		p.m[k] = s
	}
	return s
}

// heard notes that the Machine with key took part in a sync.
func (n *Node) heard(key ed25519.PublicKey) {
	n.peers.mu.Lock()
	defer n.peers.mu.Unlock()
	n.peers.get(key).seen = n.now()
}

// failed notes that a sync with the Machine with key failed with err.
func (n *Node) failed(key ed25519.PublicKey, err error) {
	if key == nil {
		return
	}
	n.peers.mu.Lock()
	defer n.peers.mu.Unlock()
	s := n.peers.get(key)
	s.failed, s.err = n.now(), err.Error()
}

// completed notes that a sync with the Machine with key went through every
// log they share.
func (n *Node) completed(key ed25519.PublicKey) {
	n.peers.mu.Lock()
	defer n.peers.mu.Unlock()
	s := n.peers.get(key)
	s.seen, s.synced = n.now(), true
}

// holds notes that the Machine with key holds hs, and their ancestors, of
// the log of config in project.
func (n *Node) holds(key ed25519.PublicKey, project change.ProjectID, config change.ConfigID, hs ...change.Hash) {
	if len(hs) == 0 {
		return
	}
	n.peers.mu.Lock()
	defer n.peers.mu.Unlock()
	s := n.peers.get(key)
	path := logPath(project, config)
	if s.holds[path] == nil {
		s.holds[path] = map[change.Hash]bool{}
	}
	for _, h := range hs {
		s.holds[path][h] = true
	}
}

// Peers returns what this Node learned of each Machine it synced with,
// either side calling, since it started.
func (n *Node) Peers() ([]Peer, error) {
	n.peers.mu.Lock()
	var states []peerState
	for _, s := range n.peers.m {
		c := *s
		c.holds = map[string]map[change.Hash]bool{}
		for path, hs := range s.holds {
			c.holds[path] = make(map[change.Hash]bool, len(hs))
			for h := range hs {
				c.holds[path][h] = true
			}
		}
		states = append(states, c)
	}
	n.peers.mu.Unlock()

	v, err := n.view()
	if err != nil {
		return nil, err
	}
	out := make([]Peer, 0, len(states))
	for _, s := range states {
		p := Peer{Machine: s.key, Seen: s.seen, Failed: s.failed, Err: s.err, Behind: map[change.ProjectID]int{}}
		if s.synced {
			for _, st := range v {
				if _, ok := st.Machine(s.key); !ok {
					continue
				}
				logs := []change.ConfigID{{}}
				for _, c := range st.Configs {
					logs = append(logs, c.ID)
				}
				total := 0
				for _, c := range logs {
					if !flows(st, n.self(), s.key, c) {
						continue
					}
					lacks, err := n.lacking(st.ID, c, s.holds[logPath(st.ID, c)])
					if err != nil {
						return nil, err
					}
					total += lacks
				}
				p.Behind[st.ID] = total
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// lacking counts the Changes of a log held here that are neither in held
// nor ancestors of a Change in it.
func (n *Node) lacking(project change.ProjectID, config change.ConfigID, held map[change.Hash]bool) (int, error) {
	all, err := n.Store.Log(project, config).All()
	if err != nil {
		return 0, err
	}
	byHash := make(map[change.Hash]change.Change, len(all))
	for _, c := range all {
		byHash[c.Hash()] = c
	}
	var hs []change.Hash
	for h := range held {
		hs = append(hs, h)
	}
	theirs := ancestors(byHash, hs)
	return len(all) - len(theirs), nil
}
