package cli

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/replicate"
	"github.com/nd2204/kith/internal/setup"
	"github.com/nd2204/kith/internal/tui"
	"github.com/nd2204/kith/internal/update"
)

// openTUI runs the TUI (PRD 15): what `kith` without arguments does on a
// terminal. Elsewhere it prints the help, as before.
func openTUI(env Env, cmd *cobra.Command) error {
	if !env.interactive() || !drawable(env) {
		return cmd.Help()
	}
	b := newTUIBackend(env)
	w, err := b.Load()
	if err != nil {
		return err
	}
	if len(w.Projects) == 0 {
		return errors.New("no projects on this machine; create one with `kith projects create <slug>` or join one with `kith join <invite>`")
	}
	opts := []tea.ProgramOption{tea.WithInput(env.Stdin), tea.WithOutput(env.Stdout)}
	if !isTerminal(env.Stdout) {
		// No terminal to ask for its size: draw at a common one.
		opts = append(opts, tea.WithWindowSize(120, 36))
	}
	if ctx := env.Context; ctx != nil {
		opts = append(opts, tea.WithContext(ctx))
	}
	err = tui.Run(b, opts...)
	// What the TUI left unsaid, such as a last warning, is not lost.
	for _, n := range b.drain() {
		fmt.Fprintln(env.Stderr, n)
	}
	return err
}

// drawable reports whether the TUI has somewhere to draw: stdout is a
// terminal, or not a file at all (a test).
func drawable(env Env) bool {
	if _, ok := env.Stdout.(*os.File); !ok {
		return true
	}
	return isTerminal(env.Stdout)
}

// tuiBackend is the TUI's Backend on this computer: the code the commands
// run, with what they print on stderr kept as notes for Activity.
type tuiBackend struct {
	env   Env
	notes *notes
}

func newTUIBackend(env Env) *tuiBackend {
	n := &notes{}
	env.Stderr = n
	return &tuiBackend{env: env, notes: n}
}

// notes collects what kith prints on stderr while the TUI draws. The sync
// runs beside the screen, so writes may come from two goroutines.
type notes struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (n *notes) Write(p []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.buf.Write(p)
}

// drain returns the lines written since the last drain, without kith's
// "kith: " prefix.
func (b *tuiBackend) drain() []string {
	b.notes.mu.Lock()
	defer b.notes.mu.Unlock()
	var out []string
	for _, l := range strings.Split(b.notes.buf.String(), "\n") {
		if l = strings.TrimPrefix(strings.TrimSpace(l), "kith: "); l != "" {
			out = append(out, l)
		}
	}
	b.notes.buf.Reset()
	return out
}

func (b *tuiBackend) Load() (tui.World, error) {
	dir, err := b.env.dataDir()
	if err != nil {
		return tui.World{}, err
	}
	s, err := b.env.openStore(dir)
	if err != nil {
		return tui.World{}, err
	}
	known, err := knownProjects(s)
	if err != nil || len(known) == 0 {
		return tui.World{}, err
	}
	m, _, err := machine.Load(dir, b.env.Keyring)
	if err != nil {
		return tui.World{}, err
	}
	setups := b.setups()
	addrs, err := b.addresses()
	if err != nil {
		return tui.World{}, err
	}
	var w tui.World
	if _, off := b.env.updateCheckOff(); !off {
		if state, err := b.env.stateDir(); err == nil && b.env.call != nil {
			w.Update, _ = update.Read(filepath.Join(state, updateNoticeFile)).Available(b.env.call.info.Version)
		}
	}
	if cur, err := selectProject(b.env, "", newSetupFile(b.env)); err == nil {
		w.Current = hex.EncodeToString(cur.ID[:])
	}
	b.drain() // selectProject's warnings are the setups' again.
	for _, st := range known {
		active, err := b.env.activeConfig(st.ID)
		if err != nil {
			return tui.World{}, err
		}
		p := tui.Project{ID: hex.EncodeToString(st.ID[:]), Slug: st.Slug, Archived: st.Archived()}
		if f, ok := setups[st.Slug]; ok {
			p.Setup = f.rel
			for _, name := range f.s.Names() {
				c := f.s.Commands[name]
				p.Commands = append(p.Commands, tui.Command{
					Name: name, Run: c.Run, Description: c.Description, Environments: c.Environments,
				})
			}
		}
		for _, c := range orderedConfigs(st) {
			tc := tui.Config{
				ID: hex.EncodeToString(c.ID[:]), Name: c.Name,
				Active:   c.Name == active,
				Archived: c.Archived() || st.Archived(),
				Readable: st.CanRead(c.ID, m.SigningKey),
			}
			if root, ok := st.Config(c.Root); ok && c.IsBranch() {
				tc.Root = root.Name
				tc.Archived = tc.Archived || root.Archived()
			}
			// The log of a Config is synced only with Machines that hold
			// it too.
			for _, a := range addrs {
				if !a.Machine.Equal(m.SigningKey) && st.CanRead(c.ID, a.Machine) && a.Seen.After(tc.LastSync) {
					tc.LastSync = a.Seen
				}
			}
			p.Configs = append(p.Configs, tc)
		}
		for _, mc := range st.Machines {
			tm := tui.Machine{Name: mc.Name, Fingerprint: fingerprint(mc.Key)[:16], Self: mc.Key.Equal(m.SigningKey)}
			for _, c := range orderedConfigs(st) {
				if st.HasGrant(c.ID, mc.Key) {
					tm.Grants = append(tm.Grants, c.Name)
				}
			}
			p.Machines = append(p.Machines, tm)
		}
		w.Projects = append(w.Projects, p)
	}
	return w, nil
}

