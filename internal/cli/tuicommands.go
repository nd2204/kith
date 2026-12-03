package cli

import (
	"fmt"
	"strings"

	"github.com/nd2204/kith/internal/resolve"
	"github.com/nd2204/kith/internal/session"
	"github.com/nd2204/kith/internal/tui"
)

// commandRunner runs the Named commands of the Project with id, in hex, as
// `kith run` would from the TUI's directory: from the kith.yaml naming that
// Project under the git root, which may not be the nearest one.
func (b *tuiBackend) commandRunner(id string) (runner, error) {
	w, err := b.findProject(id)
	if err != nil {
		return runner{}, err
	}
	f := &setupFile{env: b.env, loaded: true}
	if s, ok := b.setups()[w.proj.Slug]; ok {
		f.s = s.s
	}
	w.setup = f
	return runner{w: w}, nil
}

func (b *tuiBackend) Commands(id string) (string, []tui.Command, error) {
	defer b.drain()
	r, err := b.commandRunner(id)
	if err != nil {
		return "", nil, err
	}
	s, _ := r.w.setup.get()
	if s == nil {
		return "", nil, nil
	}
	var cmds []tui.Command
	for _, name := range s.Names() {
		c := s.Commands[name]
		cmds = append(cmds, tui.Command{Name: name, Run: c.Run, Description: c.Description, Environments: c.Environments})
	}
	// What stops every command: no Config to run with, or none this Machine
	// may use.
	cfg, err := r.runConfig("")
	var values map[string]string
	if err == nil {
		values, err = resolve.All(&source{w: r.w}, r.w.proj.Slug, cfg.Name)
	}
	if err != nil {
		for i := range cmds {
			cmds[i].Blocked = err.Error()
		}
		return cfg.Name, cmds, nil
	}
	for i, c := range cmds {
		named := s.Commands[c.Name]
		if wrong := wrongEnvironment(c.Name, &named, cfg); wrong != nil {
			cmds[i].Blocked = fmt.Sprintf("runs only in %s; %s is in %s", strings.Join(named.Environments, ", "), cfg.Name, cfg.Environment)
			continue
		}
		if _, missing, err := r.missing(values, &named); err != nil {
			cmds[i].Blocked = err.Error()
		} else if len(missing) > 0 {
			cmds[i].Blocked = "missing " + strings.Join(missing, ", ")
		}
	}
	return cfg.Name, cmds, nil
}

func (b *tuiBackend) Start(id, name string, width, height int) (tui.Session, []string, error) {
	r, err := b.commandRunner(id)
	if err != nil {
		return nil, b.drain(), err
	}
	child, cleanup, err := r.prepare("", name, nil)
	if err != nil {
		return nil, b.drain(), err
	}
	s, err := session.Start(child, width, height, cleanup)
	if err != nil {
		cleanup()
		return nil, b.drain(), fmt.Errorf("starting %s: %w", name, err)
	}
	return s, b.drain(), nil
}
