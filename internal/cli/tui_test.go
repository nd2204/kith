package cli_test

import (
	"strings"
	"testing"
)

func TestKithWithoutArgumentsOpensTheTUIWhichWritesChangesLikeTheCLI(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "stg")
	b.mustRun(t, "", "use", "dev")

	// Add C=3 (the cursor lands on it), go up to A and unset it, then
	// quit.
	code, stdout, stderr := b.runWith(t, &typist{keys: "aC\r3\rkkdyq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"[p] vet45", "[c] dev ● active", "alice@alices-macbook · Admin", "[1] Secrets"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if got := b.get(t, "dev", "C"); got != "3" {
		t.Errorf("C = %q, want 3 written from the TUI", got)
	}
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "A"); code == 0 {
		t.Errorf("A is still set after d y in the TUI")
	}

	// Config picker: move to stg and make it the Active config.
	code, _, stderr = b.runWith(t, &typist{keys: "cj q"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	b.mustRun(t, "", "secrets", "set", "S", "x")
	if got := b.get(t, "stg", "S"); got != "x" {
		t.Errorf("stg S = %q; space should have made stg the Active config", got)
	}
}

func TestKithWithoutArgumentsOrProjectsSaysWhatToDo(t *testing.T) {
	b := newBox(t, "alice")
	code, _, stderr := b.runWith(t, &typist{keys: "q"})
	if code != 1 || !strings.Contains(stderr, "kith projects create") {
		t.Errorf("exit %d, stderr %q; want an error naming `kith projects create`", code, stderr)
	}
}

func TestTUISettlesAConflictAsSecretsResolveDoes(t *testing.T) {
	_, b, _ := conflicted(t)
	cs := listConflicts(t, b, "-c", "dev")
	second := *cs[0].Values[1].Value

	// K (after A), enter on it, the second value, enter.
	code, stdout, stderr := b.runWith(t, &typist{keys: "j\rj\rq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"⚠1", "⚠ 1 Conflict", "⚠ conflict", "KEEP ONE", "(in use)"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if got := listConflicts(t, b, "-c", "dev"); len(got) != 0 {
		t.Errorf("conflicts after resolving in the TUI: %+v", got)
	}
	if got := b.get(t, "dev", "K"); got != second {
		t.Errorf("K = %q, want %q picked in the TUI", got, second)
	}
	hist := b.mustRun(t, "", "secrets", "history", "-c", "dev", "K")
	if !strings.Contains(hist, "resolve") {
		t.Errorf("history of K does not show a resolve:\n%s", hist)
	}
}

func TestTUIRollsBackAKeyFromItsHistory(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "use", "dev")
	b.mustRun(t, "", "secrets", "set", "A", "one-more")

	// A, its history, the Change before the latest, r, then y on the
	// confirmation.
	code, stdout, stderr := b.runWith(t, &typist{keys: "hjryq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{
		"History · A", "Roll back A in config", "→",
		// One machine: the Project warns of it.
		"only one Admin machine (alices-macbook)", "config dev only on alices-macbook", "the Agent is not running",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q, want 1 rolled back from the TUI", got)
	}
	hist := b.mustRun(t, "", "secrets", "history", "A")
	if !strings.Contains(hist, "rollback") {
		t.Errorf("history of A does not show the rollback:\n%s", hist)
	}
}

func TestTUIGrantsAndRevokesTheConfigInViewAsGrantsDoes(t *testing.T) {
	a, b, addr := pair(t)
	a.mustRun(t, "", "use", "dev")
	b.sync(t, addr)

	// Machines, down to bravo, space asks to grant dev, y grants it.
	code, stdout, stderr := a.runWith(t, &typist{keys: "2j yq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"READS dev", "★ alpha you", "● bravo", "online", "Grant dev to bravo", "Granted dev to bravo", "● 1/1 peers"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if got := a.mustRun(t, "", "grants", "list", "--machine", "bravo"); !strings.Contains(got, "dev") {
		t.Fatalf("grants of bravo after space = %q, want dev", got)
	}
	b.sync(t, addr)
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("bravo reads A = %q after the Grant from the TUI", got)
	}

	// Space again asks, then y revokes and rotates dev's data key.
	code, stdout, stderr = a.runWith(t, &typist{keys: "2j yq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"Revoke dev from bravo", "dev's data key will be rotated", "Revoked dev from bravo"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if got := a.mustRun(t, "", "grants", "list", "--machine", "bravo"); strings.Contains(got, "dev") {
		t.Errorf("grants of bravo after revoking = %q", got)
	}
	newest := strings.SplitN(a.mustRun(t, "", "projects", "log"), "\n", 2)[0]
	if !strings.Contains(newest, "revoke dev from bravo") {
		t.Errorf("newest log line = %q, want the revocation", newest)
	}
	if hist := a.mustRun(t, "", "configs", "log", "-c", "dev"); !strings.Contains(hist, "rotat") {
		t.Errorf("dev's log shows no key rotation after the revocation:\n%s", hist)
	}
}

func TestTUIApprovesAJoinAsMachinesApproveDoes(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo", "charlie")
	a, b, c := bx[0], bx[1], bx[2]
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	admit(t, a, b, "bob", false)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	fp, done := joinAndWait(t, a, c, invite(t, a))

	// Machines, the join request, y opens it: Member bob (alice, this
	// machine's own, is skipped), then same Grants as bravo, y approves.
	code, stdout, stderr := a.runWith(t, &typist{keys: "2jyj\rjjj yq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"◆1", "◆ charlie", "wants to join", fp[:24], "APPROVE AS", "Approved charlie as a machine of bob"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
	if j := waitJoined(t, done); j.code != 0 {
		t.Fatalf("join: exit %d: %s", j.code, j.stderr)
	}
	newest := strings.SplitN(a.mustRun(t, "", "projects", "log"), "\n", 2)[0]
	if !strings.HasSuffix(newest, "add machine charlie to bob; grant dev to charlie") {
		t.Errorf("newest log line = %q, want the machine and its Grant in one Change", newest)
	}
	if out := a.mustRun(t, "", "machines", "pending", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("request still pending after approval from the TUI: %s", out)
	}
}

func TestTUIDeniesAJoin(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	joinAndWait(t, a, b, invite(t, a))
	code, stdout, stderr := a.runWith(t, &typist{keys: "2j\rnq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "Denied the join request of bravo") {
		t.Errorf("the TUI never said it denied bravo")
	}
	if out := a.mustRun(t, "", "machines", "pending", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("request still pending after denying it from the TUI: %s", out)
	}
}

func TestTUIKnowsHowManyChangesOtherMachinesWroteToEachConfig(t *testing.T) {
	a, b, addr := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addr)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "2")
	b.sync(t, addr)

	received := func() map[string]int {
		be, _ := b.tuiBackend(t)
		w, err := be.Load()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range w.Projects[0].Configs {
			if c.Name == "dev" {
				return c.Received
			}
		}
		t.Fatal("no Config dev")
		return nil
	}
	before := received()
	if _, ok := before["bravo"]; ok {
		t.Errorf("Received = %v counts bravo's own Changes", before)
	}
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "3")
	b.sync(t, addr)
	if got, want := received()["alpha"], before["alpha"]+1; got != want {
		t.Errorf("Changes from alpha after one more write = %d, want %d", got, want)
	}
}
