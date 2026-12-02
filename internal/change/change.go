// Package change is the frame every kith log is built from: a Change is a
// header, a body and the author's signature (PRD 12.2, 14.1; ADR 0003, 0008).
//
// The header is kept as the exact bytes it arrived in and is never rebuilt
// from parsed fields, so a reader that does not understand some of it still
// checks the same hash and signature as the writer. The body is opaque here:
// nonce and ciphertext for a Config Change, plain payload for a Project
// Change.
//
// Encoding (big-endian), fixed for kith 1.x:
//
//	header    = format u16 | project [16] | config [16] | epoch u32
//	            | author [32] | n u16 | parents n×[32] (strictly ascending)
//	            | extLen u32 | extensions extLen bytes
//	extension = type u16 | flags u8 (bit 0: critical) | len u32 | value
//	envelope  = headerLen u32 | header | bodyLen u32 | body | signature [64]
//
// hash = SHA-256(header ‖ body); the signature is Ed25519 over
// prefix ‖ hash, where prefix is "kith/change/v1" for a Config Change and
// "kith/project-change/v1" for a Project Change (config id all zero).
package change

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
)

// MaxFormat is the highest format this kith reads and writes.
const MaxFormat = 1

// ErrFormatTooNew means a Project's Format floor is above MaxFormat: this
// kith may still read the Project, but must not write to it (PRD 14.2).
var ErrFormatTooNew = errors.New("this kith is too old to write to the Project; run `kith self-update`")

// Writable reports whether this kith may write a Change at format, the
// Format floor of its Project.
func Writable(format uint16) error {
	if format > MaxFormat {
		return fmt.Errorf("%w (the Project's format floor is %d; this kith writes up to format %d)", ErrFormatTooNew, format, MaxFormat)
	}
	return nil
}

// Domain-separation prefixes for the signature. They version the hash and
// signature frame and stay fixed for kith 1.x (PRD 14.1).
const (
	configPrefix  = "kith/change/v1"
	projectPrefix = "kith/project-change/v1"
)

// ProjectID is a Project's random 128-bit id.
type ProjectID [16]byte

func (id ProjectID) String() string { return hex.EncodeToString(id[:]) }

// ConfigID is a Config's random 128-bit id. The zero ConfigID names the
// Project log.
type ConfigID [16]byte

func (id ConfigID) String() string { return hex.EncodeToString(id[:]) }

// IsZero reports whether id is the zero ConfigID, the Project log's.
func (id ConfigID) IsZero() bool { return id == ConfigID{} }

// Hash identifies a Change.
type Hash [sha256.Size]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

// ParseHash reads the 64-hex-digit text form of a Hash.
func ParseHash(s string) (Hash, error) {
	var h Hash
	if len(s) != 2*len(h) {
		return h, fmt.Errorf("bad hash %q", s)
	}
	if _, err := hex.Decode(h[:], []byte(s)); err != nil {
		return h, fmt.Errorf("bad hash %q", s)
	}
	return h, nil
}

// Extension is one TLV in the header's extension area.
type Extension struct {
	Type uint16
	// Critical means a reader that does not know Type cannot read the Change.
	Critical bool
	Value    []byte
}

// Header holds the parsed fields of a Change header.
type Header struct {
	Format  uint16
	Project ProjectID
	// Config is zero for a Change in the Project log.
	Config ConfigID
	// Epoch is the data key epoch; always 0 in the Project log.
	Epoch uint32
	// Author is the signing Machine's Ed25519 public key. New fills it in.
	Author ed25519.PublicKey
	// Parents are the heads the author had seen.
	Parents    []Hash
	Extensions []Extension
}

// Change is a decoded, signature-checked Change. The zero Change is not
// valid.
type Change struct {
	header []byte
	body   []byte
	sig    []byte
	parsed Header
	hash   Hash
}

// Hash returns the Change's hash.
func (c Change) Hash() Hash { return c.hash }

// Header returns the parsed header. Callers must not modify its slices.
func (c Change) Header() Header { return c.parsed }

