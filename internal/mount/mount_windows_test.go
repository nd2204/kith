//go:build windows

package mount_test

import (
	"path/filepath"
	"testing"

	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/mount"
	"github.com/nd2204/kith/internal/private"
)

func TestMountIsForTheUserOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kith")
	m, err := mount.Create(dir, kvfile.JSON)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Remove()
	if err := m.Write(map[string]string{"A": "1"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, m.Path} {
		if err := private.Check(p); err != nil {
			t.Error(err)
		}
	}
}
