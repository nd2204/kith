package cli

import (
	"errors"
	"fmt"

	"github.com/nd2204/kith/internal/setup"
)

// setupFile is the kith.yaml nearest to the working directory, read on first
// use: commands that never need it do not fail on a broken one.
type setupFile struct {
	env    Env
	loaded bool
	s      *setup.Setup
	err    error
}

func newSetupFile(env Env) *setupFile { return &setupFile{env: env} }

// get returns the Setup, or nil when there is none. Its warnings go to
// stderr once.
func (f *setupFile) get() (*setup.Setup, error) {
	if !f.loaded {
		f.loaded = true
		f.s, f.err = setup.Find(f.env.Dir)
		if errors.Is(f.err, setup.ErrNotFound) {
			f.s, f.err = nil, nil
		}
		if f.s != nil {
			for _, w := range f.s.Warnings {
				fmt.Fprintf(f.env.Stderr, "kith: warning: %s\n", w)
			}
		}
	}
	return f.s, f.err
}

// project is the Project slug the Setup names, or "".
func (f *setupFile) project() (slug, path string, err error) {
	s, err := f.get()
	if s == nil || err != nil {
		return "", "", err
	}
	return s.Project, s.Path, nil
}
