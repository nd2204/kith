package cli

import (
	"context"
	"encoding/hex"
	"sync"
	"time"

	"github.com/nd2204/kith/internal/clipboard"
	"github.com/nd2204/kith/internal/tui"
)

// The TUI's Invite and join (PRD 15.6): the code `kith invite` and `kith
// join` run, with what they print on stderr kept as notes.

// buildInfo is the kith the TUI runs as.
func (b *tuiBackend) buildInfo() BuildInfo {
	if b.env.call != nil {
		return b.env.call.info
	}
	return BuildInfo{}
}

func (b *tuiBackend) Invite(id string, ttl time.Duration) (tui.Invite, []string, error) {
	w, err := b.findProject(id)
	if err != nil {
		return tui.Invite{}, b.drain(), err
	}
	if err := w.requireAdmin("invite machines"); err != nil {
		return tui.Invite{}, b.drain(), err
	}
	code, until, err := issueInvite(b.env, w, ttl)
	if err != nil {
		return tui.Invite{}, b.drain(), err
	}
	return tui.Invite{Code: code.String(), Until: until}, b.drain(), nil
}

func (b *tuiBackend) RevokeInvites(id string) (int, []string, error) {
	w, err := b.findProject(id)
	if err != nil {
		return 0, b.drain(), err
	}
	if err := w.requireAdmin("revoke invites"); err != nil {
		return 0, b.drain(), err
	}
	ledger, err := b.env.invites()
	if err != nil {
		return 0, b.drain(), err
	}
	n, err := ledger.Revoke(w.proj.ID, b.env.Now())
	return n, b.drain(), err
}

// tuiJoin is the join the TUI has under way: one at a time, kept across
// tries so that a try after the first is one of the same `kith join`.
type tuiJoin struct {
	mu   sync.Mutex
	raw  string
	join *joinAttempt
}

func (b *tuiBackend) Join(ctx context.Context, raw string) (tui.JoinState, error) {
	b.join.mu.Lock()
	defer b.join.mu.Unlock()
	if b.join.join == nil || b.join.raw != raw {
		j, err := newJoinAttempt(b.buildInfo(), b.env, raw)
		if err != nil {
			return tui.JoinState{Notes: b.drain()}, err
		}
		b.join.raw, b.join.join = raw, j
	}
	j := b.join.join
	st := tui.JoinState{Admin: j.code.Addr(), Name: j.m.Name, Fingerprint: j.m.Fingerprint.String()}
	approved, retry, err := j.try(ctx)
	if err != nil {
		// Another enter starts afresh, as `kith join` run again does.
		b.join.join = nil
		st.Notes = b.drain()
		return st, err
	}
	st.Retry = retry
	if approved {
		b.join.join = nil
		in, err := j.joined()
		if err != nil {
			st.Notes = b.drain()
			return st, err
		}
		st.Approved = true
		st.Project, st.Slug, st.Machine, st.Member = hex.EncodeToString(in.project[:]), in.slug, in.machine, in.member
		st.Agent = b.agentInstalled()
	}
	st.Notes = b.drain()
	return st, nil
}

// agentInstalled reports whether the Agent is installed, or runs anyway:
// either way, nothing to offer.
func (b *tuiBackend) agentInstalled() bool {
	if m, err := b.env.service(); err == nil {
		if ok, err := m.Installed(); err == nil && ok {
			return true
		}
	}
	return b.env.agentDown() == nil
}

func (b *tuiBackend) InstallAgent() ([]string, error) {
	err := b.env.installAgent()
	return b.drain(), err
}

func (b *tuiBackend) Copy(text string) error {
	return clipboard.Write(text)
}
