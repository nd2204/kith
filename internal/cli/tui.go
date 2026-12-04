package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/ipc"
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
	// With no Project yet, the TUI opens on joining one (PRD 15.6).
	if _, err := b.Load(); err != nil {
		return err
	}
	opts := []tea.ProgramOption{tea.WithInput(env.Stdin), tea.WithOutput(env.Stdout)}
	if !isTerminal(env.Stdout) {
		// No terminal to ask for its size: draw at a common one.
		opts = append(opts, tea.WithWindowSize(120, 36))
	}
	if ctx := env.Context; ctx != nil {
		opts = append(opts, tea.WithContext(ctx))
	}
	err := tui.Run(b, opts...)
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
	// requires are the keys each Project's kith.yaml requires, by slug, as
	// of the last Load.
	requires map[string][]string
	// join is the join under way from this computer.
	join tuiJoin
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
	m, keys, err := machine.Load(dir, b.env.Keyring)
	if err != nil {
		return tui.World{}, err
	}
	setups := b.setups()
	b.requires = map[string][]string{}
	for slug, f := range setups {
		b.requires[slug] = f.s.Requires
	}
	agent := b.env.agentDown()
	addrs, err := b.addresses()
	if err != nil {
		return tui.World{}, err
	}
	peers, err := b.env.readPeers()
	if err != nil {
		return tui.World{}, err
	}
	var joins []ipc.JoinRequest
	if agent == nil {
		if c, err := b.env.agentClient(); err == nil {
			ctx, stop := b.env.agentContext()
			joins, _ = c.JoinRequests(ctx)
			stop()
		}
	}
	version := ""
	if b.env.call != nil {
		version = b.env.call.info.Version
	}
	w := tui.World{AgentDown: agent != nil}
	ledger, err := b.env.invites()
	if err != nil {
		return tui.World{}, err
	}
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
		p := tui.Project{
			ID: hex.EncodeToString(st.ID[:]), Slug: st.Slug, Archived: st.Archived(),
			Warnings: projectWarnings(st, agent),
		}
		if p.Invites.Count, p.Invites.Until, err = ledger.Live(st.ID, b.env.Now()); err != nil {
			return tui.World{}, err
		}
		ws := &workspace{env: b.env, store: s, machine: m, keys: keys, proj: st, setup: newSetupFile(b.env)}
		p.RunConfig = runConfigName(*ws, setups)
		if f, ok := setups[st.Slug]; ok {
			p.Setup = f.rel
			for _, name := range f.s.Names() {
				c := f.s.Commands[name]
				p.Commands = append(p.Commands, tui.Command{
					Name: name, Run: c.Run, Description: c.Description, Environments: c.Environments,
				})
			}
		}
		// exposed are, by Config, the Machines its data key still has to
		// rotate away from.
		exposed := map[string][]project.Machine{}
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
			if tc.Readable && !tc.Archived {
				if cs, err := ws.readConfig(c); err == nil {
					tc.Conflicts = len(cs.Conflicts())
					tc.Rejected = len(cs.RejectedFromRevoked())
					exposed[c.Name] = cs.Exposed(st, c)
					tc.RotationPending = len(exposed[c.Name]) > 0
					tc.Received = received(st, cs, m.SigningKey)
				}
			}
			p.Configs = append(p.Configs, tc)
		}
		for _, mc := range st.Machines {
			p.Machines = append(p.Machines, tuiMachine(st, mc, m.SigningKey, peers, version, exposed))
		}
		for _, mb := range st.Members {
			p.Members = append(p.Members, tui.Member{Name: mb.Name, Admin: mb.Admin})
		}
		for _, j := range joins {
			key, err := j.Key()
			if err != nil || !j.For(st.ID) {
				continue
			}
			p.Joins = append(p.Joins, tui.JoinRequest{
				Name: j.Name, Fingerprint: fingerprint(key), WhoIs: j.WhoIs, Addr: j.Addr, Version: j.Version, Filed: j.Filed,
			})
		}
		w.Projects = append(w.Projects, p)
	}
	return w, nil
}

// received counts the Changes of cs's own log by the Machine of st that
// wrote them, leaving out self's.
func received(st *project.State, cs *config.State, self ed25519.PublicKey) map[string]int {
	out := map[string]int{}
	for _, e := range cs.Log {
		author := e.Change.Header().Author
		if author.Equal(self) {
			continue
		}
		name, ok := st.MachineName(author)
		if !ok {
			name = fingerprint(author)[:12]
		}
		out[name]++
	}
	return out
}

