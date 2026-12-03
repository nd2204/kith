package cli_test

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/nd2204/kith/internal/cli"
	"github.com/nd2204/kith/internal/tui"
)

// holdHelper prints where its Mount is, then holds on until it is ended,
// as `flutter run` does.
func holdHelper() int {
	os.Stdout.WriteString("mount=" + os.Getenv("KITH_MOUNT") + "\r\nready\r\n")
	time.Sleep(time.Hour)
	return 0
}

// tuiBackend is the TUI's Backend on the box, and the ID of its one Project.
func (b *box) tuiBackend(t *testing.T) (tui.Backend, string) {
	t.Helper()
	be := cli.NewTUIBackend(b.cliEnv(strings.NewReader(""), io.Discard, io.Discard))
	w, err := be.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Projects) != 1 {
		t.Fatalf("%d projects, want 1", len(w.Projects))
	}
	return be, w.Projects[0].ID
}

// waitScreen waits until the session's screen holds want, and returns it.
func waitScreen(t *testing.T, s tui.Session, want string) string {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		screen := ansi.Strip(s.Render())
		if strings.Contains(screen, want) {
			return screen
		}
		select {
		case <-s.Changed():
		case <-s.Done():
			if screen := ansi.Strip(s.Render()); !strings.Contains(screen, want) {
				t.Fatalf("the command ended without showing %q:\n%s", want, screen)
			}
		case <-deadline:
			t.Fatalf("the screen never showed %q:\n%s", want, screen)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestTUIRunsANamedCommandAsRunDoesAndCleansUpWhenStopped(t *testing.T) {
	b := withKeystore(t)
	jks := filepath.Join(b.dir, "android", "app", "upload.jks")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n"+
		"  release:\n    run: "+yamlQuote(helperLine("hold"))+"\n    description: Build and upload\n    mount: env\n"+
		"    files:\n      android/app/upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n"+
		"  deploy:\n    run: echo deploy\n    environments: [prd]\n"+
		"  smoke:\n    run: echo smoke\n    files:\n      sa.json: SERVICE_ACCOUNT\n")
	be, id := b.tuiBackend(t)

	config, cmds, err := be.Commands(id)
	if err != nil {
		t.Fatal(err)
	}
	if config != "dev" {
		t.Errorf("commands run with %q, want dev", config)
	}
	blocked := map[string]string{}
	for _, c := range cmds {
		blocked[c.Name] = c.Blocked
	}
	if blocked["release"] != "" {
		t.Errorf("release is blocked: %s", blocked["release"])
	}
	if !strings.Contains(blocked["deploy"], "prd") {
		t.Errorf("deploy blocked = %q; want it to name prd", blocked["deploy"])
	}
	if !strings.Contains(blocked["smoke"], "SERVICE_ACCOUNT") {
		t.Errorf("smoke blocked = %q; want it to name the missing key", blocked["smoke"])
	}

	// Wide enough for the path of the Mount on one line.
	s, _, err := be.Start(id, "release", 400, 24)
	if err != nil {
		t.Fatal(err)
	}
	screen := waitScreen(t, s, "ready")
	i := strings.Index(screen, "mount=")
	mount := strings.TrimSpace(strings.SplitN(screen[i+len("mount="):], "\n", 2)[0])
	if mount == "" || !exists(mount) {
		t.Fatalf("no Mount while the command runs: %q", mount)
	}
	if !exists(jks) {
		t.Fatal("no Secret file while the command runs")
	}

	s.Stop()
	if exists(mount) {
		t.Error("the Mount outlived the session")
	}
	if exists(jks) {
		t.Error("the Secret file outlived the session")
	}
	if status, _ := s.Exit(); status != "stopped" {
		t.Errorf("Exit() = %q, want stopped", status)
	}
}

func TestTUIKnowsWhichConfigCommandsRunWith(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "stg")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  hi: echo hi\n")
	be, _ := b.tuiBackend(t)
	runConfig := func() string {
		w, err := be.Load()
		if err != nil {
			t.Fatal(err)
		}
		return w.Projects[0].RunConfig
	}
	// No Active config: kith.yaml's.
	if got := runConfig(); got != "dev" {
		t.Errorf("RunConfig = %q, want dev from kith.yaml", got)
	}
	b.mustRun(t, "", "use", "stg")
	if got := runConfig(); got != "stg" {
		t.Errorf("RunConfig = %q, want the Active config stg", got)
	}
}

func TestTUIDoesNotStartACommandRunWouldRefuse(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n"+
		"  deploy:\n    run: echo deploy\n    environments: [prd]\n")
	be, id := b.tuiBackend(t)
	if _, _, err := be.Start(id, "deploy", 80, 24); err == nil || !strings.Contains(err.Error(), "prd") {
		t.Fatalf("Start = %v; want the environments error", err)
	}
}

func TestTUISessionEndsWithItsCommand(t *testing.T) {
	b := withDev(t)
	line := "echo A=$A; exit 3"
	if runtime.GOOS == "windows" {
		line = "Write-Output A=$env:A; exit 3"
	}
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  show: "+yamlQuote(line)+"\n")
	be, id := b.tuiBackend(t)
	s, _, err := be.Start(id, "show", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	waitScreen(t, s, "A=1")
	select {
	case <-s.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the session never ended")
	}
	if status, _ := s.Exit(); status != "exit 3" {
		t.Errorf("Exit() = %q, want exit 3", status)
	}
}
