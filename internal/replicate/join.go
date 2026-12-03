package replicate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/invite"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
)

// DefaultJoinLimit caps the join requests pending at once for one Invite
// (PRD 22): enough for a person's few computers, few enough that a leaked
// code cannot bury the Admin in requests.
const DefaultJoinLimit = 5

// ErrJoinRefused means the Admin's Agent turned a join request down: the
// Invite is not live, the request was denied, or the Invite has too many
// requests pending. The error says which.
var ErrJoinRefused = errors.New("join refused")

// ErrNoJoinRequest means no request is pending for that key.
var ErrNoJoinRequest = errors.New("no pending join request")

// JoinRequest is a computer asking, with an Invite, to become a Machine of
// a Project. It lives only in the Agent of the Machine that issued the
// Invite, never in a log: the log holds nothing from a Machine not yet
// trusted (PRD 10.2).
type JoinRequest struct {
	// Machine is the key the computer proved in the TLS handshake.
	Machine   ed25519.PublicKey
	Recipient string
	// Name is the Machine name the computer asked for.
	Name    string
	Version string
	Project change.ProjectID
	// WhoIs is who the tailnet says the computer is; empty if unknown.
	WhoIs string
	// Addr is the address it called from, without the port; empty if
	// unknown.
	Addr  string
	Filed time.Time

	secret invite.Secret
}

// Lobby holds the join requests filed with this Machine. It is safe to use
// from several goroutines.
type Lobby struct {
	// Invites are the Invites this Machine issued.
	Invites *invite.Ledger
	// Limit caps the requests pending per Invite; zero means
	// DefaultJoinLimit.
	Limit int

	mu     sync.Mutex
	reqs   []JoinRequest
	denied map[string]bool
}

func (l *Lobby) limit() int {
	if l.Limit > 0 {
		return l.Limit
	}
	return DefaultJoinLimit
}

// deniedKey names a denial: a key turned down for one Invite.
func deniedKey(key ed25519.PublicKey, s invite.Secret) string {
	return hex.EncodeToString(key) + hex.EncodeToString(s[:])
}

// Pending returns the requests whose Invite is still live, oldest first,
// and forgets the others.
func (l *Lobby) Pending(now time.Time) ([]JoinRequest, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var keep []JoinRequest
	for _, r := range l.reqs {
		_, ok, err := l.Invites.Check(r.Project, r.secret, now)
		if err != nil {
			return nil, err
		}
		if ok {
			keep = append(keep, r)
		}
	}
	l.reqs = keep
	return slices.Clone(keep), nil
}

// Resolve removes the request of the computer with key. Denied, it may not
// file again with the same Invite; approved, its next request finds it a
// Machine of the Project.
func (l *Lobby) Resolve(key ed25519.PublicKey, approved bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.reqs, func(r JoinRequest) bool { return r.Machine.Equal(key) })
	if i < 0 {
		return ErrNoJoinRequest
	}
	if !approved {
		if l.denied == nil {
			l.denied = map[string]bool{}
		}
		l.denied[deniedKey(key, l.reqs[i].secret)] = true
	}
	l.reqs = slices.Delete(l.reqs, i, i+1)
	return nil
}

// file records r, or refreshes the request already pending for its key;
// fresh says which. A refusal comes back as an HTTP status and a message
// for the computer.
func (l *Lobby) file(r JoinRequest) (fresh bool, code int, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.denied[deniedKey(r.Machine, r.secret)] {
		return false, http.StatusForbidden, "the Admin denied this machine's request"
	}
	if i := slices.IndexFunc(l.reqs, func(o JoinRequest) bool { return o.Machine.Equal(r.Machine) }); i >= 0 {
		r.Filed = l.reqs[i].Filed
		l.reqs[i] = r
		return false, 0, ""
	}
	n := 0
	for _, o := range l.reqs {
		if o.secret == r.secret {
			n++
		}
	}
	if n >= l.limit() {
		return false, http.StatusTooManyRequests, fmt.Sprintf("this invite already has %d requests waiting; ask the Admin to deal with them or for a new invite", n)
	}
	l.reqs = append(l.reqs, r)
	return true, 0, ""
}

// Wire bodies of POST /join.
type (
	joinBody struct {
		Project   string `json:"project"`
		Secret    string `json:"secret"`
		Name      string `json:"name"`
		Recipient string `json:"recipient"`
		Version   string `json:"version"`
	}
	joinAnswer struct {
		// Status is "pending" or "approved".
		Status string `json:"status"`
	}
)