// HeaderBytes returns the header exactly as signed: the AAD of a Config
// Change's payload.
func (c Change) HeaderBytes() []byte { return c.header }

// Body returns the nonce and ciphertext of a Config Change, or the payload of
// a Project Change.
func (c Change) Body() []byte { return c.body }

// IsProject reports whether the Change belongs to a Project log.
func (c Change) IsProject() bool { return c.parsed.Config.IsZero() }

// ExtRecipients is the extension of a key Change listing the Machines its
// data keys are wrapped to (PRD 12.2): their Ed25519 public keys, 32 bytes
// each, ascending. It is not critical: a reader that ignores it only loses
// track of who already holds the keys, and wraps them again.
const ExtRecipients uint16 = 1

// ExtEpoch marks a key Change that rotates the Config's data key (PRD 9.6,
// 12.6): its value is the new epoch, u32. Every Machine of the Config reads
// it without opening the age file, to tell which Changes a revoked Machine
// wrote after its revocation and whether a key is still exposed. It is not
// critical: a reader that ignores it still reads every epoch's key.
const ExtEpoch uint16 = 2

// knownExtensions lists the extension types this kith understands.
var knownExtensions = map[uint16]bool{ExtRecipients: true, ExtEpoch: true}

// Readable reports whether this kith understands the Change: its format is
// one it reads and it carries no critical extension of an unknown type. An
// unreadable Change still has a valid hash and signature; it is stored and
// replicated but contributes nothing to state (PRD 14.3).
func (c Change) Readable() bool {
	if c.parsed.Format > MaxFormat {
		return false
	}
	for _, e := range c.parsed.Extensions {
		if e.Critical && !knownExtensions[e.Type] {
			return false
		}
	}
	return true
}

// Bytes returns the envelope: what is stored on disk and sent to peers.
func (c Change) Bytes() []byte {
	b := make([]byte, 0, 4+len(c.header)+4+len(c.body)+len(c.sig))
	b = binary.BigEndian.AppendUint32(b, uint32(len(c.header)))
	b = append(b, c.header...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(c.body)))
	b = append(b, c.body...)
	return append(b, c.sig...)
}

// New builds a Change from h and body and signs it with key. The author is
// key's public half, whatever h.Author holds; parents are sorted and
// deduplicated.
func New(h Header, body []byte, key ed25519.PrivateKey) (Change, error) {
	return NewSealed(h, key, func([]byte) ([]byte, error) { return body, nil })
}

// NewSealed is New for a body that depends on the header: seal receives the
// exact header bytes that will be signed (the AAD of a Config Change's
// payload) and returns the body.
func NewSealed(h Header, key ed25519.PrivateKey, seal func(header []byte) ([]byte, error)) (Change, error) {
	h.Author = key.Public().(ed25519.PublicKey)
	h.Parents = slices.Clone(h.Parents)
	slices.SortFunc(h.Parents, func(a, b Hash) int { return bytes.Compare(a[:], b[:]) })
	h.Parents = slices.Compact(h.Parents)
	header, err := encodeHeader(h)
	if err != nil {
		return Change{}, err
	}
	body, err := seal(slices.Clone(header))
	if err != nil {
		return Change{}, err
	}
	c := Change{header: header, body: slices.Clone(body)}
	c.hash = hashOf(c.header, c.body)
	c.sig = ed25519.Sign(key, signedMessage(h.Config.IsZero(), c.hash))
	// Decode the bytes just built, so New and Decode agree on every rule.
	return Decode(c.Bytes())
}

// Decode parses an envelope and checks its hash and signature. It needs no
// key and no log: a Change it accepts is authentic, but may still be
// rejected later on permission or decryption grounds.
func Decode(b []byte) (Change, error) {
	r := reader{b: b}
	header := r.bytes(int(r.u32()))
	body := r.bytes(int(r.u32()))
	sig := r.bytes(ed25519.SignatureSize)
	if r.err != nil || len(r.b) != 0 {
		return Change{}, errors.New("malformed change: bad envelope")
	}
	h, err := parseHeader(header)
	if err != nil {
		return Change{}, err
	}
	c := Change{
		header: slices.Clone(header),
		body:   slices.Clone(body),
		sig:    slices.Clone(sig),
		parsed: h,
	}
	c.hash = hashOf(c.header, c.body)
	if !ed25519.Verify(h.Author, signedMessage(c.IsProject(), c.hash), c.sig) {
		return Change{}, fmt.Errorf("change %s: bad signature", c.hash)
	}
	return c, nil
}

