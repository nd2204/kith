package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

// grantedPair returns alpha, founder of app with dev holding A=1, and
// bravo, granted dev and synced; and alpha's Agent's address.
func grantedPair(t *testing.T) (a, b *box, addr string) {
	t.Helper()
	a, b, addr = pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addr)
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Fatalf("bravo reads A = %q before the revocation, want 1", got)
	}
	return a, b, addr
}

// flagsOf returns the FLAGS of every key `kith secrets --json` lists.
func flagsOf(t *testing.T, b *box, config string) map[string][]string {
	t.Helper()
	var keys []struct {
		Key   string   `json:"key"`
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "secrets", "-c", config, "--json")), &keys); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, k := range keys {
		out[k.Key] = k.Flags
	}
	return out
}

func TestRevokedMachineCannotReadWhatIsWrittenAfter(t *testing.T) {
	a, b, addr := grantedPair(t)
	code, stdout, stderr := a.run(t, "grants", "revoke", "bravo", "dev", "--yes")
	if code != 0 {
		t.Fatalf("grants revoke: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "revoked dev from bravo") || !strings.Contains(stdout, "rotated the data key of dev") {
		t.Errorf("grants revoke stdout = %q, want the revocation and the rotation", stdout)
	}
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "2")

	b.sync(t, addr)
	if code, _, stderr := b.run(t, "secrets", "get", "-c", "dev", "B"); code == 0 {
		t.Errorf("bravo reads B written after its revocation")
	} else if !strings.Contains(stderr, "no Grant") {
		t.Errorf("bravo get B stderr = %q, want no Grant", stderr)
	}
	if out := a.mustRun(t, "", "grants", "list", "-c", "dev"); strings.Contains(out, "bravo") {
		t.Errorf("grants list = %q, still lists bravo", out)
	}
}

func TestRevocationFlagsTheKeysUntilSet(t *testing.T) {
	a, _, _ := grantedPair(t)
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "C", "3")
	a.mustRun(t, "", "grants", "revoke", "bravo", "dev", "--yes")

	flags := flagsOf(t, a, "dev")
	for _, k := range []string{"A", "C"} {
		if strings.Join(flags[k], ",") != "rotate" {
			t.Errorf("flags of %s = %v, want [rotate]", k, flags[k])
		}
	}
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "new")
	if flags := flagsOf(t, a, "dev"); len(flags["A"]) != 0 || len(flags["C"]) != 1 {
		t.Errorf("after setting A: flags = %v, want C only", flags)
	}
	if out := a.mustRun(t, "", "secrets", "-c", "dev"); !strings.Contains(out, "rotate") {
		t.Errorf("secrets = %q, want the rotate flag in the table", out)
	}
}

func TestRevokeSaysWhatItWillDoAndAsks(t *testing.T) {
	a, _, _ := grantedPair(t)
	code, _, stderr := a.runIn(t, "n\n", "grants", "revoke", "bravo", "dev")
	if code == 0 {
		t.Fatalf("grants revoke answered no succeeded")
	}
	for _, want := range []string{"bravo", "dev's data key will be rotated", "1 key will be flagged", "Revoke?"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
	if out := a.mustRun(t, "", "grants", "list", "-c", "dev"); !strings.Contains(out, "bravo") {
		t.Errorf("grants list = %q; nothing should be revoked without an answer", out)
	}
}

func TestRevokeAllKeepsTheMachineInTheProject(t *testing.T) {
	a, _, _ := grantedPair(t)
	a.mustRun(t, "", "environments", "create", "prod", "--grant", "bravo")
	a.mustRun(t, "", "grants", "revoke", "bravo", "--all", "--yes")
	if out := a.mustRun(t, "", "grants", "list", "--machine", "bravo"); strings.Contains(out, "dev") || strings.Contains(out, "prod") {
		t.Errorf("grants list = %q, want none left for bravo", out)
	}
	if out := a.mustRun(t, "", "machines", "list"); !strings.Contains(out, "bravo") {
		t.Errorf("machines list = %q, want bravo still in the Project", out)
	}
	if code, _, stderr := a.run(t, "grants", "revoke", "bravo", "dev", "--yes"); code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("revoking again: exit %d, stderr %q; want an error", code, stderr)
	}
}