// serveJoin answers POST /join, the one endpoint open to a key that is no
// Machine of any Project held here.
func (n *Node) serveJoin(key ed25519.PublicKey, remote net.Addr) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if n.Lobby == nil {
			http.Error(w, "this machine takes no join requests", http.StatusNotFound)
			return
		}
		// Strangers reach this: a request is a few hundred bytes.
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		var req joinBody
		if !readJSON(w, r, &req) {
			return
		}
		var p change.ProjectID
		var s invite.Secret
		if b, err := hex.DecodeString(req.Project); err != nil || len(b) != len(p) {
			http.Error(w, "bad project id", http.StatusBadRequest)
			return
		} else {
			copy(p[:], b)
		}
		if b, err := hex.DecodeString(req.Secret); err != nil || len(b) != len(s) {
			http.Error(w, "bad invite secret", http.StatusBadRequest)
			return
		} else {
			copy(s[:], b)
		}
		// A computer already approved learns so whatever became of the
		// Invite, and goes on to sync.
		v, err := n.view()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if st := v.project(p); st != nil {
			if _, ok := st.Machine(key); ok {
				writeJSON(w, joinAnswer{Status: "approved"})
				return
			}
		}
		_, live, err := n.Lobby.Invites.Check(p, s, n.now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !live || v.project(p) == nil {
			http.Error(w, "the invite has expired or was revoked; ask the Admin for a new one", http.StatusForbidden)
			return
		}
		if err := project.ValidateMachineName(req.Name); err != nil {
			http.Error(w, "bad machine name: "+err.Error(), http.StatusBadRequest)
			return
		}
		if _, err := age.ParseX25519Recipient(req.Recipient); err != nil {
			http.Error(w, "bad age recipient", http.StatusBadRequest)
			return
		}
		jr := JoinRequest{
			Machine: key, Recipient: req.Recipient, Name: req.Name, Version: req.Version,
			Project: p, Filed: n.now(), secret: s,
		}
		if n.WhoIs != nil {
			jr.WhoIs = n.WhoIs(r.Context(), remote)
		}
		if tcp, ok := remote.(*net.TCPAddr); ok {
			jr.Addr = tcp.IP.String()
		}
		fresh, code, msg := n.Lobby.file(jr)
		if code != 0 {
			http.Error(w, msg, code)
			return
		}
		if fresh {
			n.logf("join request from %s (%q) for project %s", describe(key), req.Name, p)
		}
		writeJSON(w, joinAnswer{Status: "pending"})
	}
}

// JoinResult is what one join attempt came to.
type JoinResult struct {
	// Approved is true once this Machine is in the Project; Report is then
	// the sync that fetched the Project log.
	Approved bool
	Report   Report
}

// Join asks the Agent named in code to let this Machine into its Project,
// under name and with recipient for its Config keys. The Agent must prove
// the key code fingerprints. While the request waits, Join returns at once
// with Approved false; ask again to learn more. Once approved, Join syncs
// the Project's logs with that Agent before it returns.
func (n *Node) Join(ctx context.Context, code invite.Code, name, recipient string) (JoinResult, error) {
	var res JoinResult
	addr := code.Addr()
	s, err := n.open(ctx, addr, func(key ed25519.PublicKey) error {
		if machine.FingerprintOf(key) != code.Admin {
			return fmt.Errorf("%s does not hold the key the invite names: reached %s", addr, describe(key))
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	defer s.close()

	body, _ := json.Marshal(joinBody{
		Project: code.Project.String(), Secret: hex.EncodeToString(code.Secret[:]),
		Name: name, Recipient: recipient, Version: n.Version,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://kith/join", bytes.NewReader(body))
	if err != nil {
		return res, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.cc.RoundTrip(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return res, fmt.Errorf("%w: %s", ErrJoinRefused, strings.TrimSpace(string(msg)))
		}
		return res, fmt.Errorf("join at %s: %s: %s", addr, resp.Status, strings.TrimSpace(string(msg)))
	}
	var ans joinAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&ans); err != nil {
		return res, err
	}
	if ans.Status != "approved" {
		return res, nil
	}
	res.Approved = true
	if err := s.greet(ctx, addr); err != nil {
		return res, err
	}
	res.Report = Report{Machine: s.other, Hello: s.hello}
	// Joining a Project this Machine forgot takes it back.
	if err := n.Store.Unforget(code.Project); err != nil {
		return res, err
	}
	logs, err := s.syncProject(ctx, code.Project)
	res.Report.Logs = logs
	return res, err
}
