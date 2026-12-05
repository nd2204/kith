package replicate

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
)

// minorAddresses is the protocol minor that added POST /addresses.
const minorAddresses = 1

// Machines learn where other Machines are by telling each other, on every
// sync at minor 1 or above, the addresses they reached (PRD 11.4). Each
// side tells only Machines of a Project both hold, never the other side
// itself. What is heard is a candidate (Address.Heard): SyncAll dials it
// wanting that Machine's key, so mTLS proves who answers, and only reaching
// the Machine there makes it its address.

// toldAddress is one Machine's address, as told in POST /addresses.
type toldAddress struct {
	Machine string `json:"machine"`
	Addr    string `json:"addr"`
}

type addressesBody struct {
	Addresses []toldAddress `json:"addresses"`
}

// tell lists the addresses this Machine reached of Machines that share a
// Project, as v sees it, with the one with key other.
func (n *Node) tell(v view, other ed25519.PublicKey) []toldAddress {
	if n.Book == nil {
		return nil
	}
	known, err := n.Book.Addresses()
	if err != nil {
		n.logf("address book: %v", err)
		return nil
	}
	out := []toldAddress{}
	for _, a := range known {
		if a.Addr == "" || a.Seen.IsZero() || !n.alongside(v, other, a.Machine) {
			continue
		}
		out = append(out, toldAddress{Machine: hex.EncodeToString(a.Machine), Addr: a.Addr})
	}
	return out
}

// hear notes, as candidates, the addresses the Machine with key from told
// of Machines it shares a Project with, as v sees it. Anything else it
// told is ignored. OnAddress is called once if any was news.
func (n *Node) hear(v view, from ed25519.PublicKey, told []toldAddress) {
	if n.Book == nil {
		return
	}
	news := false
	for _, t := range told {
		key, err := hex.DecodeString(t.Machine)
		if err != nil || len(key) != ed25519.PublicKeySize || t.Addr == "" || !n.alongside(v, from, key) {
			continue
		}
		isNew, err := n.Book.Hear(key, t.Addr)
		if err != nil {
			n.logf("address book: %v", err)
			return
		}
		if isNew {
			news = true
			n.logf("%s says %s is at %s", v.name(from), v.name(key), t.Addr)
		}
	}
	if news && n.OnAddress != nil {
		n.OnAddress()
	}
}

// alongside reports whether the Machine with key is a third Machine of a
// Project, in v, that also has other: neither this Machine nor other.
func (n *Node) alongside(v view, other, key ed25519.PublicKey) bool {
	if key.Equal(n.self()) || key.Equal(other) {
		return false
	}
	for _, st := range v {
		_, hasOther := st.Machine(other)
		_, hasKey := st.Machine(key)
		if hasOther && hasKey {
			return true
		}
	}
	return false
}

// exchangeAddresses tells the other side the addresses this Machine
// reached and hears those it reached. It runs after the logs, so both
// views include the Machines the sync just brought. Addresses are soft
// state: a failure is reported, not returned.
func (s *session) exchangeAddresses(ctx context.Context) {
	if s.minor < minorAddresses {
		return
	}
	n := s.n
	v, err := n.view()
	if err != nil {
		n.logf("addresses: %v", err)
		return
	}
	var theirs addressesBody
	if err := s.call(ctx, http.MethodPost, "/addresses", addressesBody{Addresses: n.tell(v, s.other)}, &theirs); err != nil {
		n.logf("addresses from %s: %v", v.name(s.other), err)
		return
	}
	n.hear(v, s.other, theirs.Addresses)
}

// serveAddresses answers POST /addresses from the Machine with key.
func (n *Node) serveAddresses(key ed25519.PublicKey) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var theirs addressesBody
		if !readJSON(w, r, &theirs) {
			return
		}
		v, err := n.view()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		n.hear(v, key, theirs.Addresses)
		writeJSON(w, addressesBody{Addresses: n.tell(v, key)})
	}
}
