package cli

import (
	"crypto/ed25519"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/resolve"
)

// History is shown newest first, like `git log`: the reverse of replay
// order, which is causal with concurrent Changes by HLC then author key
// (PRD 13.2). Timelines of two logs (a Branch config and its root, a Config
// and its Project) are interleaved by HLC for display only.

// minShort is the fewest hex digits of a short hash (PRD 13.2).
const minShort = 7

// shortener abbreviates hashes to the fewest hex digits, at least
// minShort, that tell apart every hash it was made with.
type shortener int

func newShortener(hashes []change.Hash) shortener {
	n := minShort
	for n < 2*len(change.Hash{}) && !distinct(hashes, n) {
		n++
	}
	return shortener(n)
}

// distinct reports whether the first n hex digits tell hashes apart.
func distinct(hashes []change.Hash, n int) bool {
	seen := make(map[string]change.Hash, len(hashes))
	for _, h := range hashes {
		p := h.String()[:n]
		if o, ok := seen[p]; ok && o != h {
			return false
		}
		seen[p] = h
	}
	return true
}

func (s shortener) of(h change.Hash) string { return h.String()[:s] }

// authorOf is the Machine that signed a Change, as history names it.
type authorOf struct {
	Machine     string `json:"machine,omitempty"`
	Member      string `json:"member,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

func author(st *project.State, key ed25519.PublicKey) authorOf {
	a := authorOf{Fingerprint: fingerprint(key)}
	if m, ok := st.Machine(key); ok {
		a.Machine = m.Name
		a.Member = memberLabel(st, m.Member)
	}
	return a
}

// label is "machine (member)", or a short fingerprint when the Project no
// longer lists the Machine.
func (a authorOf) label() string {
	if a.Machine == "" {
		return a.Fingerprint[:12]
	}
	return a.Machine + " (" + a.Member + ")"
}

// eventJSON is one row of `secrets history --json`; stable for kith 1.x.
// Value is present only with --reveal, and only for a value that was set.
type eventJSON struct {
	Change string `json:"change"`
	Short  string `json:"short"`
	Time   string `json:"time"`
	authorOf
	Op    string  `json:"op"`
	Value *string `json:"value,omitempty"`
	Unset bool    `json:"unset,omitempty"`
	// Source is the Config whose log holds the Change.
	Source   string `json:"source"`
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Conflict bool   `json:"conflict"`
	Rotation bool   `json:"rotation,omitempty"`
	// Target names, for a rollback, the Changes whose values it restores;
	// for a reapply, the rejected Change it writes again.
	Target []string `json:"target,omitempty"`

	clock       hlc.Clock
	targetShort []string
}

// historyJSON is the output of `secrets history --json`.
type historyJSON struct {
	Config string `json:"config"`
	Key    string `json:"key"`
	// References are the keys the value in use refers to, as
	// project.config.KEY.
	References []string    `json:"references"`
	Events     []eventJSON `json:"events"`
}

// interleave merges two timelines, each newest first, newest first by key;
// ties keep a's row first. Each keeps its own order.
func interleave[T any](a, b []T, key func(T) hlc.Clock) []T {
	out := make([]T, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if key(b[0]).Compare(key(a[0])) > 0 {
			out, b = append(out, b[0]), b[1:]
		} else {
			out, a = append(out, a[0]), a[1:]
		}
	}
	return append(append(out, a...), b...)
}

func newSecretsHistoryCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var reveal, asJSON bool
	cmd := &cobra.Command{
		Use:   "history <KEY>",
		Short: "Show the timeline of a key",
		Long: "Show every change to a key, newest first: who wrote it and when, and what it\n" +
			"did (set, unset, resolve, rollback, reapply, flag, unflag). Values are\n" +
			"masked unless --reveal.\n" +
			"Changes that wrote the key concurrently with another value are marked\n" +
			"conflict. On a Branch config the timeline also holds its root's changes,\n" +
			"marked ↳ <root>.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := config.ValidateKey(key); err != nil {
				return err
			}
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			out, _, err := w.keyHistory(cfg, key, reveal)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			return writeHistory(cmd.OutOrStdout(), env.Stderr, out, cfg.IsBranch())
		},
	}
	flags.addRead(cmd)
	cmd.Flags().BoolVar(&reveal, "reveal", false, "show values")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

// keyHistory returns the timeline of key in cfg, newest first, with the
// keys each Change in it touched.
func (w *workspace) keyHistory(cfg project.Config, key string, reveal bool) (historyJSON, map[change.Hash][]keyOpJSON, error) {
	st, err := w.readConfig(cfg)
	if err != nil {
		return historyJSON{}, nil, err
	}
	hashes := changeHashes(st.Log)
	touched := changeKeys(st)
	events := w.events(st, cfg, key, reveal, false)
	if cfg.IsBranch() {
		root, ok := w.proj.Config(cfg.Root)
		if !ok {
			return historyJSON{}, nil, fmt.Errorf("config %q: its root is missing", cfg.Name)
		}
		rst, err := w.readConfig(root)
		if err != nil {
			return historyJSON{}, nil, err
		}
		hashes = append(hashes, changeHashes(rst.Log)...)
		maps.Copy(touched, changeKeys(rst))
		events = interleave(events, w.events(rst, root, key, reveal, true), func(e eventJSON) hlc.Clock { return e.clock })
	}
	if len(events) == 0 {
		return historyJSON{}, nil, fmt.Errorf("key %s has no history in config %q", key, cfg.Name)
	}
	short := newShortener(hashes)
	for i := range events {
		h, _ := change.ParseHash(events[i].Change)
		events[i].Short = short.of(h)
		for _, t := range events[i].Target {
			th, _ := change.ParseHash(t)
			events[i].targetShort = append(events[i].targetShort, short.of(th))
		}
	}
	out := historyJSON{Config: cfg.Name, Key: key, References: []string{}, Events: events}
	if view, err := w.view(w.proj, cfg); err == nil {
		if v, ok := view.values[key]; ok {
			for _, r := range resolve.Refs(v.raw, resolve.Ref{Project: w.proj.Slug, Config: cfg.Name, Key: key}) {
				out.References = append(out.References, r.String())
			}
		}
	}
	return out, touched, nil
}

// changeKeys returns the keys each value Change of st touched, and how.
func changeKeys(st *config.State) map[change.Hash][]keyOpJSON {
	out := map[change.Hash][]keyOpJSON{}
	for _, ev := range st.Events() {
		if !ev.Rotation {
			h := ev.Entry.Change.Hash()
			out[h] = append(out[h], keyOpJSON{Op: string(ev.Action), Key: ev.Key})
		}
	}
	return out
}

func changeHashes(log []config.Entry) []change.Hash {
	out := make([]change.Hash, 0, len(log))
	for _, e := range log {
		out = append(out, e.Change.Hash())
	}
	return out
}

// events returns what st, the log of cfg, did to key, newest first.
func (w *workspace) events(st *config.State, cfg project.Config, key string, reveal, inherited bool) []eventJSON {
	source := cfg.Name
	if inherited {
		source = "↳ " + cfg.Name
	}
	var out []eventJSON
	for _, ev := range st.History(key) {
		e := ev.Entry
		j := eventJSON{
			Change: e.Change.Hash().String(), Time: e.Clock.Time().Format(time.RFC3339Nano),
			authorOf: author(w.proj, e.Change.Header().Author),
			Op:       string(ev.Action), Unset: ev.Unset, Source: source,
			Status: e.Status.String(), Reason: e.Reason, Conflict: ev.Conflict, Rotation: ev.Rotation,
			clock: e.Clock,
		}
		for _, h := range ev.Source {
			j.Target = append(j.Target, h.String())
		}
		if reveal && writes(ev.Action) && !ev.Unset {
			v := ev.Value
			j.Value = &v
		}
		out = append(out, j)
	}
	slices.Reverse(out)
	return out
}

// writes reports whether an action gives a key a value or unsets it.
func writes(a config.Action) bool {
	switch a {
	case config.ActionSet, config.ActionUnset, config.ActionResolve, config.ActionRollback, config.ActionReapply:
		return true
	}
	return false
}

// notes are the marks of e past its op: what a rollback or reapply
// restored, conflict, key rotation.
func (e eventJSON) notes() []string {
	var notes []string
	switch e.Op {
	case string(config.ActionRollback):
		notes = append(notes, "rolled back to "+strings.Join(e.targetShort, ", "))
	case string(config.ActionReapply):
		notes = append(notes, "reapplied "+strings.Join(e.targetShort, ", "))
	}
	if e.Conflict {
		notes = append(notes, "conflict")
	}
	if e.Rotation {
		notes = append(notes, "key rotation")
	}
	return notes
}

func writeHistory(stdout, stderr io.Writer, h historyJSON, branch bool) error {
	if len(h.References) > 0 {
		fmt.Fprintf(stderr, "kith: note: the value of %s is a reference to %s; see `kith secrets history` there\n",
			h.Key, strings.Join(h.References, ", "))
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	if branch {
		fmt.Fprintln(tw, "HASH\tTIME\tMACHINE\tSOURCE\tOP\tVALUE\tNOTE")
	} else {
		fmt.Fprintln(tw, "HASH\tTIME\tMACHINE\tOP\tVALUE\tNOTE")
	}
	for _, e := range h.Events {
		value := ""
		switch {
		case e.Unset:
			value = "(unset)"
		case e.Value != nil:
			value = oneLine(*e.Value)
		case writes(config.Action(e.Op)):
			value = masked
		}
		notes := e.notes()
		if e.Status != config.Valid.String() {
			notes = append(notes, e.Status)
		}
		cols := []string{e.Short, localTime(e.Time), e.label()}
		if branch {
			cols = append(cols, e.Source)
		}
		cols = append(cols, e.Op, orDash(value), strings.Join(notes, ", "))
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
	}
	return tw.Flush()
}

// configLogJSON is one Change in `configs log --json`; stable for kith 1.x.
// Log is "config" for a Change of the Config's log, "project" for a
// milestone of the Project's log about it. Kind is "value", "key" (data
// keys wrapped to Machines), "rotation" (a key Change starting an epoch) or
// "project"; empty for a Change this kith cannot read.
type configLogJSON struct {
	Hash    string   `json:"hash"`
	Short   string   `json:"short"`
	Parents []string `json:"parents"`
	Time    string   `json:"time,omitempty"`
	Author  authorOf `json:"author"`
	Log     string   `json:"log"`
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Format  uint16   `json:"format"`
	Kind    string   `json:"kind"`
	// Epoch is the epoch a rotation starts, or a value Change is
	// encrypted under.
	Epoch uint32 `json:"epoch,omitempty"`
	// Keys are the keys a value Change touched; never their values.
	Keys []keyOpJSON `json:"keys,omitempty"`
	// Wrapped are the Machines a key Change wraps data keys to.
	Wrapped []string `json:"wrapped,omitempty"`
	// Ops are the ops of a Project milestone about the Config.
	Ops []opJSON `json:"ops,omitempty"`

	clock hlc.Clock
	text  string
}

type keyOpJSON struct {
	Op  string `json:"op"`
	Key string `json:"key"`
}

func newConfigsLogCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "log [config]",
		Short: "List the Changes of a Config's log, newest first",
		Long: "List the Changes of a Config's log, newest first, like `git log`: who wrote\n" +
			"each and when, and the names of the keys it touched, never their values.\n" +
			"Milestones from the Project's log about the Config (created, Grants and\n" +
			"revocations, archive) are interleaved, marked project:.",
		Args: maximumArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if flags.config != "" && flags.config != args[0] {
					return fmt.Errorf("config given twice: %q and -c %q", args[0], flags.config)
				}
				flags.config = args[0]
			}
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			out, err := w.fullLog(cfg)
			if err != nil {
				return err
			}
			if asJSON {
				if out == nil {
					out = []configLogJSON{}
				}
				return writeJSON(cmd.OutOrStdout(), out)
			}
			dim := isTerminal(cmd.OutOrStdout())
			for _, e := range out {
				line := fmt.Sprintf("%s  %s  %s  %s", e.Short, orDash(localTime(e.Time)), e.Author.label(), e.text)
				if e.Status != config.Valid.String() && e.Status != config.Unreadable.String() {
					line += "  " + e.Status
				}
				faint := e.Log == "project" || e.Status == config.Rejected.String()
				if dim && faint {
					line = "\x1b[2m" + line + "\x1b[0m"
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
					return err
				}
			}
			return nil
		},
	}
	flags.addRead(cmd)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

// fullLog returns the Changes of cfg's log and the Project's milestones
// about it, newest first.
func (w *workspace) fullLog(cfg project.Config) ([]configLogJSON, error) {
	st, err := w.readConfig(cfg)
	if err != nil {
		return nil, err
	}
	hashes := changeHashes(st.Log)
	for _, e := range w.proj.Log {
		hashes = append(hashes, e.Change.Hash())
	}
	short := newShortener(hashes)
	out := interleave(w.configLog(st), w.milestones(cfg), func(e configLogJSON) hlc.Clock { return e.clock })
	for i := range out {
		h, _ := change.ParseHash(out[i].Hash)
		out[i].Short = short.of(h)
	}
	return out, nil
}

// configLog returns the Changes of st's log, newest first.
func (w *workspace) configLog(st *config.State) []configLogJSON {
	byChange := changeKeys(st)
	out := make([]configLogJSON, 0, len(st.Log))
	// A Change this kith cannot read has no clock; for interleaving it
	// stands at its newest parent's, which it is causally after.
	clocks := map[change.Hash]hlc.Clock{}
	for _, e := range st.Log {
		h := e.Change.Header()
		j := configLogJSON{
			Hash: e.Change.Hash().String(), Parents: []string{}, Time: e.Clock.Time().Format(time.RFC3339Nano),
			Author: author(w.proj, h.Author), Log: "config", Status: e.Status.String(), Reason: e.Reason,
			Format: h.Format, clock: e.Clock,
		}
		for _, p := range h.Parents {
			j.Parents = append(j.Parents, p.String())
			if e.Clock == (hlc.Clock{}) && clocks[p].Compare(j.clock) > 0 {
				j.clock = clocks[p]
			}
		}
		clocks[e.Change.Hash()] = j.clock
		if e.Clock == (hlc.Clock{}) {
			j.Time = ""
		}
		switch {
		case e.Status == config.Unreadable && !e.Change.Readable():
			j.text = fmt.Sprintf("unreadable (format %d)", h.Format)
		case h.Epoch == 0:
			var names []string
			for _, k := range e.Recipients() {
				names = append(names, machineLabel(w.proj, k))
			}
			j.Kind, j.Wrapped = "key", names
			j.text = "wrap the data key to " + strings.Join(names, ", ")
			if epoch, ok := e.Rotation(); ok {
				j.Kind, j.Epoch = "rotation", epoch
				j.text = fmt.Sprintf("rotate the data key to epoch %d for %s", epoch, strings.Join(names, ", "))
			} else if len(h.Parents) == 0 {
				j.text = "first data key for " + strings.Join(names, ", ")
			}
		default:
			j.Kind, j.Epoch = "value", h.Epoch
			j.Keys = byChange[e.Change.Hash()]
			j.text = describeKeys(j.Keys)
			if len(j.Keys) == 0 {
				j.text = "(contents not readable)"
			}
		}
		out = append(out, j)
	}
	slices.Reverse(out)
	return out
}

// describeKeys groups key names by op, in order of first appearance: "set
// A, B; unset C".
func describeKeys(keys []keyOpJSON) string {
	var order []string
	byOp := map[string][]string{}
	for _, k := range keys {
		if byOp[k.Op] == nil {
			order = append(order, k.Op)
		}
		byOp[k.Op] = append(byOp[k.Op], k.Key)
	}
	var parts []string
	for _, op := range order {
		parts = append(parts, op+" "+strings.Join(byOp[op], ", "))
	}
	return strings.Join(parts, "; ")
}

// milestones returns the Changes of the Project's log about cfg, newest
// first: its creation, Grants and revocations on it, and archiving it, its
// root or the Project. Each keeps only those ops.
func (w *workspace) milestones(cfg project.Config) []configLogJSON {
	var out []configLogJSON
	for _, e := range w.proj.Log {
		var ops []project.Op
		for _, op := range e.Ops {
			if about(cfg, op) {
				ops = append(ops, op)
			}
		}
		if len(ops) == 0 {
			continue
		}
		h := e.Change.Header()
		j := configLogJSON{
			Hash: e.Change.Hash().String(), Parents: []string{}, Time: e.Clock.Time().Format(time.RFC3339Nano),
			Author: author(w.proj, h.Author), Log: "project", Status: e.Status.String(), Reason: e.Reason,
			Format: h.Format, Kind: "project", clock: e.Clock,
		}
		for _, p := range h.Parents {
			j.Parents = append(j.Parents, p.String())
		}
		var texts []string
		for _, op := range ops {
			j.Ops = append(j.Ops, opToJSON(w.proj, op))
			texts = append(texts, describeOp(w.proj, op))
		}
		j.text = "project: " + strings.Join(texts, "; ")
		out = append(out, j)
	}
	slices.Reverse(out)
	return out
}

// about reports whether op of the Project's log is a milestone of cfg.
func about(cfg project.Config, op project.Op) bool {
	switch op := op.(type) {
	case project.CreateEnvironment:
		return op.Config == cfg.ID
	case project.CreateBranch:
		return op.Config == cfg.ID
	case project.AddGrant:
		return op.Config == cfg.ID
	case project.RevokeGrant:
		return op.Config == cfg.ID
	case project.ArchiveConfig:
		return op.Config == cfg.ID || op.Config == cfg.Root
	case project.UnarchiveConfig:
		return op.Config == cfg.ID || op.Config == cfg.Root
	case project.ArchiveProject, project.UnarchiveProject:
		return true
	}
	return false
}
