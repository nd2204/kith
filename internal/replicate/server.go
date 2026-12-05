package replicate

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

const (
	handshakeTimeout = 10 * time.Second
	// maxBody caps a request or response body: a full batch of the largest
	// Changes fits with room to spare.
	maxBody = 64 << 20
)

// Serve answers other Machines on ln until ctx ends, then closes ln and
// waits for open connections to finish. A key that is no Machine of a
// Project held here reaches only POST /join (PRD 10.2, 20).
func (n *Node) Serve(ctx context.Context, ln net.Listener) error {
	cfg, err := n.tlsConfig(true, nil)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			n.serveConn(ctx, c, cfg)
		}()
	}
}

func (n *Node) serveConn(ctx context.Context, c net.Conn, cfg *tls.Config) {
	defer c.Close()
	tc := tls.Server(c, cfg)
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	err := tc.HandshakeContext(hctx)
	cancel()
	if err != nil {
		if !errors.Is(err, io.EOF) { // a port probe, not a Machine
			n.logf("refused connection from %s: %v", c.RemoteAddr(), err)
		}
		return
	}
	key, err := otherKey(tc.ConnectionState())
	if err != nil {
		n.logf("refused connection from %s: %v", c.RemoteAddr(), err)
		return
	}
	stop := context.AfterFunc(ctx, func() { tc.Close() })
	defer stop()
	(&http2.Server{}).ServeConn(tc, &http2.ServeConnOpts{Context: ctx, Handler: n.handler(key, c.RemoteAddr())})
}

