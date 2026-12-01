package release

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Asset names every release carries besides the archives.
const (
	ChecksumsFile = "checksums.txt"
	SignatureFile = "checksums.txt.minisig"
)

// Target is an OS/arch pair a release builds, in GOOS/GOARCH terms.
type Target struct{ OS, Arch string }

// Targets are the builds of every release (PRD 17.1). Windows arm64 comes
// later.
var Targets = []Target{
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"},
}

// Archive is the asset holding the binary for t. The name carries no
// version, so releases/latest/download/<name> always resolves; it must
// match archives.name_template in .goreleaser.yaml.
func (t Target) Archive() string {
	ext := ".tar.gz"
	if t.OS == "windows" {
		ext = ".zip"
	}
	return "kith_" + t.OS + "_" + t.Arch + ext
}

// Checksum returns the SHA-256 that checksums (a checksums.txt) lists for
// the file name.
func Checksum(checksums []byte, name string) ([]byte, error) {
	var found []byte
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for sc.Scan() {
		sum, file, ok := strings.Cut(sc.Text(), "  ")
		if !ok || file != name {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("release: %s lists %s twice", ChecksumsFile, name)
		}
		b, err := hex.DecodeString(sum)
		if err != nil || len(b) != sha256.Size {
			return nil, fmt.Errorf("release: %s: bad SHA-256 for %s", ChecksumsFile, name)
		}
		found = b
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("release: %s does not list %s", ChecksumsFile, name)
	}
	return found, nil
}
