package cli_test

import (
	"strings"
	"testing"
)

func TestKithWithoutArgumentsOpensTheTUIWhichWritesChangesLikeTheCLI(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "stg")
	b.mustRun(t, "", "use", "dev")

	// Focus the secrets panel, add C=3 (the cursor lands on it), go up to
	// A and unset it, then quit.
	code, stdout, stderr := b.runWith(t, &typist{keys: "0aC\r3\rkkdyq"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "[0] Secrets") || !strings.Contains(stdout, "vet45 / dev") {
		t.Errorf("stdout does not show the secrets of dev:\n%s", stdout)
	}
	if got := b.get(t, "dev", "C"); got != "3" {
		t.Errorf("C = %q, want 3 written from the TUI", got)
	}
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "A"); code == 0 {
		t.Errorf("A is still set after d y in the TUI")
	}

	// Configs panel: move to stg and make it the Active config.
	code, _, stderr = b.runWith(t, &typist{keys: "2j q"})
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