func TestAdminWithoutTheConfigRevokesAndAHolderRotatesOnSync(t *testing.T) {
	x, h, b, xAddr, hAddr := trio(t)
	x.mustRun(t, "", "grants", "add", "bravo", "dev")
	h.sync(t, xAddr)
	b.sync(t, hAddr)

	code, _, stderr := x.run(t, "grants", "revoke", "bravo", "dev", "--yes")
	if code != 0 {
		t.Fatalf("grants revoke: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "revocation recorded; key will be rotated when a machine holding `dev` syncs") {
		t.Errorf("grants revoke stderr = %q, want the pending-rotation notice", stderr)
	}
	h.sync(t, xAddr) // hotel sees the revocation and rotates
	h.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "2")
	b.sync(t, hAddr)
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "B"); code == 0 {
		t.Errorf("bravo reads B written after its revocation")
	}
	if flags := flagsOf(t, h, "dev"); strings.Join(flags["A"], ",") != "rotate" {
		t.Errorf("hotel's flags of A = %v, want [rotate]", flags["A"])
	}
}

// deliver copies every Change of config's log in from's store to to's, as
// a Machine that had not seen the revocation yet would carry them.
func deliver(t *testing.T, from, to *box, config string) {
	t.Helper()
	src, err := store.Open(from.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := store.Open(to.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := src.Projects()
	if err != nil || len(ids) != 1 {
		t.Fatalf("projects = %v, %v", ids, err)
	}
	pcs, err := src.Log(ids[0], change.ConfigID{}).All()
	if err != nil {
		t.Fatal(err)
	}
	st, err := project.Replay(pcs)
	if err != nil {
		t.Fatal(err)
	}
	cfg, ok := st.ConfigByName(config)
	if !ok {
		t.Fatalf("no config %q", config)
	}
	cs, err := src.Log(ids[0], cfg.ID).All()
	if err != nil {
		t.Fatal(err)
	}
	log := dst.Log(ids[0], cfg.ID)
	for _, c := range cs {
		if err := log.Put(c); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangeFromARevokedMachineIsRejectedAndReported(t *testing.T) {
	a, b, _ := grantedPair(t)
	a.mustRun(t, "", "grants", "revoke", "bravo", "dev", "--yes")
	// bravo has not seen the revocation; its change reaches alpha anyway,
	// through a Machine that had not seen it either.
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "evil")
	deliver(t, b, a, "dev")

	code, _, stderr := a.run(t, "secrets", "-c", "dev")
	if code != 0 {
		t.Fatalf("secrets: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "1 Change rejected from revoked machine bravo") {
		t.Errorf("secrets stderr = %q, want the rejected change reported", stderr)
	}
	if got := a.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q, want 1: bravo's change after its revocation must not count", got)
	}
}

func TestFlagAndUnflagByHand(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "flag", "-c", "dev", "A")
	if flags := flagsOf(t, b, "dev"); strings.Join(flags["A"], ",") != "rotate" || len(flags["B"]) != 0 {
		t.Errorf("after flag A: flags = %v, want A only", flags)
	}
	b.mustRun(t, "", "secrets", "unflag", "-c", "dev", "A")
	if flags := flagsOf(t, b, "dev"); len(flags["A"]) != 0 {
		t.Errorf("after unflag A: flags = %v, want none", flags)
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("A = %q after flag and unflag, want 1", got)
	}
	b.mustRun(t, "", "secrets", "flag", "-c", "dev", "--all")
	if flags := flagsOf(t, b, "dev"); len(flags["A"]) != 1 || len(flags["B"]) != 1 {
		t.Errorf("after flag --all: flags = %v, want A and B", flags)
	}
	if code, _, stderr := b.run(t, "secrets", "flag", "-c", "dev", "NOPE"); code == 0 || !strings.Contains(stderr, "not found") {
		t.Errorf("flag of a missing key: exit %d, stderr %q", code, stderr)
	}
}
