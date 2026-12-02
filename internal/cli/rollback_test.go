package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSecretsRollbackRestoresThePreviousValue(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	before := history(t, b, "-c", "dev", "A").Events[1].Change

	code, stdout, stderr := b.run(t, "secrets", "rollback", "-c", "dev", "A", "--yes")
	if code != 0 {
		t.Fatalf("secrets rollback: exit %d: %s", code, stderr)
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q after rollback, want 1", got)
	}
	if !strings.Contains(stdout, "rolled back A in dev to "+before[:7]) {
		t.Errorf("stdout = %q, want what was rolled back to", stdout)
	}
	h := history(t, b, "-c", "dev", "A")
	if e := h.Events[0]; e.Op != "rollback" || !slices.Equal(e.Target, []string{before}) {
		t.Errorf("newest event = %+v, want a rollback to %s", e, before)
	}
	out := b.mustRun(t, "", "secrets", "history", "-c", "dev", "A")
	if line := strings.Split(out, "\n")[1]; !strings.Contains(line, "rollback") || !strings.Contains(line, "rolled back to "+before[:7]) {
		t.Errorf("history row = %q, want rolled back to %s", line, before[:7])
	}
}

func TestRollbackShowsTheChangeAndAsksFirst(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	code, _, stderr := b.runIn(t, "n\n", "secrets", "rollback", "-c", "dev", "A")
	if code == 0 {
		t.Fatalf("rollback answered no succeeded")
	}
	if !strings.Contains(stderr, "set A") || !strings.Contains(stderr, "Roll back?") {
		t.Errorf("stderr = %q, want the key it sets and a question", stderr)
	}
	if got := b.get(t, "dev", "A"); got != "2" {
		t.Errorf("A = %q; nothing should change without a yes", got)
	}
	if code, _, stderr := b.run(t, "secrets", "rollback", "-c", "dev", "NOPE"); code == 0 || !strings.Contains(stderr, "no earlier value") {
		t.Errorf("rollback of a key never written: exit %d, stderr %q; want no earlier value", code, stderr)
	}
}

func TestConfigsRollbackWritesOneChangeAndSettlesConflicts(t *testing.T) {
	_, b, _ := conflicted(t)
	// The state before the conflict: K unset, A=1 only.
	to := history(t, b, "-c", "dev", "A").Events[0].Change
	logBefore := len(configLog(t, b, "dev"))

	code, stdout, stderr := b.run(t, "configs", "rollback", "dev", "--to", to[:9], "--yes")
	if code != 0 {
		t.Fatalf("configs rollback: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "resolves 1 conflict") {
		t.Errorf("stdout = %q, want resolves 1 conflict", stdout)
	}
	if n := len(configLog(t, b, "dev")); n != logBefore+1 {
		t.Errorf("log grew by %d changes, want 1", n-logBefore)
	}
	if cs := listConflicts(t, b); len(cs) != 0 {
		t.Errorf("conflicts = %+v after rollback, want none", cs)
	}
	for _, k := range []string{"K", "OTHER"} {
		if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", k); code == 0 {
			t.Errorf("%s still set after rolling back to before it was", k)
		}
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q, want 1", got)
	}
}

func TestRollbackAtATime(t *testing.T) {
	b := withDev(t)
	at := history(t, b, "-c", "dev", "B").Events[0].Time
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "C", "3")
	b.mustRun(t, "", "configs", "rollback", "dev", "--at", at, "--yes")
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q, want 1 as of %s", got, at)
	}
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "C"); code == 0 {
		t.Errorf("C still set; it was written after %s", at)
	}
}

