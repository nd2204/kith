//go:build !windows

package cli_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// trap says "ready" on stderr, then waits: SIGINT makes it print "got
// interrupt" and exit 7; SIGTERM kills it.
func trap() int {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT)
	fmt.Fprintln(os.Stderr, "ready")
	select {
	case <-sigs:
		fmt.Println("got interrupt")
		return 7
	case <-time.After(10 * time.Second):
		return 99
	}
}

// startKith starts kith as its own process on b's store, running the trap
// helper with the run flags given, and returns once the helper is ready.
// kith leads a process group of its own, which the helper joins.
func startKith(t *testing.T, b *box, flags ...string) (*exec.Cmd, *strings.Builder) {
	t.Helper()
	ring := filepath.Join(t.TempDir(), "keyring.json")
	data, _ := json.Marshal(b.keyring.items)
	if err := os.WriteFile(ring, data, 0o600); err != nil {
		t.Fatal(err)
	}
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	args := append(helperArgs("kith", append(append([]string{"run"}, flags...), "--")...), helperArgs("trap")...)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = b.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), "KITH_TEST_DATA="+b.dataDir, "KITH_TEST_STATE="+b.stateDir,
		"KITH_TEST_MOUNT="+b.mountDir, "KITH_TEST_KEYRING="+ring)
	var stdout strings.Builder
	cmd.Stdout = &stdout
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stderr).ReadString('\n')
	if line != "ready\n" {
		cmd.Process.Kill()
		t.Fatalf("helper did not get ready: %q, %v", line, err)
	}
	return cmd, &stdout
}

func TestRunForwardsSIGINTAndWaitsForTheChild(t *testing.T) {
	b := withDev(t)
	cmd, stdout := startKith(t, b)
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("kith ended with %v, want exit code 7 from the child", err)
	}
	if stdout.String() != "got interrupt\n" {
		t.Errorf("stdout = %q; the child did not get SIGINT", stdout)
	}
}

func TestRunEndsWithTheSignalThatKilledTheChild(t *testing.T) {
	b := withDev(t)
	cmd, _ := startKith(t, b)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("kith ended with %v, want killed by SIGTERM", err)
	}
	ws := exit.Sys().(syscall.WaitStatus)
	if !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Errorf("kith ended with %v, want killed by SIGTERM like its child", ws)
	}
}

func TestRunSweepsTheMountOfAKilledRun(t *testing.T) {
	b := withDev(t)
	cmd, _ := startKith(t, b, "--mount", "json")
	left, err := os.ReadDir(b.mountDir)
	if err != nil || len(left) != 1 {
		t.Fatalf("mount dir while running: %v, %v; want one mount", left, err)
	}
	// kill -9 kith and its child alike: nothing gets to clean up.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	if _, err := os.Stat(filepath.Join(b.mountDir, left[0].Name())); err != nil {
		t.Fatalf("the killed run's mount is already gone: %v", err)
	}
	b.mustRun(t, "", append([]string{"run", "--mount", "env", "--"}, helperArgs("args", "ran")...)...)
	if after, err := os.ReadDir(b.mountDir); err != nil || len(after) != 0 {
		t.Errorf("mount dir after the next run: %v, %v; want the leftover swept", after, err)
	}
}
