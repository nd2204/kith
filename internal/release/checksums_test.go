package release_test

import (
	"encoding/hex"
	"testing"

	"github.com/nd2204/kith/internal/release"
)

// As goreleaser writes it: lowercase hex, two spaces, file name.
const sums = `9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08  kith_darwin_arm64.tar.gz
60303ae22b998861bce3b28f33eec1be758a213c86c93c076dbe9f558c11c752  kith_windows_amd64.zip
`

func TestChecksumFindsFile(t *testing.T) {
	got, err := release.Checksum([]byte(sums), "kith_windows_amd64.zip")
	if err != nil {
		t.Fatal(err)
	}
	if want := "60303ae22b998861bce3b28f33eec1be758a213c86c93c076dbe9f558c11c752"; hex.EncodeToString(got) != want {
		t.Errorf("checksum = %x, want %s", got, want)
	}
}

func TestChecksumRejects(t *testing.T) {
	cases := map[string]struct{ sums, name string }{
		"missing file":     {sums, "kith_linux_amd64.tar.gz"},
		"name is a prefix": {sums, "kith_darwin_arm64"},
		"short hash":       {"9f86d081  kith_linux_amd64.tar.gz\n", "kith_linux_amd64.tar.gz"},
		"not hex":          {"zz86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08  kith_linux_amd64.tar.gz\n", "kith_linux_amd64.tar.gz"},
		"listed twice": {sums + "60303ae22b998861bce3b28f33eec1be758a213c86c93c076dbe9f558c11c752  kith_darwin_arm64.tar.gz\n",
			"kith_darwin_arm64.tar.gz"},
	}
	for name, c := range cases {
		if got, err := release.Checksum([]byte(c.sums), c.name); err == nil {
			t.Errorf("%s: got %x, want error", name, got)
		}
	}
}

func TestArchiveNames(t *testing.T) {
	want := map[release.Target]string{
		{OS: "darwin", Arch: "amd64"}:  "kith_darwin_amd64.tar.gz",
		{OS: "darwin", Arch: "arm64"}:  "kith_darwin_arm64.tar.gz",
		{OS: "linux", Arch: "amd64"}:   "kith_linux_amd64.tar.gz",
		{OS: "linux", Arch: "arm64"}:   "kith_linux_arm64.tar.gz",
		{OS: "windows", Arch: "amd64"}: "kith_windows_amd64.zip",
	}
	if len(release.Targets) != len(want) {
		t.Errorf("Targets = %v, want the %d of PRD 17.1", release.Targets, len(want))
	}
	for _, target := range release.Targets {
		if got := target.Archive(); got != want[target] {
			t.Errorf("%v.Archive() = %q, want %q", target, got, want[target])
		}
	}
}
