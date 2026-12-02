package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type historyJSON struct {
	Config     string   `json:"config"`
	Key        string   `json:"key"`
	References []string `json:"references"`
	Events     []struct {
		Change   string   `json:"change"`
		Short    string   `json:"short"`
		Time     string   `json:"time"`
		Machine  string   `json:"machine"`
		Member   string   `json:"member"`
		Op       string   `json:"op"`
		Value    *string  `json:"value"`
		Source   string   `json:"source"`
		Status   string   `json:"status"`
		Conflict bool     `json:"conflict"`
		Target   []string `json:"target"`
	} `json:"events"`
}

func history(t *testing.T, b *box, args ...string) historyJSON {
	t.Helper()
	var out historyJSON
	if err := json.Unmarshal([]byte(b.mustRun(t, "", append([]string{"secrets", "history", "--json"}, args...)...)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// ops lists the op of every event, newest first, with its value when shown.
func ops(h historyJSON) string {
	var out []string
	for _, e := range h.Events {
		s := e.Op
		if e.Value != nil {
			s += "=" + *e.Value
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestHistoryOfAKeyNewestFirstWithValuesMasked(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	b.mustRun(t, "", "secrets", "unset", "-c", "dev", "A")

	h := history(t, b, "-c", "dev", "A")
	if got := ops(h); got != "unset set set" {
		t.Errorf("history ops = %q, want unset set set, values masked", got)
	}
	for _, e := range h.Events {
		if e.Machine != "alices-macbook" || e.Member != "alice" || e.Status != "valid" || len(e.Short) != 7 ||
			!strings.HasPrefix(e.Change, e.Short) || e.Source != "dev" {
			t.Errorf("event = %+v, want alice's machine, valid, a 7-hex short hash of the change, source dev", e)
		}
	}
	if got := ops(history(t, b, "-c", "dev", "A", "--reveal")); got != "unset set=2 set=1" {
		t.Errorf("history --reveal ops = %q, want unset set=2 set=1", got)
	}

	out := b.mustRun(t, "", "secrets", "history", "-c", "dev", "A")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.Contains(lines[1], "unset") || !strings.Contains(lines[2], "********") ||
		!strings.Contains(lines[2], "alices-macbook (alice)") || strings.Contains(out, "=2") {
		t.Errorf("history =\n%s\nwant a header and three rows, newest first, values masked", out)
	}
	out = b.mustRun(t, "", "secrets", "history", "-c", "dev", "A", "--reveal")
	if lines := strings.Split(out, "\n"); len(lines) < 3 || !slices.Contains(strings.Fields(lines[2]), "2") {
		t.Errorf("history --reveal =\n%s\nwant the value 2 on the second row", out)
	}
	if code, _, stderr := b.run(t, "secrets", "history", "-c", "dev", "NOPE"); code == 0 || !strings.Contains(stderr, "NOPE") {
		t.Errorf("history of a key never written: exit %d, stderr %q; want an error naming it", code, stderr)
	}
}

func TestHistoryMarksBothBranchesOfAConflictAndItsResolve(t *testing.T) {
	_, b, _ := conflicted(t)
	b.mustRun(t, "", "secrets", "resolve", "-c", "dev", "K", "--pick", "2")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "K", "later")

	h := history(t, b, "-c", "dev", "K", "--reveal")
	if len(h.Events) != 4 {
		t.Fatalf("history = %+v, want the later set, the resolve and both conflicting sets", h.Events)
	}
	if e := h.Events[0]; e.Op != "set" || e.Conflict {
		t.Errorf("newest = %+v, want a plain set", e)
	}
	if e := h.Events[1]; e.Op != "resolve" || e.Conflict || e.Value == nil || !strings.HasPrefix(*e.Value, "from-") {
		t.Errorf("second = %+v, want the resolve keeping one of the values", e)
	}
	machines := map[string]bool{}
	for _, e := range h.Events[2:] {
		if e.Op != "set" || !e.Conflict {
			t.Errorf("event = %+v, want a set marked conflict", e)
		}
		machines[e.Machine] = true
	}
	if !machines["alpha"] || !machines["bravo"] {
		t.Errorf("conflicting sets by %v, want alpha and bravo", machines)
	}
	if out := b.mustRun(t, "", "secrets", "history", "-c", "dev", "K"); strings.Count(out, "conflict") != 2 || !strings.Contains(out, "resolve") {
		t.Errorf("history =\n%s\nwant two rows marked conflict and a resolve", out)
	}
	if h := history(t, b, "-c", "dev", "OTHER"); len(h.Events) != 1 || h.Events[0].Conflict {
		t.Errorf("OTHER history = %+v, want one set, not a conflict", h.Events)
	}
}

func TestHistoryOnABranchInterleavesItsRoot(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "A", "mine")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "root-2")
	b.mustRun(t, "", "secrets", "unset", "-c", "dev_alice", "A")

	h := history(t, b, "-c", "dev_alice", "A", "--reveal")
	var got []string
	for _, e := range h.Events {
		got = append(got, e.Source+":"+e.Op)
	}
	want := "dev_alice:unset ↳ dev:set dev_alice:set ↳ dev:set"
	if strings.Join(got, " ") != want {
		t.Errorf("branch history = %q, want %q", strings.Join(got, " "), want)
	}
	out := b.mustRun(t, "", "secrets", "history", "-c", "dev_alice", "A")
	if !strings.Contains(out, "SOURCE") || !strings.Contains(out, "↳ dev") {
		t.Errorf("branch history =\n%s\nwant a SOURCE column with ↳ dev", out)
	}
	if out := b.mustRun(t, "", "secrets", "history", "-c", "dev", "A"); strings.Contains(out, "SOURCE") || strings.Count(out, "\n") != 3 {
		t.Errorf("root history =\n%s\nwant its own two rows, no SOURCE column", out)
	}
}

func TestHistoryNotesAReference(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "URL", "http://${B}/x")
	h := history(t, b, "-c", "dev", "URL")
	if strings.Join(h.References, ",") != "vet45.dev.B" {
		t.Errorf("references = %v, want vet45.dev.B", h.References)
	}
	_, _, stderr := b.run(t, "secrets", "history", "-c", "dev", "URL")
	if !strings.Contains(stderr, "reference") || !strings.Contains(stderr, "vet45.dev.B") {
		t.Errorf("history stderr = %q, want a note that the value refers to vet45.dev.B", stderr)
	}
}

func TestHistoryShowsAChangeFromARevokedMachineAsRejected(t *testing.T) {
	a, b, _ := grantedPair(t)
	a.mustRun(t, "", "grants", "revoke", "bravo", "dev", "--yes")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "evil")
	deliver(t, b, a, "dev")

	h := history(t, a, "-c", "dev", "A", "--reveal")
	var got []string
	for _, e := range h.Events {
		s := e.Machine + ":" + e.Op + ":" + e.Status
		if e.Value != nil {
			s += "=" + *e.Value
		}
		got = append(got, s)
	}
	want := "bravo:set:rejected=evil alpha:flag:valid alpha:set:valid=1"
	if strings.Join(got, " ") != want {
		t.Errorf("history = %q, want %q", strings.Join(got, " "), want)
	}
	out := a.mustRun(t, "", "secrets", "history", "-c", "dev", "A")
	if !strings.Contains(out, "rejected") || !strings.Contains(out, "key rotation") {
		t.Errorf("history =\n%s\nwant the rejected change and the rotation's flag", out)
	}
}

type configLogJSON struct {
	Hash   string `json:"hash"`
	Short  string `json:"short"`
	Log    string `json:"log"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Epoch  uint32 `json:"epoch"`
	Format uint16 `json:"format"`
	Author struct {
		Machine string `json:"machine"`
	} `json:"author"`
	Keys []struct {
		Op  string `json:"op"`
		Key string `json:"key"`
	} `json:"keys"`
	Wrapped []string         `json:"wrapped"`
	Ops     []map[string]any `json:"ops"`
}

// summary is one entry of `configs log --json` in a word or two.
func summary(e configLogJSON) string {
	var parts []string
	switch e.Kind {
	case "value":
		for _, k := range e.Keys {
			parts = append(parts, k.Op+" "+k.Key)
		}
	case "project":
		for _, op := range e.Ops {
			parts = append(parts, op["op"].(string))
		}
	case "rotation":
		parts = append(parts, fmt.Sprintf("rotation %d to %s", e.Epoch, strings.Join(e.Wrapped, ",")))
	case "key":
		parts = append(parts, "key to "+strings.Join(e.Wrapped, ","))
	}
	s := e.Kind + ": " + strings.Join(parts, ", ")
	if e.Status != "valid" {
		s += " (" + e.Status + ")"
	}
	return s
}

func configsLog(t *testing.T, b *box, args ...string) []configLogJSON {
	t.Helper()
	var out []configLogJSON
	if err := json.Unmarshal([]byte(b.mustRun(t, "", append([]string{"configs", "log", "--json"}, args...)...)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// summaries lists summary of the entries of one log ("config" or
// "project"), or of both when log is empty.
func summaries(es []configLogJSON, log string) string {
	var out []string
	for _, e := range es {
		if log == "" || e.Log == log {
			out = append(out, summary(e))
		}
	}
	return strings.Join(out, "\n")
}

func TestConfigsLogListsKeysTouchedAndProjectMilestones(t *testing.T) {
	a, b, _ := grantedPair(t)
	file := filepath.Join(t.TempDir(), "two.env")
	if err := os.WriteFile(file, []byte("B=2\nC=3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.mustRun(t, "", "secrets", "upload", "-c", "dev", file)
	a.mustRun(t, "", "environments", "create", "staging")
	a.mustRun(t, "", "grants", "revoke", "bravo", "dev", "--yes")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "evil")
	deliver(t, b, a, "dev")

	got := configsLog(t, a, "dev")
	for _, e := range got {
		if len(e.Short) < 7 || !strings.HasPrefix(e.Hash, e.Short) {
			t.Errorf("entry %+v: want a short hash of at least 7 hex digits", e)
		}
	}
	want := strings.Join([]string{
		"value: set A (rejected)",
		"rotation: rotation 2 to alpha",
		"value: set B, set C",
		"key: key to bravo",
		"value: set A",
		"key: key to alpha",
	}, "\n")
	if got := summaries(got, "config"); got != want {
		t.Errorf("configs log, config entries =\n%s\nwant\n%s", got, want)
	}
	// admit signs bravo in a second ahead, so the Project log's clocks run
	// ahead of the Config log's here: only each log's own order is sure.
	want = "project: revoke_grant\nproject: add_grant\nproject: create_environment, add_grant"
	if got := summaries(got, "project"); got != want {
		t.Errorf("configs log, project entries =\n%s\nwant\n%s", got, want)
	}

	out := a.mustRun(t, "", "configs", "log", "-c", "dev")
	for _, want := range []string{"set B, C", "project: revoke dev from bravo", "rotate the data key to epoch 2", "rejected", "alpha (alice)"} {
		if !strings.Contains(out, want) {
			t.Errorf("configs log =\n%s\nwant %q", out, want)
		}
	}
	if strings.Contains(out, "staging") {
		t.Errorf("configs log of dev =\n%s\nshows staging's milestones", out)
	}
}

func TestConfigsLogInterleavesProjectMilestonesByTime(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	b.mustRun(t, "", "configs", "archive", "dev")
	b.mustRun(t, "", "configs", "unarchive", "dev")
	b.mustRun(t, "", "secrets", "unset", "-c", "dev", "A")

	want := strings.Join([]string{
		"value: unset A",
		"project: unarchive_config",
		"project: archive_config",
		"value: set A",
		"key: key to alices-macbook",
		"project: create_environment, add_grant",
	}, "\n")
	if got := summaries(configsLog(t, b, "-c", "dev"), ""); got != want {
		t.Errorf("configs log =\n%s\nwant\n%s", got, want)
	}
}

func TestConfigsLogShowsAChangeFromANewerKithAsUnreadable(t *testing.T) {
	b := withDev(t)
	fromTheFuture(t, b, "dev")
	newest := configsLog(t, b, "dev")[0]
	if newest.Kind != "" || newest.Status != "unreadable" || newest.Format != 2 || len(newest.Keys) != 0 {
		t.Errorf("newest = %+v, want an unreadable change of format 2 without keys", newest)
	}
	out := b.mustRun(t, "", "configs", "log", "dev")
	if first := strings.SplitN(out, "\n", 2)[0]; !strings.HasSuffix(first, "unreadable (format 2)") {
		t.Errorf("newest line = %q, want unreadable (format 2)", first)
	}
	if h := history(t, b, "-c", "dev", "A"); len(h.Events) != 1 {
		t.Errorf("history of A = %+v, want only its set: an unreadable change names no key", h.Events)
	}
}
