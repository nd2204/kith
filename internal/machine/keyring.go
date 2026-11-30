package machine

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

// keyringService names kith's entries in the OS keyring.
const keyringService = "kith"

// OSKeyring is the operating system's keyring: Keychain via `security` on
// macOS, Secret Service over D-Bus on Linux, Credential Manager on Windows.
func OSKeyring() Keyring { return osKeyring{} }

type osKeyring struct{}

func (osKeyring) Get(account string) (string, error) {
	s, err := keyring.Get(keyringService, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrKeyNotFound
	}
	return s, err
}

func (osKeyring) Set(account, secret string) error {
	return keyring.Set(keyringService, account, secret)
}

// fileKeyring keeps each account's secret in <dir>/<account>.key, readable
// only by the user. It is the fallback when the OS keyring is unavailable.
type fileKeyring struct{ dir string }

func (k fileKeyring) path(account string) string {
	return filepath.Join(k.dir, account+".key")
}

func (k fileKeyring) Get(account string) (string, error) {
	b, err := os.ReadFile(k.path(account))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrKeyNotFound
	}
	return string(b), err
}

func (k fileKeyring) Set(account, secret string) error {
	return writeFileAtomic(k.path(account), []byte(secret), 0o600)
}