// runConfigName is the Config `kith run` would use for the Project of w,
// with the kith.yaml naming it among setups: "" when it cannot tell.
func runConfigName(w workspace, setups map[string]setupOf) string {
	w.env.Stderr = io.Discard // the warnings are run's to give
	w.setup = &setupFile{env: w.env, loaded: true}
	if f, ok := setups[w.proj.Slug]; ok {
		w.setup.s = f.s
	}
	cfg, err := w.selectConfig("")
	if err != nil {
		return ""
	}
	return cfg.Name
}

// tuiMachine is mc of st as the TUI shows it, seen from the Machine with
// key self running this kith version: how it stands from peers, and
// exposed, by Config, the Machines its key still has to rotate away from.
func tuiMachine(st *project.State, mc project.Machine, self ed25519.PublicKey, peers peerBook, version string, exposed map[string][]project.Machine) tui.Machine {
	tm := tui.Machine{Name: mc.Name, Fingerprint: fingerprint(mc.Key), Self: mc.Key.Equal(self), Admin: st.IsAdmin(mc.Key), Behind: -1}
	if i := slices.IndexFunc(st.Members, func(mem project.Member) bool { return mem.ID == mc.Member }); i >= 0 {
		tm.Member = st.Members[i].Name
	}
	revoked := false
	for _, c := range orderedConfigs(st) {
		if st.HasGrant(c.ID, mc.Key) {
			tm.Grants = append(tm.Grants, c.Name)
		}
		revoked = revoked || c.WasRevoked(mc.Key)
		if slices.ContainsFunc(exposed[c.Name], func(x project.Machine) bool { return x.Key.Equal(mc.Key) }) {
			tm.Rotate = append(tm.Rotate, c.Name)
		}
	}
	tm.Revoked = revoked && len(tm.Grants) == 0
	if tm.Self {
		tm.Online, tm.Version = true, version
		return tm
	}
	ps := peers.status(mc.Key, st.ID)
	tm.Online, tm.Seen, tm.Behind, tm.Version, tm.Addr = ps.online, ps.seen, ps.behind, ps.version, ps.addr
	tm.Old = update.Newer(version, ps.version)
	return tm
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
	w, err := b.findProject(ref.Project)
	if err != nil {
		return nil, project.Config{}, err
	}
	for _, c := range w.proj.Configs {
		if hex.EncodeToString(c.ID[:]) == ref.Config {
			return w, c, nil
		}
	}
	return nil, project.Config{}, errors.New("this config is gone from this machine")
}

// findProject returns the workspace of the Project with id, in hex.
func (b *tuiBackend) findProject(id string) (*workspace, error) {
	dir, err := b.env.dataDir()
	if err != nil {
		return nil, err
	}
	s, err := b.env.openStore(dir)
	if err != nil {
		return nil, err
	}
	known, err := knownProjects(s)
	if err != nil {
		return nil, err
	}
	for _, st := range known {
		if hex.EncodeToString(st.ID[:]) == id {
			return openWorkspace(b.env, st.Slug)
		}
	}
	return nil, errors.New("this project is gone from this machine")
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
	out := tui.Secrets{Frozen: view.frozen}
	for k, v := range view.values {
		_, conflict := view.conflicts[k]
		out.Keys = append(out.Keys, tui.Secret{
			Key: k, Value: v.raw, Inherited: v.from, Override: v.override,
			Conflict: conflict, Rotate: view.flagged[k],
		})
	}
	slices.SortFunc(out.Keys, func(a, b tui.Secret) int { return strings.Compare(a.Key, b.Key) })
	byLog := map[string]int{}
	for i, e := range view.rejected {
		in := cfg
		if i < view.rootRejected {
			in, _ = w.proj.Config(cfg.Root)
		}
		name, ok := w.proj.MachineName(e.Change.Header().Author)
		if !ok {
			name = fingerprint(e.Change.Header().Author)[:16]
		}
		at := in.Name + "\x00" + name
		if i, ok := byLog[at]; ok {
			out.Rejected[i].Count++
			continue
		}
		byLog[at] = len(out.Rejected)
		out.Rejected = append(out.Rejected, tui.Rejected{
			Machine: name, Count: 1, In: tui.ConfigRef{Project: ref.Project, Config: hex.EncodeToString(in.ID[:])},
		})
	}
	for _, k := range b.requires[w.proj.Slug] {
		if _, ok := view.values[k]; !ok {
			out.Missing = append(out.Missing, k)
		}
	}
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
	b.wrote()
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
	node, err := newNode(b.buildInfo(), b.env, b.env.transportOrTailnet(), 0)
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

// wrote nudges the Agent after a write from the TUI: each goes out at
// once, not when the TUI closes.
func (b *tuiBackend) wrote() {
	if b.env.call != nil && b.env.call.wrote.Swap(false) {
		b.env.nudge()
	}
}

func (b *tuiBackend) Conflict(ref tui.ConfigRef, key string) (tui.Conflict, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return tui.Conflict{}, err
	}
	view, err := w.view(w.proj, cfg)
	if err != nil {
		return tui.Conflict{}, err
	}
	kc, ok := view.conflicts[key]
	if !ok {
		return tui.Conflict{}, fmt.Errorf("no conflict on %s in config %q", key, cfg.Name)
	}
	out := tui.Conflict{Key: key, In: tui.ConfigRef{Project: ref.Project, Config: hex.EncodeToString(kc.in.ID[:])}, InName: kc.in.Name}
	for _, v := range kc.Values {
		out.Values = append(out.Values, tui.Contender{Value: v.Value, Unset: v.Unset, Machine: w.machineName(v), Time: v.Clock.Time()})
	}
	return out, nil
}

