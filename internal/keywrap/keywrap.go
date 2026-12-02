// Package keywrap is the second half of a Grant or a revocation (PRD 9.4,
// 9.6, 12.6): an Admin signs it in the Project log, and the first kith
// process on a Machine holding the Config to see it writes a key Change of
// the Config's log. For a Grant, it wraps the Config's data keys to the
// newly granted Machine; for a revocation, it rotates the data key to a new
// epoch that the revoked Machine is not wrapped. The Admin need not hold
// any secret.
//
// The Agent runs it whenever a Project log may have changed, and so do the
// commands that write Grants and `kith sync`. Two holders wrapping at once
// write two key Changes; both are valid, and the second is merely
// redundant. Two holders rotating at once start two concurrent epochs;
// both are valid, and the next write picks one.
package keywrap

import (
	"crypto/ed25519"
	"fmt"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

// Wrapped is one key Change written: a Config's data keys wrapped to
// Machines.
type Wrapped struct {
	Config   project.Config
	Machines []project.Machine
	// Rotated is true when the Change started a new epoch, because a
	// Machine that may no longer read the Config held its data key.
	Rotated bool
}

// Run, for every Config of proj on which the Machine with keys has a Grant
// and holds data keys, rotates the data key when a Machine that may no
// longer read the Config holds the current one, or else wraps the keys to
// every Machine that may read the Config but lacks them; it stores the key
// Changes in s and returns what it wrote.
func Run(s *store.Store, proj *project.State, keys machine.Keys, now time.Time) ([]Wrapped, error) {
	if change.Writable(proj.FormatFloor) != nil {
		// Too old to write to this Project; `kith self-update` lifts it.
		return nil, nil
	}
	self := keys.Signing.Public().(ed25519.PublicKey)
	var out []Wrapped
	for _, cfg := range proj.Configs {
		if !proj.HasGrant(cfg.ID, self) {
			continue
		}
		log := s.Log(proj.ID, cfg.ID)
		cs, err := log.All()
		if err != nil {
			return out, err
		}
		st, err := config.Replay(proj, cfg, cs, keys.Identity)
		if err != nil {
			return out, fmt.Errorf("config %q: %w", cfg.Name, err)
		}
		if !st.CanRead() {
			continue
		}
		var c change.Change
		w := Wrapped{Config: cfg}
		if len(st.Exposed(proj, cfg)) > 0 {
			w.Rotated = true
			for _, m := range proj.Machines {
				if proj.CanRead(cfg.ID, m.Key) {
					w.Machines = append(w.Machines, m)
				}
			}
			c, err = st.Rotate(proj, cfg, now, keys.Signing)
		} else {
			if w.Machines = st.Missing(proj, cfg); len(w.Machines) == 0 {
				continue
			}
			c, err = st.Wrap(w.Machines, now, keys.Signing)
		}
		if err != nil {
			return out, fmt.Errorf("config %q: %w", cfg.Name, err)
		}
		if err := log.Put(c); err != nil {
			return out, err
		}
		out = append(out, w)
	}
	return out, nil
}
