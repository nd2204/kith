package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// conflicted returns alpha and bravo, both granted dev, after each set K
// to its own value offline and bravo synced with alpha's Agent at addr.
func conflicted(t *testing.T) (a, b *box, addr string) {
	t.Helper()
	a, b, addr = pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addr)
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "K", "from-alpha")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "K", "from-bravo")
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "OTHER", "x")
	b.sync(t, addr)
	return a, b, addr
}

type conflictJSON struct {
	Config string `json:"config"`
	Key    string `json:"key"`
	Values []struct {
		Change  string  `json:"change"`
		Machine string  `json:"machine"`
		Value   *string `json:"value"`
		Unset   bool    `json:"unset"`
		InUse   bool    `json:"in_use"`
	} `json:"values"`
}

func listConflicts(t *testing.T, b *box, args ...string) []conflictJSON {
	t.Helper()
	var out []conflictJSON
	if err := json.Unmarshal([]byte(b.mustRun(t, "", append([]string{"conflicts", "--json", "--reveal"}, args...)...)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOfflineWritesOfOneKeyConflictAndBothMachinesAgree(t *testing.T) {
	a, b, _ := conflicted(t)
	va, vb := a.get(t, "dev", "K"), b.get(t, "dev", "K")
	if va != vb || (va != "from-alpha" && va != "from-bravo") {
		t.Errorf("alpha reads K = %q, bravo %q; want the same winner", va, vb)
	}
	if got := b.get(t, "dev", "OTHER"); got != "x" {
		t.Errorf("bravo reads OTHER = %q, want x: other keys merge", got)
	}
	for _, m := range []*box{a, b} {
		cs := listConflicts(t, m)
		if len(cs) != 1 || cs[0].Config != "dev" || cs[0].Key != "K" || len(cs[0].Values) != 2 {
			t.Fatalf("%s: conflicts = %+v, want K in dev with two values", m.hostname, cs)
		}
		first := cs[0].Values[0]
		if !first.InUse || first.Value == nil || *first.Value != va || cs[0].Values[1].InUse {
			t.Errorf("%s: values = %+v, want %q in use first", m.hostname, cs[0].Values, va)
		}
		out := m.mustRun(t, "", "conflicts")
		if !strings.Contains(out, "K") || !strings.Contains(out, "alpha") || !strings.Contains(out, "bravo") || strings.Contains(out, "from-") {
			t.Errorf("%s: conflicts =\n%s\nwant K from alpha and bravo, values masked", m.hostname, out)
		}
	}
}

func TestRunAndGetWarnAboutAConflictButStillWork(t *testing.T) {
	_, b, _ := conflicted(t)
	code, stdout, stderr := b.run(t, "secrets", "get", "-c", "dev", "K")
	if code != 0 || !strings.HasPrefix(stdout, "from-") {
		t.Fatalf("get: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "conflict") || !strings.Contains(stderr, "kith secrets resolve K") {
		t.Errorf("get stderr = %q, want a conflict warning naming the fix", stderr)
	}
	if _, _, stderr := b.run(t, "secrets", "get", "-c", "dev", "OTHER"); strings.Contains(stderr, "conflict") {
		t.Errorf("get OTHER stderr = %q, want no warning: OTHER is not in conflict", stderr)
	}
	code, stdout, stderr = b.run(t, append([]string{"run", "-c", "dev", "--"}, helperArgs("env")...)...)
	if code != 0 || !strings.Contains(stdout, "K=from-") {
		t.Fatalf("run: exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, "conflict") || !strings.Contains(stderr, "K") {
		t.Errorf("run stderr = %q, want a conflict warning on K", stderr)
	}
}

func TestResolveSettlesTheConflictOnEveryMachine(t *testing.T) {
	a, b, addr := conflicted(t)
	cs := listConflicts(t, b)
	loser := *cs[0].Values[1].Value

	code, _, stderr := b.run(t, "secrets", "resolve", "-c", "dev", "K", "--pick", "2")
	if code != 0 {
		t.Fatalf("resolve: exit %d: %s", code, stderr)
	}
	if got := b.get(t, "dev", "K"); got != loser {
		t.Errorf("bravo reads K = %q after picking %q", got, loser)
	}
	if cs := listConflicts(t, b); len(cs) != 0 {
		t.Errorf("bravo: conflicts = %+v after resolve, want none", cs)
	}
	b.sync(t, addr)
	if cs := listConflicts(t, a); len(cs) != 0 {
		t.Errorf("alpha: conflicts = %+v after sync, want none", cs)
	}
	if got := a.get(t, "dev", "K"); got != loser {
		t.Errorf("alpha reads K = %q, want %q", got, loser)
	}
}

func TestResolveWithANewValue(t *testing.T) {
	_, b, _ := conflicted(t)
	b.mustRun(t, "", "secrets", "resolve", "-c", "dev", "K", "fresh")
	if got := b.get(t, "dev", "K"); got != "fresh" {
		t.Errorf("K = %q, want fresh", got)
	}
	if cs := listConflicts(t, b); len(cs) != 0 {
		t.Errorf("conflicts = %+v, want none", cs)
	}
}

func TestResolveWithoutAConflictOrAChoiceFails(t *testing.T) {
	_, b, _ := conflicted(t)
	if code, _, stderr := b.run(t, "secrets", "resolve", "-c", "dev", "OTHER", "--pick", "1"); code == 0 || !strings.Contains(stderr, "no conflict") {
		t.Errorf("resolve OTHER: exit %d, stderr %q; want a failure saying there is no conflict", code, stderr)
	}
	// No terminal, no value, no --pick: kith cannot ask.
	if code, _, stderr := b.run(t, "secrets", "resolve", "-c", "dev", "K"); code == 0 || !strings.Contains(stderr, "--pick") {
		t.Errorf("resolve K without a choice: exit %d, stderr %q; want a hint at --pick", code, stderr)
	}
	if code, _, stderr := b.run(t, "secrets", "resolve", "-c", "dev", "K", "--pick", "3"); code == 0 {
		t.Errorf("resolve --pick 3 of 2: exit 0, stderr %q", stderr)
	}
}

func TestResolveAsksWhichValueToKeep(t *testing.T) {
	_, b, _ := conflicted(t)
	loser := *listConflicts(t, b)[0].Values[1].Value
	code, _, stderr := b.runIn(t, "2\n", "secrets", "resolve", "-c", "dev", "K")
	if code != 0 || !strings.Contains(stderr, "1) ********") || !strings.Contains(stderr, "(in use)") || !strings.Contains(stderr, "n) enter a new value") {
		t.Fatalf("resolve: exit %d, stderr:\n%s", code, stderr)
	}
	if got := b.get(t, "dev", "K"); got != loser {
		t.Errorf("K = %q, want %q", got, loser)
	}

	_, b, _ = conflicted(t)
	b.mustRun(t, "n\nbrand new\n", "secrets", "resolve", "-c", "dev", "K")
	if got := b.get(t, "dev", "K"); got != "brand new" {
		t.Errorf("K = %q, want the new value", got)
	}
}

func TestBranchConfigShowsItsRootsConflictOnInheritedKeys(t *testing.T) {
	a, _, _ := conflicted(t)
	a.mustRun(t, "", "configs", "create", "dev_alice")
	_, _, stderr := a.run(t, "secrets", "get", "-c", "dev_alice", "K")
	if !strings.Contains(stderr, `config "dev"`) || !strings.Contains(stderr, "-c dev`") {
		t.Errorf("get through the branch: stderr = %q, want the root's conflict", stderr)
	}
	if out := a.mustRun(t, "", "secrets", "-c", "dev_alice"); !strings.Contains(out, "conflict") {
		t.Errorf("secrets on the branch =\n%s\nwant K flagged", out)
	}
	code, _, stderr := a.run(t, "secrets", "resolve", "-c", "dev_alice", "K", "x")
	if code == 0 || !strings.Contains(stderr, "-c dev`") {
		t.Errorf("resolve on the branch: exit %d, stderr %q; want a pointer to dev", code, stderr)
	}
	// An override hides the root's conflict.
	a.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "K", "mine")
	if _, _, stderr := a.run(t, "secrets", "get", "-c", "dev_alice", "K"); strings.Contains(stderr, "conflict") {
		t.Errorf("get the override: stderr = %q, want no warning", stderr)
	}
}

func TestConfigsListCountsConflicts(t *testing.T) {
	_, b, _ := conflicted(t)
	if out := b.mustRun(t, "", "configs", "list"); !strings.Contains(out, "⚠1 conflict") {
		t.Errorf("configs list =\n%s\nwant ⚠1 conflict on dev", out)
	}
}