func (b *tuiBackend) Resolve(ref tui.ConfigRef, e tui.Edit) ([]string, error) {
	w, cfg, err := b.find(ref)
	if err != nil {
		return b.drain(), err
	}
	err = w.resolve(cfg, e.Key, func(config.Conflict) (config.Op, error) {
		if e.Unset {
			return config.Unset{Key: e.Key}, nil
		}
		return config.Set{Key: e.Key, Value: e.Value}, nil
	})
	if err == nil {
		b.wrote()
	}
	return b.drain(), err
}

func (b *tuiBackend) History(ref tui.ConfigRef, key string) ([]tui.Change, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return nil, err
	}
	h, touched, err := w.keyHistory(cfg, key, true)
	if err != nil {
		return nil, err
	}
	root, _ := w.proj.Config(cfg.Root)
	var out []tui.Change
	for _, e := range h.Events {
		in := cfg
		if e.Source != cfg.Name {
			in = root
		}
		c := tui.Change{
			Hash: e.Change, Short: e.Short, In: tui.ConfigRef{Project: ref.Project, Config: hex.EncodeToString(in.ID[:])},
			Time: parsedTime(e.Time), Machine: e.label(), Op: e.Op, Unset: e.Unset,
			Writes: writes(config.Action(e.Op)), Status: e.Status, Notes: e.notes(),
		}
		if e.Source != cfg.Name {
			c.Source = e.Source
		}
		if e.Value != nil {
			c.Value = *e.Value
		}
		if hash, err := change.ParseHash(e.Change); err == nil {
			c.Keys = tuiKeys(touched[hash])
		}
		out = append(out, c)
	}
	return out, nil
}

func (b *tuiBackend) Log(ref tui.ConfigRef) ([]tui.Change, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return nil, err
	}
	log, err := w.fullLog(cfg)
	if err != nil {
		return nil, err
	}
	var out []tui.Change
	for _, e := range log {
		out = append(out, tui.Change{
			Hash: e.Hash, Short: e.Short, In: ref, Project: e.Log == "project",
			Time: parsedTime(e.Time), Machine: e.Author.label(), Text: e.text, Status: e.Status,
			Keys: tuiKeys(e.Keys),
		})
	}
	return out, nil
}

func tuiKeys(keys []keyOpJSON) []tui.KeyOp {
	var out []tui.KeyOp
	for _, k := range keys {
		out = append(out, tui.KeyOp{Op: k.Op, Key: k.Key})
	}
	return out
}

// parsedTime reads a time history wrote; zero when there is none.
func parsedTime(rfc3339 string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, rfc3339)
	return t
}

func (b *tuiBackend) Rollback(ref tui.ConfigRef, to, key string) (tui.Plan, error) {
	return b.plan(ref, func(w *workspace, cfg project.Config, st *config.State) (pendingPlan, error) {
		if key == "" {
			return w.configRollback(cfg, st, rollbackFlags{to: to})
		}
		return w.keyRollback(cfg, st, key, rollbackFlags{to: to})
	})
}

func (b *tuiBackend) Reapply(ref tui.ConfigRef, h string) (tui.Plan, error) {
	return b.plan(ref, func(w *workspace, cfg project.Config, st *config.State) (pendingPlan, error) {
		return w.reapply(cfg, st, h)
	})
}