func hashOf(header, body []byte) Hash {
	d := sha256.New()
	d.Write(header)
	d.Write(body)
	return Hash(d.Sum(nil))
}

func signedMessage(project bool, h Hash) []byte {
	prefix := configPrefix
	if project {
		prefix = projectPrefix
	}
	return append([]byte(prefix), h[:]...)
}

func encodeHeader(h Header) ([]byte, error) {
	if h.Format == 0 {
		return nil, errors.New("change format must be at least 1")
	}
	if h.Config.IsZero() && h.Epoch != 0 {
		return nil, errors.New("a Project Change has no data key epoch")
	}
	if len(h.Parents) > 0xffff {
		return nil, errors.New("too many parents")
	}
	var ext []byte
	for _, e := range h.Extensions {
		ext = binary.BigEndian.AppendUint16(ext, e.Type)
		var flags byte
		if e.Critical {
			flags |= 1
		}
		ext = append(ext, flags)
		ext = binary.BigEndian.AppendUint32(ext, uint32(len(e.Value)))
		ext = append(ext, e.Value...)
	}
	b := binary.BigEndian.AppendUint16(nil, h.Format)
	b = append(b, h.Project[:]...)
	b = append(b, h.Config[:]...)
	b = binary.BigEndian.AppendUint32(b, h.Epoch)
	b = append(b, h.Author...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(h.Parents)))
	for _, p := range h.Parents {
		b = append(b, p[:]...)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(ext)))
	return append(b, ext...), nil
}

func parseHeader(b []byte) (Header, error) {
	var h Header
	r := reader{b: b}
	h.Format = r.u16()
	copy(h.Project[:], r.bytes(len(h.Project)))
	copy(h.Config[:], r.bytes(len(h.Config)))
	h.Epoch = r.u32()
	h.Author = slices.Clone(r.bytes(ed25519.PublicKeySize))
	n := int(r.u16())
	for i := 0; i < n && r.err == nil; i++ {
		var p Hash
		copy(p[:], r.bytes(len(p)))
		h.Parents = append(h.Parents, p)
	}
	ext := reader{b: r.bytes(int(r.u32()))}
	if r.err != nil || len(r.b) != 0 {
		return Header{}, errors.New("malformed change: bad header")
	}
	for len(ext.b) > 0 && ext.err == nil {
		var e Extension
		e.Type = ext.u16()
		e.Critical = ext.byte()&1 != 0 // other flag bits are reserved
		e.Value = slices.Clone(ext.bytes(int(ext.u32())))
		h.Extensions = append(h.Extensions, e)
	}
	if ext.err != nil {
		return Header{}, errors.New("malformed change: bad extension")
	}
	if h.Format == 0 {
		return Header{}, errors.New("malformed change: format 0")
	}
	if h.Config.IsZero() && h.Epoch != 0 {
		return Header{}, errors.New("malformed change: epoch in a Project Change")
	}
	for i := 1; i < len(h.Parents); i++ {
		if bytes.Compare(h.Parents[i-1][:], h.Parents[i][:]) >= 0 {
			return Header{}, errors.New("malformed change: parents not strictly ascending")
		}
	}
	return h, nil
}

// reader consumes big-endian fields; after the first short read every call
// returns zero values and err is set.
type reader struct {
	b   []byte
	err error
}

func (r *reader) bytes(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errors.New("short read")
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) byte() byte {
	if v := r.bytes(1); v != nil {
		return v[0]
	}
	return 0
}

func (r *reader) u16() uint16 {
	if v := r.bytes(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}
	return 0
}

func (r *reader) u32() uint32 {
	if v := r.bytes(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}
