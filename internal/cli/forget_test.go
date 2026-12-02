package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/transport"
)

var idLine = regexp.MustCompile(`(?m)^id: +([0-9a-f]{32})$`)

// create runs `kith projects create` on b and returns the new Project's id.
func create(t *testing.T, b *box, args ...string) string {
	t.Helper()
	out := b.mustRun(t, "alice\n", append([]string{"projects", "create"}, args...)...)
	m := idLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no id in %q", out)
	}
	return m[1]
}

// stateHas reports whether the JSON file name in b's state dir mentions id.
func stateHas(t *testing.T, b *box, name, id string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(b.stateDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatalf("%s is not JSON: %q", name, data)
	}
	return strings.Contains(string(data), id)
}

func TestProjectsForgetClearsTheProjectFromThisMachineOnly(t *testing.T) {
	b := newBox(t, "alpha")
	b.transport = transport.Loopback{}
	app := create(t, b, "app", "--environments", "dev")
	other := create(t, b, "other", "--environments", "dev")
	b.mustRun(t, "", "secrets", "set", "-p", "app", "-c", "dev", "A", "1")
	b.mustRun(t, "", "secrets", "set", "-p", "other", "-c", "dev", "B", "2")
	b.mustRun(t, "", "use", "-p", "app", "dev")
	b.mustRun(t, "", "use", "-p", "other", "dev")
	b.mustRun(t, "", "invite", "-p", "app")
	b.mustRun(t, "", "invite", "-p", "other")

	b.mustRun(t, "", "projects", "forget", "app", "--yes")

	for _, dir := range []string{"logs", "cache"} {
		if _, err := os.Stat(filepath.Join(b.dataDir, "store", dir, app)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("store/%s/<app> still there: %v", dir, err)
		}
	}
	if stateHas(t, b, "active-configs.json", app) || !stateHas(t, b, "active-configs.json", other) {
		t.Error("active-configs.json: want app gone and other kept")
	}
	if stateHas(t, b, "invites.json", app) || !stateHas(t, b, "invites.json", other) {
		t.Error("invites.json: want app's Invite gone and other's kept")
	}
	if ps := listProjects(t, b); len(ps) != 1 || ps[0].Name != "other" {
		t.Errorf("projects list = %+v, want only other", ps)
	}
	if code, _, stderr := b.run(t, "secrets", "-p", "app", "-c", "dev"); code == 0 || !strings.Contains(stderr, `unknown project "app"`) {
		t.Errorf("secrets -p app: exit %d, stderr %q; want unknown project", code, stderr)
	}
	if got := b.mustRun(t, "", "secrets", "get", "-p", "other", "-c", "dev", "B"); got != "2" {
		t.Errorf("other's B = %q, want 2: the machine and other Projects stay", got)
	}

	// The slug is free again: a new Project takes it, under a new id, and a
	// kith.yaml naming it works with the new Project unchanged.
	again := create(t, b, "app", "--environments", "dev")
	if again == app {
		t.Fatal("the new Project has the forgotten one's id")
	}
	b.mustRun(t, "", "secrets", "set", "-p", "app", "-c", "dev", "A", "new")
	writeSetup(t, b.dir, "version: 1\nproject: app\nconfig: dev\n")
	stdout := b.mustRun(t, "", append([]string{"run", "--"}, helperArgs("env")...)...)
	if !slices.Contains(lines(stdout), "A=new") {
		t.Errorf("run in a repo naming app: child env lacks A=new:\n%s", stdout)
	}
}

// held reports whether b's store still holds Project id's log.
func held(t *testing.T, b *box, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(b.dataDir, "store", "logs", id, "project"))
	return err == nil
}

func TestProjectsForgetWithoutTerminalNeedsYes(t *testing.T) {
	b := newBox(t, "alpha")
	app := create(t, b, "app")
	code, _, stderr := b.runWith(t, noTerminal(t), "projects", "forget", "app")
	if code == 0 || !strings.Contains(stderr, "--yes") {
		t.Errorf("exit %d, stderr %q; want a refusal naming --yes", code, stderr)
	}
	if !held(t, b, app) {
		t.Error("the Project was forgotten without an answer")
	}
}

func TestProjectsForgetRefusesTheLastAdminMachineEvenWithForce(t *testing.T) {
	a, b := newBox(t, "alpha"), newBox(t, "bravo")
	app := create(t, a, "app")
	admit(t, a, b, "bob", false)
	for _, args := range [][]string{{"--yes"}, {"--yes", "--force"}} {
		code, _, stderr := a.run(t, append([]string{"projects", "forget", "app"}, args...)...)
		if code == 0 || !strings.Contains(stderr, "kith members promote") || !strings.Contains(stderr, "bravo") {
			t.Errorf("forget %v: exit %d, stderr %q; want a refusal pointing to members promote and naming bravo", args, code, stderr)
		}
	}
	if !held(t, a, app) {
		t.Error("the last Admin machine forgot the Project")
	}
}

func TestProjectsForgetOnAMachineOthersStillCountWarnsAndGoesAhead(t *testing.T) {
	a, b := newBox(t, "alpha"), newBox(t, "bravo")
	app := create(t, a, "app", "--environments", "dev")
	admit(t, a, b, "bob", false)
	code, stdout, stderr := b.run(t, "projects", "forget", "app", "--yes")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"keep their copies: alpha", "kith machines remove bravo --retired", "rotate it at its source", "backup export"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
	if !strings.Contains(stdout, "forgot project app") {
		t.Errorf("stdout = %q", stdout)
	}
	if held(t, b, app) || !held(t, a, app) {
		t.Error("want the Project gone from bravo only")
	}
}

func TestProjectsForgetWhileTheAgentRunsStaysForgotten(t *testing.T) {
	a, b, aAddr := pair(t)
	b.sync(t, aAddr)
	bAddr := startAgent(t, b)
	app := projectID(t, a)
	b.mustRun(t, "", "projects", "forget", "app", "--yes")

	// a still counts bravo as a Machine of app and keeps writing; whichever
	// side starts the next sync, bravo's store stays clear of app.
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "2")
	a.run(t, "sync", "--addr", bAddr)
	b.run(t, "sync", "--addr", aAddr)
	if held(t, b, app) {
		t.Error("bravo's store holds app again after a sync")
	}
	if _, err := os.Stat(filepath.Join(b.dataDir, "store", "logs", app)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("bravo's log directory for app came back: %v", err)
	}
}

// projectID is the id of the only Project in b's store.
func projectID(t *testing.T, b *box) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(b.dataDir, "store", "logs"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("logs = %v, %v; want one Project", entries, err)
	}
	return entries[0].Name()
}