// plan works out a rollback or reapply of the Config ref with make, as the
// TUI shows it before writing.
func (b *tuiBackend) plan(ref tui.ConfigRef, make func(*workspace, project.Config, *config.State) (pendingPlan, error)) (tui.Plan, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return tui.Plan{}, err
	}
	st, err := w.writable(cfg)
	if err != nil {
		return tui.Plan{}, err
	}
	p, err := make(w, cfg, st)
	if err != nil {
		return tui.Plan{}, err
	}
	out := tui.Plan{
		Title: strings.TrimSuffix(p.title, ":"), Done: p.done,
		Write: func() ([]string, error) {
			if err := w.writePlan(p); err != nil {
				return b.drain(), err
			}
			b.wrote()
			return b.drain(), nil
		},
	}
	root := w.rootName(cfg)
	for _, r := range p.plan.Restores {
		tr := tui.Restore{
			Key: r.Key, From: r.From, To: r.To, FromUnset: r.FromUnset, ToUnset: r.ToUnset,
			Conflict: r.Conflict, Flagged: r.Flagged,
		}
		if r.ToUnset {
			tr.Inherit = root
		}
		out.Restores = append(out.Restores, tr)
	}
	return out, nil
}

func (b *tuiBackend) Grant(ref tui.ConfigRef, fp string) (tui.Confirm, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return tui.Confirm{}, err
	}
	if err := w.requireAdmin("grant Configs"); err != nil {
		return tui.Confirm{}, err
	}
	m, err := resolveMachine(w.proj, fp)
	if err != nil {
		return tui.Confirm{}, err
	}
	if w.proj.HasGrant(cfg.ID, m.Key) {
		return tui.Confirm{}, fmt.Errorf("%s already has a Grant on %s", m.Name, cfg.Name)
	}
	lines := []string{fmt.Sprintf("%s reads and writes %s once it syncs", m.Name, cfg.Name)}
	if root, ok := w.proj.Config(cfg.Root); ok && cfg.IsBranch() && !w.proj.CanRead(root.ID, m.Key) {
		lines = append(lines, fmt.Sprintf("and reads %s, the root it inherits keys from", root.Name))
	}
	return tui.Confirm{
		Title: fmt.Sprintf("Grant %s to %s", cfg.Name, m.Name),
		Lines: lines,
		Done:  fmt.Sprintf("Granted %s to %s", cfg.Name, m.Name),
		Write: func() ([]string, error) {
			err := w.writeGrants(io.Discard, nil, []project.Machine{m}, []project.Config{cfg})
			if err == nil {
				b.wrote()
			}
			return b.drain(), err
		},
	}, nil
}

func (b *tuiBackend) Revoke(ref tui.ConfigRef, fp string) (tui.Confirm, error) {
	defer b.drain()
	w, cfg, err := b.find(ref)
	if err != nil {
		return tui.Confirm{}, err
	}
	if err := w.requireAdmin("revoke Grants"); err != nil {
		return tui.Confirm{}, err
	}
	m, err := resolveMachine(w.proj, fp)
	if err != nil {
		return tui.Confirm{}, err
	}
	p, err := w.planRevoke([]project.Machine{m}, []project.Config{cfg}, false)
	if err != nil {
		return tui.Confirm{}, err
	}
	return tui.Confirm{
		Title: fmt.Sprintf("Revoke %s from %s", cfg.Name, m.Name),
		// The first line says "This revokes:", as the title does.
		Lines: p.lines[1:],
		Done:  fmt.Sprintf("Revoked %s from %s", cfg.Name, m.Name),
		Write: func() ([]string, error) {
			err := w.writeRevoke(io.Discard, p)
			if err == nil {
				b.wrote()
			}
			return b.drain(), err
		},
	}, nil
}

func (b *tuiBackend) Approve(id string, a tui.Approval) ([]string, error) {
	w, err := b.findProject(id)
	if err != nil {
		return b.drain(), err
	}
	c, req, key, err := w.findRequest(a.Fingerprint)
	if err != nil {
		return b.drain(), err
	}
	p, err := w.planApprove(c, req, key, approval{member: a.Member, sameAs: a.SameAs})
	if err == nil {
		err = w.writeApprove(io.Discard, p)
	}
	if err == nil {
		b.wrote()
	}
	return b.drain(), err
}

func (b *tuiBackend) Deny(id, fp string) ([]string, error) {
	w, err := b.findProject(id)
	if err != nil {
		return b.drain(), err
	}
	c, _, key, err := w.findRequest(fp)
	if err != nil {
		return b.drain(), err
	}
	ctx, stop := b.env.agentContext()
	defer stop()
	err = c.ResolveJoin(ctx, key, false)
	return b.drain(), err
}

var _ tui.Backend = (*tuiBackend)(nil)