// handler serves one connection from the computer with key. Whether key
// is a Machine is judged on each request, against the Project logs as they
// are then: a computer approved while connected is let in at once.
func (n *Node) handler(key ed25519.PublicKey, remote net.Addr) http.Handler {
	mux := n.machineHandler(key, remote)
	join := n.serveJoin(key, remote)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/join" {
			join(w, r)
			return
		}
		v, err := n.view()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !v.knows(key) {
			n.logf("refused %s %s from %s: %v", r.Method, r.URL.Path, describe(key), ErrUnknownMachine)
			http.Error(w, ErrUnknownMachine.Error(), http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// machineHandler serves the endpoints open to Machines.
func (n *Node) machineHandler(key ed25519.PublicKey, remote net.Addr) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hello", func(w http.ResponseWriter, r *http.Request) {
		var theirs Hello
		if !readJSON(w, r, &theirs) {
			return
		}
		n.recordHello(key, remote, theirs)
		n.heard(key)
		writeJSON(w, n.hello())
	})
	mux.HandleFunc("POST /addresses", n.serveAddresses(key))
	mux.HandleFunc("GET /logs/{project}/{log}/heads", n.logHandler(key, either, func(w http.ResponseWriter, r *http.Request, l *store.Log) {
		heads, err := l.Heads()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, headsBody{Heads: hexHashes(heads)})
	}))
	mux.HandleFunc("POST /logs/{project}/{log}/fetch", n.logHandler(key, outward, func(w http.ResponseWriter, r *http.Request, l *store.Log) {
		var req fetchBody
		if !readJSON(w, r, &req) {
			return
		}
		if len(req.Hashes) > batchSize {
			http.Error(w, fmt.Sprintf("at most %d hashes per fetch", batchSize), http.StatusBadRequest)
			return
		}
		hs, err := parseHashes(req.Hashes)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var out changesBody
		for _, h := range hs {
			c, err := l.Get(h)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			out.Changes = append(out.Changes, c.Bytes())
			n.holds(key, l.Project(), l.Config(), h)
		}
		writeJSON(w, out)
	}))
	mux.HandleFunc("POST /logs/{project}/{log}/push", n.logHandler(key, inward, func(w http.ResponseWriter, r *http.Request, l *store.Log) {
		var req changesBody
		if !readJSON(w, r, &req) {
			return
		}
		if len(req.Changes) > batchSize {
			http.Error(w, fmt.Sprintf("at most %d changes per push", batchSize), http.StatusBadRequest)
			return
		}
		var res pushResult
		for _, b := range req.Changes {
			c, err := change.Decode(b)
			if err != nil {
				err = fmt.Errorf("%w: %v", errDropped, err)
			} else {
				err = n.put(l, c)
			}
			switch {
			case err == nil:
				res.Stored++
				n.holds(key, l.Project(), l.Config(), c.Hash())
			case errors.Is(err, errDropped):
				res.Dropped++
				n.logf("dropped a change from %s: %v", describe(key), err)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if l.Config().IsZero() && res.Stored > 0 {
			n.wrap(l.Project())
		}
		writeJSON(w, res)
	}))
	return mux
}

// direction is which way a log endpoint moves Changes, as the server sees
// it.
type direction int

const (
	either  direction = iota // heads: nothing moves yet
	outward                  // fetch: from this Machine to the caller
	inward                   // push: from the caller to this Machine
)

// allows reports whether the log of config may move in d between this
// Machine and the one with key.
func (n *Node) allows(d direction, st *project.State, key ed25519.PublicKey, config change.ConfigID) bool {
	switch d {
	case outward:
		return flows(st, n.self(), key, config)
	case inward:
		return flows(st, key, n.self(), config)
	}
	return n.shared(st, key, config)
}

// logHandler resolves the log a request names and lets it through only if
// the log may move in d, as this Machine's view says now: a Grant just
// pushed in the Project log opens its Config log within the same sync.
func (n *Node) logHandler(key ed25519.PublicKey, d direction, fn func(http.ResponseWriter, *http.Request, *store.Log)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, c, err := parseLog(r.PathValue("project"), r.PathValue("log"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		v, err := n.view()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		st := v.project(p)
		if st == nil || !n.allows(d, st, key, c) {
			http.Error(w, "log not shared with this machine", http.StatusForbidden)
			return
		}
		fn(w, r, n.Store.Log(p, c))
	}
}

// errDropped marks a Change that is not stored: it cannot be checked or
// does not belong where it was sent.
var errDropped = errors.New("dropped")

// put stores c in l, or says why it was dropped.
func (n *Node) put(l *store.Log, c change.Change) error {
	if h := c.Header(); h.Project != l.Project() || h.Config != l.Config() {
		return fmt.Errorf("%w: change %s belongs to another log", errDropped, c.Hash())
	}
	err := l.Put(c)
	if errors.Is(err, store.ErrMissingParent) {
		return fmt.Errorf("%w: %v", errDropped, err)
	}
	return err
}

func (n *Node) recordHello(key ed25519.PublicKey, remote net.Addr, h Hello) {
	if n.Book == nil {
		return
	}
	a := Address{Machine: key, Seen: n.now(), Hello: h}
	a.Minor, _ = n.hello().Minor(h)
	if tcp, ok := remote.(*net.TCPAddr); ok && h.Port > 0 {
		a.Addr = net.JoinHostPort(tcp.IP.String(), strconv.Itoa(h.Port))
	}
	if err := n.Book.Record(a); err != nil {
		n.logf("address book: %v", err)
	}
}

// Wire bodies.
type (
	headsBody struct {
		Heads []string `json:"heads"`
	}
	fetchBody struct {
		Hashes []string `json:"hashes"`
	}
	changesBody struct {
		Changes [][]byte `json:"changes"`
	}
	pushResult struct {
		Stored  int `json:"stored"`
		Dropped int `json:"dropped"`
	}
)

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(v); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func hexHashes(hs []change.Hash) []string {
	out := make([]string, len(hs))
	for i, h := range hs {
		out[i] = h.String()
	}
	return out
}

func parseHashes(ss []string) ([]change.Hash, error) {
	out := make([]change.Hash, len(ss))
	for i, s := range ss {
		h, err := change.ParseHash(s)
		if err != nil {
			return nil, err
		}
		out[i] = h
	}
	return out, nil
}

// logPath is the URL path of a log, named as in the store.
func logPath(p change.ProjectID, c change.ConfigID) string {
	name := "project"
	if !c.IsZero() {
		name = c.String()
	}
	return "/logs/" + p.String() + "/" + name
}

func parseLog(project, log string) (change.ProjectID, change.ConfigID, error) {
	var p change.ProjectID
	var c change.ConfigID
	if b, err := hex.DecodeString(project); err != nil || len(b) != len(p) {
		return p, c, fmt.Errorf("bad project id %q", project)
	} else {
		copy(p[:], b)
	}
	if log == "project" {
		return p, c, nil
	}
	b, err := hex.DecodeString(log)
	if err != nil || len(b) != len(c) || change.ConfigID(b).IsZero() {
		return p, c, fmt.Errorf("bad log %q", log)
	}
	copy(c[:], b)
	return p, c, nil
}
