package release_test

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/nd2204/kith/internal/release"
)

// TestDist checks a goreleaser dist directory against what this binary
// expects of a release. The release workflow runs it before publishing:
//
//	KITH_RELEASE_DIR=dist KITH_RELEASE_TAG=v1.2.3 go test ./internal/release -run TestDist
//
// A relative KITH_RELEASE_DIR is taken from the repository root. Without
// KITH_RELEASE_TAG (a snapshot build) the signature is not checked.
func TestDist(t *testing.T) {
	dir := os.Getenv("KITH_RELEASE_DIR")
	if dir == "" {
		t.Skip("KITH_RELEASE_DIR not set")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", dir) // relative to the repository root
	}
	sums, err := os.ReadFile(filepath.Join(dir, release.ChecksumsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range release.Targets {
		name := target.Archive()
		want, err := release.Checksum(sums, name)
		if err != nil {
			t.Error(err)
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)
			continue
		}
		if got := sha256.Sum256(body); string(got[:]) != string(want) {
			t.Errorf("%s: SHA-256 %x, checksums.txt says %x", name, got, want)
		}
	}

	tag := os.Getenv("KITH_RELEASE_TAG")
	if tag == "" {
		return
	}
	sig, err := os.ReadFile(filepath.Join(dir, release.SignatureFile))
	if err != nil {
		t.Fatal(err)
	}
	comment, err := release.Pinned.Verify(sums, sig)
	if err != nil {
		t.Fatalf("%s: %v (is MINISIGN_SECRET_KEY the key pinned in release.Pinned?)", release.SignatureFile, err)
	}
	if want := "kith " + tag; comment != want {
		t.Errorf("signed trusted comment %q, want %q", comment, want)
	}
}
