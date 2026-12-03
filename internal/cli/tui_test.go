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
