package replicate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/dag"
	"github.com/nd2204/kith/internal/store"
)

// Report is what one sync with one Machine did.
type Report struct {
	// Machine is the key the other side proved.
	Machine ed25519.PublicKey
	Hello   Hello
	Logs    []LogReport
}

// Fetched totals the Changes stored here.
func (r Report) Fetched() (n int) {
	for _, l := range r.Logs {
		n += l.Fetched
	}
	return n
}

// Pushed totals the Changes stored on the other side.
func (r Report) Pushed() (n int) {
	for _, l := range r.Logs {
		n += l.Pushed
	}
	return n
}

// LogReport is what one sync did to one log.
type LogReport struct {
	Project change.ProjectID
	// Config is zero for the Project log.
	Config change.ConfigID
	// Fetched Changes were stored here; Pushed ones were stored there.
	Fetched, Pushed int
	// Dropped Changes, either way, did not decode or lacked a parent.
	Dropped int
	// Refused means the other side does not share the log with this
	// Machine: its view of the Project log differs from this one's.
	Refused bool
}

// Sync syncs every log this Machine shares with the Machine at addr, then
// returns. want, if set, is the key that Machine must have; otherwise any
// Machine of a Project held here will do.
//
// The Node notes how it went, for Peers: a failure against the Machine
// expected or reached, and what the other side holds once it is done.
func (n *Node) Sync(ctx context.Context, addr string, want ed25519.PublicKey) (rep Report, err error) {
	defer func() {
		other := want
		if rep.Machine != nil {
			other = rep.Machine
		}
		if err != nil {
			n.failed(other, err)
		} else if other != nil {
			n.completed(other)
		}
	}()
	s, err := n.open(ctx, addr, n.trustMachine(want))
	if err != nil {
		return Report{}, err
	}
	defer s.close()
	if err := s.greet(ctx, addr); err != nil {
		return Report{Machine: s.other}, err
	}
	rep = Report{Machine: s.other, Hello: s.hello}
	v, err := n.view()
	if err != nil {
		return rep, err
	}
	for _, st := range v {
		if !n.shared(st, s.other, change.ConfigID{}) {
			continue
		}
		logs, err := s.syncProject(ctx, st.ID)
		rep.Logs = append(rep.Logs, logs...)
		if err != nil {
			return rep, err
		}
	}
	s.exchangeAddresses(ctx)
	return rep, nil
}

// syncProject syncs the Project log of id, then each of its Config logs
// both sides may hold.
func (s *session) syncProject(ctx context.Context, id change.ProjectID) ([]LogReport, error) {
	lr, err := s.syncLog(ctx, id, change.ConfigID{}, true, true)
	logs := []LogReport{lr}
	if err != nil {
		return logs, err
	}
	// The Project log may have just brought Grants: wrap the data keys
	// they call for, then judge the Config logs on the new state, so the
	// wraps travel in this very sync.
	s.n.wrap(id)
	st, err := s.n.project(id)
	if err != nil {
		return logs, err
	}
	for _, cfg := range st.Configs {
		if !s.n.shared(st, s.other, cfg.ID) {
			continue
		}
		lr, err := s.syncLog(ctx, id, cfg.ID, s.n.allows(inward, st, s.other, cfg.ID), s.n.allows(outward, st, s.other, cfg.ID))
		logs = append(logs, lr)
		if err != nil {
			return logs, err
		}
	}
	return logs, nil
}

// session is one sync over one connection.
type session struct {
	n     *Node
	conn  io.Closer
	cc    *http2.ClientConn
	other ed25519.PublicKey
	hello Hello
	// minor is the protocol minor agreed on hello.
	minor int
}

// open connects to the computer at addr, which must prove a key trust
// accepts.
func (n *Node) open(ctx context.Context, addr string, trust func(ed25519.PublicKey) error) (_ *session, err error) {
	conn, err := n.Dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()
	cfg, err := n.tlsConfig(false, trust)
	if err != nil {
		return nil, err
	}
	tc := tls.Client(conn, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("handshake with %s: %w", addr, err)
	}
	key, err := otherKey(tc.ConnectionState())
	if err != nil {
		return nil, fmt.Errorf("handshake with %s: %w", addr, err)
	}
	cc, err := (&http2.Transport{}).NewClientConn(tc)
	if err != nil {
		return nil, err
	}
	return &session{n: n, conn: tc, cc: cc, other: key}, nil
}

// greet says hello, records where the other Machine was reached, and
// checks the two speak a common protocol minor. With TLS 1.3 the other
// side judges this Machine's certificate after the handshake has returned
// here, so a refusal surfaces on hello.
func (s *session) greet(ctx context.Context, addr string) error {
	n := s.n
	if err := s.call(ctx, http.MethodPost, "/hello", n.hello(), &s.hello); err != nil {
		if errors.Is(err, errRefused) {
			err = fmt.Errorf("%s does not know this machine", addr)
		}
		return fmt.Errorf("hello to %s: %w", addr, err)
	}
	minor, minorErr := n.hello().Minor(s.hello)
	s.minor = minor
	if n.Book != nil {
		if err := n.Book.Record(Address{Machine: s.other, Addr: addr, Seen: n.now(), Hello: s.hello, Minor: minor}); err != nil {
			n.logf("address book: %v", err)
		}
	}
	if minorErr != nil {
		return fmt.Errorf("%s: %w", addr, minorErr)
	}
	return nil
}

