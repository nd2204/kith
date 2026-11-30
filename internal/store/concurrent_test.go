package store_test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"

	"github.com/nd2204/kith/internal/change"
)

const (
	writerEnv     = "KITH_STORE_TEST_WRITER"
	writerRootEnv = "KITH_STORE_TEST_ROOT"
	writerOutEnv  = "KITH_STORE_TEST_OUT"
	chainLength   = 25
)

// Several kith processes write the same log at once. Each extends its own
// chain from a shared root, so the right answer is one head per process: a
// lost update would drop a chain tip or leave a stale one.
func TestConcurrentProcessesKeepEveryHead(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns processes")
	}
	const writers = 6
	dataDir := t.TempDir()
	root := newChange(t, newKey(t), "root")
	if err := openStore(t, dataDir).Log(project, config).Put(root); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	cmds := make([]*exec.Cmd, writers)
	for i := range cmds {
		cmd := exec.Command(exe, "-test.run=^TestWriterProcess$")
		cmd.Env = append(os.Environ(),
			writerEnv+"="+dataDir,
			writerRootEnv+"="+root.Hash().String(),
			fmt.Sprintf("%s=%s/%d", writerOutEnv, outDir, i),
		)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = cmd
	}
	var want []change.Hash
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
		b, err := os.ReadFile(fmt.Sprintf("%s/%d", outDir, i))
		if err != nil {
			t.Fatal(err)
		}
		tip, err := change.ParseHash(string(b))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, tip)
	}

	l := openStore(t, dataDir).Log(project, config)
	if got := heads(t, l); !slices.Equal(got, sorted(want...)) {
		t.Errorf("heads = %x\nwant    %x", got, sorted(want...))
	}
	files, err := os.ReadDir(findLogDir(t, dataDir))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if f.Name()[0] != '.' {
			n++
		}
	}
	if want := 1 + writers*chainLength; n != want {
		t.Errorf("%d Change files, want %d", n, want)
	}
}

func findLogDir(t *testing.T, dataDir string) string {
	t.Helper()
	return dataDir + "/store/logs/" + project.String() + "/" + config.String()
}

// TestWriterProcess is the body of one writer process; it does nothing in a
// normal test run.
func TestWriterProcess(t *testing.T) {
	dataDir := os.Getenv(writerEnv)
	if dataDir == "" {
		t.Skip("helper for TestConcurrentProcessesKeepEveryHead")
	}
	parent, err := change.ParseHash(os.Getenv(writerRootEnv))
	if err != nil {
		t.Fatal(err)
	}
	key := newKey(t)
	l := openStore(t, dataDir).Log(project, config)
	for i := 0; i < chainLength; i++ {
		c := newChange(t, key, strconv.Itoa(i), parent)
		if err := l.Put(c); err != nil {
			t.Fatal(err)
		}
		parent = c.Hash()
	}
	if err := os.WriteFile(os.Getenv(writerOutEnv), []byte(parent.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}
