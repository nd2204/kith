package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/setup"
)

func TestSetupWritesKithYAMLFromAnswers(t *testing.T) {
	b := withDev(t)
	// Accept every suggestion: the only Project, config dev, its keys.
	_, _, stderr := b.runIn(t, "\n\n\n", "setup")
	s, err := setup.Read(filepath.Join(b.dir, "kith.yaml"))
	if err != nil {
		t.Fatalf("%v; stderr = %q", err, stderr)
	}
	if s.Project != "vet45" || s.Config != "dev" || !slices.Equal(s.Requires, []string{"A", "B"}) {
		t.Errorf("kith.yaml = project %q config %q requires %v", s.Project, s.Config, s.Requires)
	}
	if got := configOf(t, b); got != "dev" {
		t.Errorf("run uses %q after setup, want dev", got)
	}
}

func TestSetupEditsTheNearestFileAndKeepsCommands(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "staging")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  test: go test ./...\n")
	b.dir = filepath.Join(b.dir, "sub")
	if err := os.Mkdir(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.mustRun(t, "\nstaging\nA\n", "setup")
	if _, err := os.Stat(filepath.Join(b.dir, "kith.yaml")); err == nil {
		t.Errorf("setup created a new file instead of editing the nearest one")
	}
	s, err := setup.Read(filepath.Join(filepath.Dir(b.dir), "kith.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Config != "staging" || !slices.Equal(s.Requires, []string{"A"}) || s.Commands["test"].Run != "go test ./..." {
		t.Errorf("kith.yaml = %+v", s)
	}
}

func TestSetupNeedsAKnownProject(t *testing.T) {
	b := newBox(t, "fresh")
	code, _, stderr := b.run(t, "setup")
	if code == 0 || !strings.Contains(stderr, "kith projects create") || !strings.Contains(stderr, "kith join") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	b = withDev(t)
	code, _, stderr = b.runIn(t, "stranger\n", "setup")
	if code == 0 || !strings.Contains(stderr, `"stranger"`) {
		t.Errorf("unknown project accepted: exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "kith.yaml")); err == nil {
		t.Errorf("setup wrote kith.yaml for an unknown project")
	}
}