// orderedConfigs lists the Configs of st as the TUI does: each root Config
// by name, followed by its Branch configs by name.
func orderedConfigs(st *project.State) []project.Config {
	byName := func(a, b project.Config) int { return strings.Compare(a.Name, b.Name) }
	var roots []project.Config
	for _, c := range st.Configs {
		if !c.IsBranch() {
			roots = append(roots, c)
		}
	}
	slices.SortFunc(roots, byName)
	var out []project.Config
	for _, r := range roots {
		out = append(out, r)
		var branches []project.Config
		for _, c := range st.Configs {
			if c.IsBranch() && c.Root == r.ID {
				branches = append(branches, c)
			}
		}
		slices.SortFunc(branches, byName)
		out = append(out, branches...)
	}
	return out
}

// setupOf is a kith.yaml and its path relative to where the TUI looks.
type setupOf struct {
	s   *setup.Setup
	rel string
}

// setups are the kith.yaml files under the git root by the Project they
// name: the nearest one for its Project, else the first found.
func (b *tuiBackend) setups() map[string]setupOf {
	root := setupRoot(b.env.Dir)
	out := map[string]setupOf{}
	add := func(s *setup.Setup) {
		if _, ok := out[s.Project]; ok || s.Project == "" {
			return
		}
		rel, err := filepath.Rel(root, s.Path)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = s.Path
		}
		out[s.Project] = setupOf{s: s, rel: filepath.ToSlash(rel)}
	}
	if s, err := setup.Find(b.env.Dir); err == nil {
		add(s)
	}
	paths, _ := setup.Scan(b.env.Dir)
	for _, p := range paths {
		if s, err := setup.Read(p); err == nil {
			add(s)
		}
	}
	return out
}

func (b *tuiBackend) addresses() ([]replicate.Address, error) {
	state, err := b.env.stateDir()
	if err != nil {
		return nil, err
	}
	return replicate.OpenBook(filepath.Join(state, addressBookFile)).Addresses()
}

// find returns the workspace of ref's Project and its Config.
func (b *tuiBackend) find(ref tui.ConfigRef) (*workspace, project.Config, error) {
	dir, err := b.env.dataDir()
	if err != nil {
		return nil, project.Config{}, err
	}
	s, err := b.env.openStore(dir)
	if err != nil {
		return nil, project.Config{}, err
	}
	known, err := knownProjects(s)
	if err != nil {
		return nil, project.Config{}, err
	}
	for _, st := range known {
		if hex.EncodeToString(st.ID[:]) != ref.Project {
			continue
		}
		w, err := openWorkspace(b.env, st.Slug)
		if err != nil {
			return nil, project.Config{}, err
		}
		for _, c := range w.proj.Configs {
			if hex.EncodeToString(c.ID[:]) == ref.Config {
				return w, c, nil
			}
		}
	}
	return nil, project.Config{}, errors.New("this config is gone from this machine")
}

func (b *tuiBackend) Secrets(ref tui.ConfigRef) (tui.Secrets, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return tui.Secrets{}, err
	}
	view, err := w.view(w.proj, cfg)
	if err != nil {
		return tui.Secrets{}, err
	}
	var out tui.Secrets
	for k, v := range view.values {
		out.Keys = append(out.Keys, tui.Secret{Key: k, Value: v.raw, Inherited: v.from, Override: v.override})
	}
	slices.SortFunc(out.Keys, func(a, b tui.Secret) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

func (b *tuiBackend) Write(ref tui.ConfigRef, edits ...tui.Edit) ([]string, error) {
	w, cfg, err := b.find(ref)
	if err != nil {
		return b.drain(), err
	}
	var ops []config.Op
	for _, e := range edits {
		if e.Unset {
			ops = append(ops, config.Unset{Key: e.Key})
			continue
		}
		if err := config.ValidateKey(e.Key); err != nil {
			return b.drain(), err
		}
		ops = append(ops, config.Set{Key: e.Key, Value: e.Value})
	}
	flags := secretsFlags{project: w.proj.Slug, config: cfg.Name}
	if _, err := writeSecrets(b.env, flags, ops...); err != nil {
		return b.drain(), err
	}
	// Each write goes out at once, not when the TUI closes.
	if b.env.call != nil && b.env.call.wrote.Swap(false) {
		b.env.nudge()
	}
	return b.drain(), nil
}

func (b *tuiBackend) Use(ref tui.ConfigRef) ([]string, error) {
	w, cfg, err := b.find(ref)
	if err == nil {
		err = useConfig(w, cfg)
	}
	return b.drain(), err
}

func (b *tuiBackend) Sync(ctx context.Context) ([]string, error) {
	var info BuildInfo
	if b.env.call != nil {
		info = b.env.call.info
	}
	node, err := newNode(info, b.env, b.env.transportOrTailnet(), 0)
	if err != nil {
		return nil, err
	}
	node.Logf = nil
	results, err := node.SyncAll(ctx)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, errors.New("no address known for any Machine yet; run `kith sync --addr <host>` once")
	}
	var lines []string
	for _, r := range results {
		lines = append(lines, describeResult(r))
	}
	return lines, nil
}

var _ tui.Backend = (*tuiBackend)(nil)
