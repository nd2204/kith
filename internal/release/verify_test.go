package release_test

import (
	"bytes"
	"crypto/rand"
	"io"
	"strings"
	"testing"

	"aead.dev/minisign"

	"github.com/nd2204/kith/internal/release"
)

type signer struct {
	pub  minisign.PublicKey
	priv minisign.PrivateKey
}

func newSigner(t *testing.T) signer {
	t.Helper()
	pub, priv, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return signer{pub, priv}
}

func (s signer) sign(msg []byte, trusted string) []byte {
	return minisign.SignWithComments(s.priv, msg, trusted, "signature from kith release key")
}

func keysOf(active, backup signer) release.Keys {
	return release.Keys{Active: active.pub.String(), Backup: backup.pub.String()}
}

func TestVerifyAcceptsEitherPinnedKey(t *testing.T) {
	active, backup := newSigner(t), newSigner(t)
	keys := keysOf(active, backup)
	sums := []byte("abc  kith_linux_amd64.tar.gz\n")

	for name, s := range map[string]signer{"active": active, "backup": backup} {
		comment, err := keys.Verify(sums, s.sign(sums, "kith v1.2.3"))
		if err != nil {
			t.Fatalf("%s key: %v", name, err)
		}
		if comment != "kith v1.2.3" {
			t.Errorf("%s key: trusted comment = %q", name, comment)
		}
	}
}

// The minisign CLI signs a BLAKE2b hash of the file ("ED"), not the file.
func TestVerifyAcceptsPrehashedSignature(t *testing.T) {
	active, backup := newSigner(t), newSigner(t)
	sums := []byte("abc  kith_linux_amd64.tar.gz\n")
	r := minisign.NewReader(bytes.NewReader(sums))
	io.Copy(io.Discard, r)
	sig := r.SignWithComments(active.priv, "kith v1.2.3", "signature from minisign secret key")
	if !strings.HasPrefix(strings.Split(string(sig), "\n")[1], "RU") {
		t.Fatalf("not a prehashed signature:\n%s", sig)
	}

	if _, err := keysOf(active, backup).Verify(sums, sig); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRejects(t *testing.T) {
	active, backup, stranger := newSigner(t), newSigner(t), newSigner(t)
	keys := keysOf(active, backup)
	sums := []byte("abc  kith_linux_amd64.tar.gz\n")
	good := string(active.sign(sums, "kith v1.2.3"))

	cases := map[string]struct {
		msg []byte
		sig string
	}{
		"unpinned key":     {sums, string(stranger.sign(sums, "kith v1.2.3"))},
		"tampered message": {[]byte("abd  kith_linux_amd64.tar.gz\n"), good},
		"tampered trusted comment": {sums,
			strings.Replace(good, "trusted comment: kith v1.2.3", "trusted comment: kith v9.9.9", 1)},
		"empty signature":   {sums, ""},
		"garbage signature": {sums, "not a minisign signature\n"},
	}
	for name, c := range cases {
		if _, err := keys.Verify(c.msg, []byte(c.sig)); err == nil {
			t.Errorf("%s: verified, want error", name)
		}
	}
}

func TestPinnedKeysParse(t *testing.T) {
	for name, k := range map[string]string{"active": release.Pinned.Active, "backup": release.Pinned.Backup} {
		var pub minisign.PublicKey
		if err := pub.UnmarshalText([]byte(k)); err != nil {
			t.Errorf("%s pinned key %q: %v", name, k, err)
		}
	}
	if release.Pinned.Active == release.Pinned.Backup {
		t.Error("active and backup pinned keys are the same key")
	}
}
