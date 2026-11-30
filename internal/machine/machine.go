// Package machine owns this computer's identity as a kith Machine: its key
// pair, display name and fingerprint (PRD 9.1, 10.1, 10.8; ADR 0002).
//
// The private key lives in a Keyring. The public half and the name live in
// machine.json under kith's data dir.
package machine

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"filippo.io/age"
)

// Keyring stores secrets outside kith's data dir, keyed by account.
type Keyring interface {
	// Get returns ErrKeyNotFound when the account holds nothing.
	Get(account string) (string, error)
	Set(account, secret string) error
}

// ErrKeyNotFound is what a Keyring returns for an account it does not hold.
var ErrKeyNotFound = errors.New("key not found")

// keyAccount is the Keyring account that holds the Machine's private key.
const keyAccount = "machine"

// Fingerprint identifies a Machine: SHA-256 of its Ed25519 public key. Its
// text form is 64 lowercase hex digits; a Machine can be referred to by a
// prefix of at least 8 of them (PRD 10.8).
type Fingerprint [sha256.Size]byte

func (f Fingerprint) String() string { return hex.EncodeToString(f[:]) }

// Machine is the public identity of this computer.
type Machine struct {
	Name        string
	Fingerprint Fingerprint
	// SigningKey signs every Change and backs the mTLS certificate.
	SigningKey ed25519.PublicKey
	// Recipient receives Config data keys wrapped as age stanzas.
	Recipient *age.X25519Recipient
}

func newMachine(name string, signing ed25519.PublicKey, recipient *age.X25519Recipient) Machine {
	return Machine{
		Name:        name,
		Fingerprint: sha256.Sum256(signing),
		SigningKey:  signing,
		Recipient:   recipient,
	}
}

// InitOptions configures Init.
type InitOptions struct {
	// Name is the Machine's display name; empty means Slugify(Hostname).
	Name     string
	Hostname string
}

// InitResult reports what Init did.
type InitResult struct {
	Machine Machine
	// Created is false when the Machine already existed and nothing changed.
	Created bool
	// KeyFile is set when the Keyring failed and the new private key went to
	// a file instead.
	KeyFile *KeyFileFallback
}

// KeyFileFallback says where the private key went and why.
type KeyFileFallback struct {
	Path   string
	Reason error
}

// Where the private key is stored, as recorded in machine.json.
const (
	storageKeyring = "keyring"
	storageFile    = "file"
)

// Init makes this computer a Machine: it generates the key pair, stores the
// private half in kr and records the public half and name in dataDir.
//
// If dataDir already records a Machine, Init returns it unchanged.
func Init(dataDir string, kr Keyring, opts InitOptions) (InitResult, error) {
	switch m, err := readState(dataDir); {
	case err == nil:
		if opts.Name != "" && opts.Name != m.Name {
			return InitResult{}, fmt.Errorf("machine already initialized as %q; rename it with `kith machines rename`", m.Name)
		}
		return InitResult{Machine: m}, nil
	case !errors.Is(err, os.ErrNotExist):
		return InitResult{}, err
	}

	name := opts.Name
	if name == "" {
		name = Slugify(opts.Hostname)
	}
	if err := ValidateName(name); err != nil {
		return InitResult{}, err
	}

	signingPub, signingPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return InitResult{}, err
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return InitResult{}, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return InitResult{}, err
	}

	res := InitResult{Machine: newMachine(name, signingPub, identity.Recipient()), Created: true}
	secret := encodePrivateKey(identity, signingPriv)
	storage := storageKeyring
	if err := kr.Set(keyAccount, secret); err != nil {
		fk := fileKeyring{dir: dataDir}
		if ferr := fk.Set(keyAccount, secret); ferr != nil {
			return InitResult{}, errors.Join(err, ferr)
		}
		storage = storageFile
		res.KeyFile = &KeyFileFallback{Path: fk.path(keyAccount), Reason: err}
	}

	if err := writeState(dataDir, res.Machine, storage); err != nil {
		return InitResult{}, err
	}
	return res, nil
}

const stateFile = "machine.json"

type state struct {
	Name       string `json:"name"`
	SigningKey string `json:"signing_key"`
	Recipient  string `json:"recipient"`
	KeyStorage string `json:"key_storage"`
}

func writeState(dataDir string, m Machine, keyStorage string) error {
	b, err := json.MarshalIndent(state{
		Name:       m.Name,
		SigningKey: hex.EncodeToString(m.SigningKey),
		Recipient:  m.Recipient.String(),
		KeyStorage: keyStorage,
	}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dataDir, stateFile), append(b, '\n'), 0o600)
}

// readState loads the Machine recorded in dataDir. It returns an error
// wrapping os.ErrNotExist when there is none.
func readState(dataDir string) (Machine, error) {
	path := filepath.Join(dataDir, stateFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return Machine{}, err
	}
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		return Machine{}, fmt.Errorf("read %s: %w", path, err)
	}
	signing, err := hex.DecodeString(st.SigningKey)
	if err != nil || len(signing) != ed25519.PublicKeySize {
		return Machine{}, fmt.Errorf("read %s: bad signing_key", path)
	}
	recipient, err := age.ParseX25519Recipient(st.Recipient)
	if err != nil {
		return Machine{}, fmt.Errorf("read %s: bad recipient: %w", path, err)
	}
	return newMachine(st.Name, signing, recipient), nil
}

// writeFileAtomic writes via a temp file and rename, so readers never see a
// half-written file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// encodePrivateKey serialises both private keys as one Keyring secret.
func encodePrivateKey(identity *age.X25519Identity, signing ed25519.PrivateKey) string {
	return "kith-machine-key/1\n" + identity.String() + "\n" + hex.EncodeToString(signing.Seed()) + "\n"
}
