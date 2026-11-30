//go:build windows

package secretfile_test

import (
	"path/filepath"
	"testing"

	"github.com/nd2204/kith/internal/private"
	"github.com/nd2204/kith/internal/secretfile"
)

func TestSecretFileIsForTheUserOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "made", "upload.jks")
	s := mustWrite(t, t.TempDir(), secretfile.File{Path: path, Data: []byte("x")})
	defer s.Remove(func(string) {})
	for _, p := range []string{filepath.Dir(path), path} {
		if err := private.Check(p); err != nil {
			t.Error(err)
		}
	}
}