func (s *session) close() {
	s.cc.Close()
	s.conn.Close()
}

// errRefused is the other side's 403: it does not share the log.
var errRefused = errors.New("refused")

func (s *session) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://kith"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.cc.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	r := io.LimitReader(resp.Body, maxBody)
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(r).Decode(out)
	case http.StatusForbidden:
		return errRefused
	}
	msg, _ := io.ReadAll(io.LimitReader(r, 1<<10))
	return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(msg)))
}

// syncLog pulls the log when pull, then pushes it when push.
func (s *session) syncLog(ctx context.Context, p change.ProjectID, c change.ConfigID, pull, push bool) (LogReport, error) {
	r := LogReport{Project: p, Config: c}
	path := logPath(p, c)
	var hb headsBody
	if err := s.call(ctx, http.MethodGet, path+"/heads", nil, &hb); err != nil {
		if errors.Is(err, errRefused) {
			r.Refused = true
			return r, nil
		}
		return r, err
	}
	heads, err := parseHashes(hb.Heads)
	if err != nil {
		return r, err
	}
	l := s.n.Store.Log(p, c)
	// The other side holds what it showed, whatever comes next.
	s.n.holds(s.other, p, c, heads...)
	if pull {
		if err := s.pull(ctx, l, path, heads, &r); err != nil {
			return r, err
		}
	}
	if !push {
		return r, nil
	}
	sent, err := s.push(ctx, l, path, heads, &r)
	if err != nil {
		return r, err
	}
	s.n.holds(s.other, p, c, sent...)
	return r, nil
}

// pull fetches what the other side holds and l lacks, walking back from
// heads along parent hashes, then stores it parents first.
func (s *session) pull(ctx context.Context, l *store.Log, path string, heads []change.Hash, r *LogReport) error {
	asked := map[change.Hash]bool{}
	var want []change.Hash
	enqueue := func(h change.Hash) {
		if !asked[h] && !l.Has(h) {
			asked[h] = true
			want = append(want, h)
		}
	}
	for _, h := range heads {
		enqueue(h)
	}
	got := map[change.Hash]change.Change{}
	for len(want) > 0 {
		batch := want[:min(len(want), batchSize)]
		want = want[len(batch):]
		var cb changesBody
		if err := s.call(ctx, http.MethodPost, path+"/fetch", fetchBody{Hashes: hexHashes(batch)}, &cb); err != nil {
			return err
		}
		for _, b := range cb.Changes {
			c, err := change.Decode(b)
			if err != nil {
				r.Dropped++
				s.n.logf("dropped a change from %s: %v", describe(s.other), err)
				continue
			}
			if _, dup := got[c.Hash()]; dup || !asked[c.Hash()] {
				r.Dropped++
				s.n.logf("dropped change %s from %s: not asked for", c.Hash(), describe(s.other))
				continue
			}
			got[c.Hash()] = c
			for _, p := range c.Header().Parents {
				enqueue(p)
			}
		}
	}
	for _, c := range parentsFirst(got) {
		switch err := s.n.put(l, c); {
		case err == nil:
			r.Fetched++
		case errors.Is(err, errDropped):
			r.Dropped++
			s.n.logf("dropped a change from %s: %v", describe(s.other), err)
		default:
			return err
		}
	}
	return nil
}

// push sends the other side the Changes of l it lacks. pull ran first, so
// l holds every Change the other side had: those are the ancestors of its
// heads, and everything else is news to it. A creator without a Grant does
// not pull, so it resends the Changes it cannot place under the other
// side's heads (just the log's first Change); storing them again does
// nothing.
//
// It returns the heads of what the other side then holds: l as it was.
func (s *session) push(ctx context.Context, l *store.Log, path string, heads []change.Hash, r *LogReport) ([]change.Hash, error) {
	all, err := l.All()
	if err != nil {
		return nil, err
	}
	byHash := make(map[change.Hash]change.Change, len(all))
	for _, c := range all {
		byHash[c.Hash()] = c
	}
	theirs := ancestors(byHash, heads)
	news := map[change.Hash]change.Change{}
	for h, c := range byHash {
		if !theirs[h] {
			news[h] = c
		}
	}
	send := parentsFirst(news)
	for len(send) > 0 {
		batch := send[:min(len(send), batchSize)]
		send = send[len(batch):]
		var cb changesBody
		for _, c := range batch {
			cb.Changes = append(cb.Changes, c.Bytes())
		}
		var res pushResult
		if err := s.call(ctx, http.MethodPost, path+"/push", cb, &res); err != nil {
			return nil, err
		}
		r.Pushed += res.Stored
		r.Dropped += res.Dropped
	}
	return dag.Heads(all), nil
}

