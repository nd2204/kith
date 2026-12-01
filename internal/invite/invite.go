// Package invite is the Invite of PRD 10.2: the code an Admin hands a new
// computer, and the ledger of codes this Machine has issued.
//
// A code tells the new computer where the Admin's Agent is and which key
// it must prove, so the join cannot be steered to another Machine. It also
// carries a random secret: the Agent lets a stranger file a join request
// only with the secret of an Invite it issued, still live, for the Project
// asked for. The ledger keeps only a hash of each secret.
//
// A code is "kith_" then, in lowercase unpadded base32 (PRD 22):
//
//	version u8 (1) | project [16] | admin fingerprint [32] | secret [16] |
//	port u16 | host len u8 | host | check [4]
//
// big-endian, where check is the first four bytes of SHA-256 over what
// comes before it, to catch a code cut short or mistyped.
package invite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/machine"
)

// Version is the code version this kith writes and reads.
const Version = 1

const prefix = "kith_"

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

// ErrNewerVersion means the code comes from a newer kith.
var ErrNewerVersion = errors.New("invite was made by a newer kith; run `kith self-update`")

// Secret proves a join request comes from someone handed the Invite.
type Secret [16]byte

// NewSecret returns a fresh random Secret.
func NewSecret() Secret {
	var s Secret
	rand.Read(s[:])
	return s
}

// Code is what an Invite tells the new computer.
type Code struct {
	Project change.ProjectID
	// Admin is the fingerprint of the Admin's Machine, which the joining
	// computer checks the Agent's certificate against.
	Admin  machine.Fingerprint
	Secret Secret
	// Host and Port reach the Admin's Agent: its MagicDNS name on the
	// tailnet, and the port it listens on.
	Host string
	Port uint16
}

// Addr is the host:port to dial.
func (c Code) Addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port))) }

// String encodes c as a code of the current Version.
func (c Code) String() string { return encode(Version, c) }

func encode(version byte, c Code) string {
	b := []byte{version}
	b = append(b, c.Project[:]...)
	b = append(b, c.Admin[:]...)
	b = append(b, c.Secret[:]...)
	b = binary.BigEndian.AppendUint16(b, c.Port)
	b = append(b, byte(len(c.Host)))
	b = append(b, c.Host...)
	sum := sha256.Sum256(b)
	b = append(b, sum[:4]...)
	return prefix + strings.ToLower(enc.EncodeToString(b))
}

// Parse decodes a code, ignoring surrounding space.
func Parse(s string) (Code, error) {
	var c Code
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, prefix) {
		return c, errors.New("not a kith invite: it should start with " + prefix)
	}
	b, err := enc.DecodeString(strings.ToUpper(strings.TrimPrefix(s, prefix)))
	if err != nil || len(b) < 5 {
		return c, errors.New("damaged invite: copy it again in full")
	}
	body, check := b[:len(b)-4], b[len(b)-4:]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:4], check) {
		return c, errors.New("damaged invite: copy it again in full")
	}
	if body[0] > Version {
		return c, ErrNewerVersion
	}
	if body[0] != Version {
		return c, fmt.Errorf("unknown invite version %d", body[0])
	}
	body = body[1:]
	fixed := len(c.Project) + len(c.Admin) + len(c.Secret) + 3
	if len(body) < fixed || len(body) != fixed+int(body[fixed-1]) {
		return c, errors.New("damaged invite: wrong length")
	}
	body = body[copy(c.Project[:], body):]
	body = body[copy(c.Admin[:], body):]
	body = body[copy(c.Secret[:], body):]
	c.Port = binary.BigEndian.Uint16(body)
	c.Host = string(body[3:])
	if c.Host == "" || c.Port == 0 {
		return c, errors.New("damaged invite: no address")
	}
	return c, nil
}
