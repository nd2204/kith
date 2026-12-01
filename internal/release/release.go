// Package release knows what a kith release is: the minisign public keys
// every binary pins, how checksums.txt is signed and laid out, and what the
// archives are called. `kith self-update` and the release pipeline's own
// checks build on it; install.sh and install.ps1 pin the same keys.
package release

import (
	"errors"
	"fmt"

	"aead.dev/minisign"
)

// Keys is a pair of minisign public keys, in the one-line base64 form
// `minisign -G` writes as the second line of a .pub file (ADR 0007).
type Keys struct {
	// Active signs every release; its private key lives in the
	// MINISIGN_SECRET_KEY secret of GitHub Actions.
	Active string
	// Backup is kept offline and never enters CI. It signs only the release
	// that pins a new pair after Active is lost or leaked.
	Backup string
}

// Pinned are the keys this binary trusts. Rotating them takes a release
// signed by a key the previous binaries pin.
var Pinned = Keys{
	Active: "RWSLS5t4jQIP7Sepnlq38z8z0L0NEgp50jRpFIQ6ZmzBIpvMULl9ZakL",
	Backup: "RWT+DZdDJyLWk+CUFqp5DzyNezzZe+lK6A3vzFhjiEiYSEa5fqQb4dLx",
}

// ErrBadSignature reports a signature that no pinned key made over the
// message.
var ErrBadSignature = errors.New("release: signature does not verify with a pinned key")

// Verify checks that sig, the contents of a .minisig file, signs msg with
// either key, and returns the signed trusted comment ("kith vX.Y.Z" for a
// release's checksums.txt).
func (k Keys) Verify(msg, sig []byte) (trustedComment string, err error) {
	var s minisign.Signature
	if err := s.UnmarshalText(sig); err != nil {
		return "", fmt.Errorf("release: reading signature: %w", err)
	}
	for _, text := range []string{k.Active, k.Backup} {
		var pub minisign.PublicKey
		if err := pub.UnmarshalText([]byte(text)); err != nil {
			return "", fmt.Errorf("release: pinned key %q: %w", text, err)
		}
		if minisign.Verify(pub, msg, sig) {
			return s.TrustedComment, nil
		}
	}
	return "", ErrBadSignature
}