// ancestors are heads and their ancestors, as far as byHash holds them.
func ancestors(byHash map[change.Hash]change.Change, heads []change.Hash) map[change.Hash]bool {
	out := map[change.Hash]bool{}
	stack := slices.Clone(heads)
	for len(stack) > 0 {
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c, ok := byHash[h]
		if out[h] || !ok {
			continue
		}
		out[h] = true
		stack = append(stack, c.Header().Parents...)
	}
	return out
}

// parentsFirst orders cs so every Change comes after those of its parents
// that are also in cs; ties go by hash, so the order is stable.
func parentsFirst(cs map[change.Hash]change.Change) []change.Change {
	waiting := make(map[change.Hash]int, len(cs))
	children := map[change.Hash][]change.Hash{}
	var ready []change.Hash
	for h, c := range cs {
		for _, p := range c.Header().Parents {
			if _, ok := cs[p]; ok {
				waiting[h]++
				children[p] = append(children[p], h)
			}
		}
		if waiting[h] == 0 {
			ready = append(ready, h)
		}
	}
	byHash := func(a, b change.Hash) int { return bytes.Compare(a[:], b[:]) }
	out := make([]change.Change, 0, len(cs))
	for len(ready) > 0 {
		slices.SortFunc(ready, byHash)
		h := ready[0]
		ready = ready[1:]
		out = append(out, cs[h])
		for _, ch := range children[h] {
			if waiting[ch]--; waiting[ch] == 0 {
				ready = append(ready, ch)
			}
		}
	}
	return out
}

// syncTimeout bounds one sync with one Machine inside SyncAll.
const syncTimeout = 2 * time.Minute

// Result is the outcome of syncing with one address.
type Result struct {
	Addr string
	// Name is the Machine's name in a Project held here, or a fingerprint
	// prefix; empty when the other side was never identified.
	Name   string
	Report Report
	Err    error
}

// SyncAll syncs, all at once, with every Machine the address book has an
// address for and with each of extra (host:port) not already covered.
// Machines no longer in any Project held here are skipped. A Machine is
// tried at the address it was reached at, then, if that fails or there is
// none, at the address another Machine told of (Address.Heard), wanting its
// key either way. Results are in that order: the book's, then extra's.
func (n *Node) SyncAll(ctx context.Context, extra ...string) ([]Result, error) {
	var targets []Address
	if n.Book != nil {
		known, err := n.Book.Addresses()
		if err != nil {
			return nil, err
		}
		targets = known
	}
	v, err := n.view()
	if err != nil {
		return nil, err
	}
	type target struct {
		addrs []string
		want  ed25519.PublicKey
	}
	targets = slices.DeleteFunc(targets, func(a Address) bool {
		return a.Machine.Equal(n.self()) || !v.knows(a.Machine)
	})
	// An address reached goes to the Machine reached there before any
	// Machine merely said to be there.
	reached := map[string]bool{}
	for _, a := range targets {
		reached[a.Addr] = true
	}
	done := map[string]bool{}
	var ts []target
	for _, a := range targets {
		var addrs []string
		if a.Addr != "" && !done[a.Addr] {
			done[a.Addr] = true
			addrs = append(addrs, a.Addr)
		}
		if a.Heard != "" && !reached[a.Heard] && !done[a.Heard] {
			done[a.Heard] = true
			addrs = append(addrs, a.Heard)
		}
		if len(addrs) > 0 {
			ts = append(ts, target{addrs, a.Machine})
		}
	}
	for _, addr := range extra {
		if !done[addr] {
			done[addr] = true
			ts = append(ts, target{[]string{addr}, nil})
		}
	}
	// One Machine at a time would leave the rest waiting on one that is
	// offline or hung: sync with all of them at once.
	out := make([]Result, len(ts))
	var wg sync.WaitGroup
	for i, tg := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = n.syncOne(ctx, v, tg.addrs, tg.want)
		}()
	}
	wg.Wait()
	return out, nil
}

// syncOne syncs with the Machine at the first of addrs that works. If none
// does, the result is that of the first: the address it was reached at
// says more than one heard of.
func (n *Node) syncOne(ctx context.Context, v view, addrs []string, want ed25519.PublicKey) Result {
	var first Result
	for i, addr := range addrs {
		r := n.syncAt(ctx, v, addr, want)
		if r.Err == nil {
			return r
		}
		if i == 0 {
			first = r
		}
		if ctx.Err() != nil {
			break
		}
	}
	return first
}

func (n *Node) syncAt(ctx context.Context, v view, addr string, want ed25519.PublicKey) Result {
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	rep, err := n.Sync(ctx, addr, want)
	r := Result{Addr: addr, Report: rep, Err: err}
	switch {
	case rep.Machine != nil:
		r.Name = v.name(rep.Machine)
	case want != nil:
		r.Name = v.name(want)
	}
	return r
}