func TestRollbackToAFlaggedValueFlagsItAgainAndWarns(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "flag", "-c", "dev", "A")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	if flags := flagsOf(t, b, "dev"); len(flags["A"]) != 0 {
		t.Fatalf("flags of A = %v after setting it, want none", flags["A"])
	}
	code, _, stderr := b.run(t, "secrets", "rollback", "-c", "dev", "A", "--yes")
	if code != 0 {
		t.Fatalf("rollback: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "A: restoring a value flagged for rotation") {
		t.Errorf("stderr = %q, want a warning", stderr)
	}
	if flags := flagsOf(t, b, "dev"); !slices.Equal(flags["A"], []string{"rotate"}) {
		t.Errorf("flags of A = %v, want [rotate]", flags["A"])
	}
}

func TestReapplyBringsBackAChangeFromARevokedMachine(t *testing.T) {
	a, b, _ := grantedPair(t)
	a.mustRun(t, "", "grants", "revoke", "bravo", "dev", "--yes")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "fix")
	deliver(t, b, a, "dev")
	var rejected string
	for _, e := range history(t, a, "-c", "dev", "A").Events {
		if e.Status == "rejected" {
			rejected = e.Change
		}
	}
	if rejected == "" {
		t.Fatal("no rejected change from bravo in alpha's history of A")
	}
	if code, _, stderr := a.run(t, "configs", "rollback", "dev", "--to", rejected, "--yes"); code == 0 || !strings.Contains(stderr, "kith secrets reapply") {
		t.Errorf("rollback to a rejected change: exit %d, stderr %q; want a pointer to reapply", code, stderr)
	}

	code, stdout, stderr := a.run(t, "secrets", "reapply", "-c", "dev", rejected[:8], "--yes")
	if code != 0 {
		t.Fatalf("reapply: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "reapplied "+rejected[:7]) {
		t.Errorf("stdout = %q, want what was reapplied", stdout)
	}
	if got := a.get(t, "dev", "A"); got != "fix" {
		t.Errorf("A = %q after reapply, want fix", got)
	}
	if e := history(t, a, "-c", "dev", "A").Events[0]; e.Op != "reapply" || !slices.Equal(e.Target, []string{rejected}) {
		t.Errorf("newest event = %+v, want a reapply of %s", e, rejected)
	}
}

func TestRollbackOnAnArchivedConfigIsRefused(t *testing.T) {
	b := withStaging(t)
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "A", "2")
	to := history(t, b, "-c", "staging", "A").Events[1].Change
	b.mustRun(t, "", "configs", "archive", "staging")
	for _, args := range [][]string{
		{"secrets", "rollback", "-c", "staging", "A", "--yes"},
		{"configs", "rollback", "staging", "--to", to, "--yes"},
	} {
		if code, _, stderr := b.run(t, args...); code == 0 || !strings.Contains(stderr, "archived") {
			t.Errorf("%v: exit %d, stderr %q; want refused as archived", args, code, stderr)
		}
	}
}

func TestRollbackOnABranchToWhenTheKeyWasInheritedUnsetsTheOverride(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "B", "mine")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "3")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "A", "own")
	// Roll dev_alice's B back to before it was overridden: inherited again.
	code, _, stderr := b.run(t, "secrets", "rollback", "-c", "dev_alice", "B", "--yes")
	if code != 0 {
		t.Fatalf("rollback: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "B: inherit dev's current value") {
		t.Errorf("stderr = %q, want it to say B is inherited from dev again", stderr)
	}
	if got := b.get(t, "dev_alice", "B"); got != "3" {
		t.Errorf("dev_alice B = %q, want dev's current 3", got)
	}
	if got := b.get(t, "dev", "B"); got != "3" {
		t.Errorf("dev B = %q; a branch rollback must not touch its root", got)
	}
	if got := b.get(t, "dev_alice", "A"); got != "own" {
		t.Errorf("dev_alice A = %q; rolling back B touched A", got)
	}
}

// configLog returns the hashes of `configs log --json`, newest first.
func configLog(t *testing.T, b *box, config string) []string {
	t.Helper()
	var rows []struct {
		Hash string `json:"hash"`
		Log  string `json:"log"`
	}
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "configs", "log", config, "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		if r.Log == "config" {
			out = append(out, r.Hash)
		}
	}
	return out
}
