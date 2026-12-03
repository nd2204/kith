// Package ipc is how kith commands talk to the Agent running on the same
// computer (PRD 11.2): HTTP with JSON bodies over a Unix socket, agent.sock
// in the state dir, mode 0600 in a directory kept to the user. Windows has
// Unix sockets too; the directory's ACL keeps it to the user there.
//
// IPC carries nudges, status and join requests, never a secret: a join
// request is public keys and names. Commands that write the logs do so
// themselves; the Agent only learns of it, by a nudge, and syncs.
//
// Endpoints:
//
//	POST /nudge                      the logs changed: sync soon
//	GET  /status                     Status
//	GET  /peers                      [Peer…]
//	GET  /join/requests              [JoinRequest…]
//	POST /join/requests/<key>/approve  forget the request: it is in the log
//	POST /join/requests/<key>/deny     forget it, and refuse it again
//
// <key> is the joining Machine's Ed25519 key in hex.
package ipc

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/private"
	"github.com/nd2204/kith/internal/replicate"
)

// SocketName is the socket's name in the state dir.
const SocketName = "agent.sock"

// maxPath is the longest socket path every OS takes (macOS: 104 bytes
// with the terminating NUL).
const maxPath = 103

// ErrNoAgent means no Agent answers on this computer.
var ErrNoAgent = errors.New("the Agent is not running on this computer; start it with `kith agent install`, or `kith agent` in the foreground")

// Status is what the Agent says of itself.
type Status struct {
	PID     int    `json:"pid"`
	Version string `json:"version"`
	// Port is where the Agent listens for other Machines.
	Port int `json:"port"`
}

// Agent is the Agent's side of IPC.
type Agent struct {
	Status Status
	// Lobby holds the join requests filed with the Agent.
	Lobby *replicate.Lobby
	// Nudged is called when a command says it wrote the logs. It must not
	// block; nil ignores nudges.
	Nudged func()
	// Peers says what the Agent learned of other Machines by syncing with
	// them; nil knows none.
	Peers func() ([]Peer, error)
	// Now defaults to time.Now.
	Now func() time.Time
}

func (a *Agent) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// Peer is what the Agent learned of another Machine by syncing with it
// since it started.
type Peer struct {
	// Machine is the Ed25519 key in hex.
	Machine string `json:"machine"`
	// Seen is when it last took part in a sync; Failed when a sync with it
	// last failed, and Err why. Zero when never.
	Seen   time.Time `json:"seen,omitzero"`
	Failed time.Time `json:"failed,omitzero"`
	Err    string    `json:"error,omitempty"`
	// Behind is, by Project id in hex, how many Changes this Machine holds
	// that it lacks; a Project is missing while the Agent cannot tell.
	Behind map[string]int `json:"behind,omitempty"`
}

