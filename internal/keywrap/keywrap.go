// Package keywrap is the second half of a Grant (PRD 9.4, 12.6): an Admin
// signs the Grant in the Project log, and the first kith process on a
// Machine holding the Config to see it wraps the Config's data keys to the
// newly granted Machine, in a key Change of the Config's log. The Admin
// need not hold any secret.
//
// The Agent runs it whenever a Project log may have changed, and so do the
// commands that write Grants and `kith sync`. Two holders wrapping at once
// write two key Changes; both are valid, and the second is merely
// redundant.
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
}

// Run wraps, for every Config of proj on which the Machine with keys has a
// Grant and holds data keys, those keys to every Machine that may read the
// Config but has none yet, and stores the key Changes in s. It returns
// what it wrapped.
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
		missing := st.Missing(proj, cfg)
		if !st.CanRead() || len(missing) == 0 {
			continue
		}
		c, err := st.Wrap(missing, now, keys.Signing)
		if err != nil {
			return out, fmt.Errorf("config %q: %w", cfg.Name, err)
		}
		if err := log.Put(c); err != nil {
			return out, err
		}
		out = append(out, Wrapped{Config: cfg, Machines: missing})
	}
	return out, nil
}