// JoinRequest is a pending join request as IPC carries it.
type JoinRequest struct {
	// Machine is the Ed25519 key in hex.
	Machine   string `json:"machine"`
	Recipient string `json:"recipient"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Project   string `json:"project"`
	WhoIs     string `json:"whois,omitempty"`
	// Addr is the address it called from, without the port.
	Addr  string    `json:"addr,omitempty"`
	Filed time.Time `json:"filed"`
}

// Key returns the joining Machine's key.
func (r JoinRequest) Key() (ed25519.PublicKey, error) {
	b, err := hex.DecodeString(r.Machine)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("bad machine key %q", r.Machine)
	}
	return ed25519.PublicKey(b), nil
}

// For reports whether the request is for project.
func (r JoinRequest) For(project change.ProjectID) bool { return r.Project == project.String() }

func socketPath(stateDir string) (string, error) {
	p := filepath.Join(stateDir, SocketName)
	if len(p) > maxPath {
		return "", fmt.Errorf("the Agent's socket path %s is longer than %d bytes; use a shorter state dir", p, maxPath)
	}
	return p, nil
}

// Listen binds the socket in stateDir. It fails if an Agent already
// answers there, and replaces a socket left by one that died.
func Listen(stateDir string) (net.Listener, error) {
	path, err := socketPath(stateDir)
	if err != nil {
		return nil, err
	}
	if err := private.Dir(stateDir); err != nil {
		return nil, err
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, errors.New("an Agent is already running on this computer")
	}
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve answers commands on ln until ctx ends.
func (a *Agent) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	err := srv.Serve(ln)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /nudge", func(w http.ResponseWriter, r *http.Request) {
		if a.Nudged != nil {
			a.Nudged()
		}
		writeJSON(w, struct{}{})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.Status)
	})
	mux.HandleFunc("GET /peers", func(w http.ResponseWriter, r *http.Request) {
		out := []Peer{}
		if a.Peers != nil {
			ps, err := a.Peers()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			out = append(out, ps...)
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /join/requests", func(w http.ResponseWriter, r *http.Request) {
		out := []JoinRequest{}
		if a.Lobby != nil {
			rs, err := a.Lobby.Pending(a.now())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for _, jr := range rs {
				out = append(out, JoinRequest{
					Machine: hex.EncodeToString(jr.Machine), Recipient: jr.Recipient, Name: jr.Name,
					Version: jr.Version, Project: jr.Project.String(), WhoIs: jr.WhoIs, Addr: jr.Addr, Filed: jr.Filed,
				})
			}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /join/requests/{key}/{verdict}", func(w http.ResponseWriter, r *http.Request) {
		key, err := JoinRequest{Machine: r.PathValue("key")}.Key()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		verdict := r.PathValue("verdict")
		if verdict != "approve" && verdict != "deny" {
			http.NotFound(w, r)
			return
		}
		if a.Lobby == nil {
			http.Error(w, replicate.ErrNoJoinRequest.Error(), http.StatusNotFound)
			return
		}
		if err := a.Lobby.Resolve(key, verdict == "approve"); err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, replicate.ErrNoJoinRequest) {
				code = http.StatusNotFound
			}
			http.Error(w, err.Error(), code)
			return
		}
		writeJSON(w, struct{}{})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// Client talks to the Agent of this computer.
type Client struct {
	path string
	hc   *http.Client
}

// Dial returns a client for the Agent whose socket is in stateDir. It
// connects on each call.
func Dial(stateDir string) (*Client, error) {
	path, err := socketPath(stateDir)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
			},
		},
	}
	return &Client{path: path, hc: hc}, nil
}

func (c *Client) call(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return ErrNoAgent
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		text := strings.TrimSpace(string(msg))
		if resp.StatusCode == http.StatusNotFound && text == replicate.ErrNoJoinRequest.Error() {
			return replicate.ErrNoJoinRequest
		}
		return fmt.Errorf("agent: %s: %s", resp.Status, text)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// Nudge tells the Agent this computer's logs changed, so it syncs them with
// the other Machines now rather than at its next round.
func (c *Client) Nudge(ctx context.Context) error {
	var out struct{}
	return c.call(ctx, http.MethodPost, "/nudge", &out)
}

// Status asks the Agent about itself.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	return s, c.call(ctx, http.MethodGet, "/status", &s)
}

// Peers asks what the Agent learned of other Machines. An Agent older than
// this kith answers with an error.
func (c *Client) Peers(ctx context.Context) ([]Peer, error) {
	var out []Peer
	return out, c.call(ctx, http.MethodGet, "/peers", &out)
}

// JoinRequests lists the join requests pending with the Agent.
func (c *Client) JoinRequests(ctx context.Context) ([]JoinRequest, error) {
	var out []JoinRequest
	return out, c.call(ctx, http.MethodGet, "/join/requests", &out)
}

// ResolveJoin tells the Agent the request of key was approved, so it is
// now in the Project log, or denied.
func (c *Client) ResolveJoin(ctx context.Context, key ed25519.PublicKey, approved bool) error {
	verdict := "deny"
	if approved {
		verdict = "approve"
	}
	var out struct{}
	return c.call(ctx, http.MethodPost, "/join/requests/"+hex.EncodeToString(key)+"/"+verdict, &out)
}
