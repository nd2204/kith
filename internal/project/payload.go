package project

import (
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/nd2204/kith/internal/hlc"
)

// Payload encoding of a Project Change in format 1 (big-endian):
//
//	payload       = wall u64 | logical u32 | n u16 | op × n
//	op            = type u16 | len u32 | value
//	CreateProject = salt [16] | floor u16 | slug str
//	AddMember     = id [16] | flags u8 (bit 0: admin) | name str
//	AddMachine    = key [32] | member [16] | recipient str | name str
//	CreateEnvironment = config [16] | slug str
//	AddGrant      = config [16] | machine key [32]
//	CreateBranch  = config [16] | root config [16] | name str
//	ArchiveConfig = config [16]
//	UnarchiveConfig = config [16]
//	ArchiveProject, UnarchiveProject = (empty)
//	RaiseFormatFloor = floor u16
//	RevokeGrant   = config [16] | machine key [32]
//	str           = len u16 | UTF-8 bytes
//
// Every op type is known to every reader of format 1: a new op type comes
// with a new format (PRD 14.1), so an unknown type, a short value or trailing
// bytes make the payload malformed.
const (
	opCreateProject     uint16 = 1
	opAddMember         uint16 = 2
	opAddMachine        uint16 = 3
	opCreateEnvironment uint16 = 4
	opAddGrant          uint16 = 5
	opCreateBranch      uint16 = 6
	opArchiveConfig     uint16 = 7
	opUnarchiveConfig   uint16 = 8
	opArchiveProject    uint16 = 9
	opUnarchiveProject  uint16 = 10
	opRaiseFormatFloor  uint16 = 11
	opRevokeGrant       uint16 = 12
)

type payload struct {
	clock hlc.Clock
	ops   []Op
}

func encodePayload(p payload) ([]byte, error) {
	if len(p.ops) > math.MaxUint16 {
		return nil, errors.New("too many ops in one change")
	}
	b := binary.BigEndian.AppendUint64(nil, p.clock.Wall)
	b = binary.BigEndian.AppendUint32(b, p.clock.Logical)
	b = binary.BigEndian.AppendUint16(b, uint16(len(p.ops)))
	for _, op := range p.ops {
		var w writer
		var typ uint16
		switch op := op.(type) {
		case CreateProject:
			typ = opCreateProject
			w.raw(op.Salt[:])
			w.u16(op.FormatFloor)
			w.str(op.Slug)
		case AddMember:
			typ = opAddMember
			w.raw(op.ID[:])
			var flags byte
			if op.Admin {
				flags |= 1
			}
			w.raw([]byte{flags})
			w.str(op.Name)
		case AddMachine:
			typ = opAddMachine
			if len(op.Key) != ed25519.PublicKeySize {
				return nil, errors.New("machine key must be an Ed25519 public key")
			}
			w.raw(op.Key)
			w.raw(op.Member[:])
			w.str(op.Recipient)
			w.str(op.Name)
		case CreateEnvironment:
			typ = opCreateEnvironment
			w.raw(op.Config[:])
			w.str(op.Slug)
		case AddGrant:
			typ = opAddGrant
			if len(op.Machine) != ed25519.PublicKeySize {
				return nil, errors.New("grant machine must be an Ed25519 public key")
			}
			w.raw(op.Config[:])
			w.raw(op.Machine)
		case RevokeGrant:
			typ = opRevokeGrant
			if len(op.Machine) != ed25519.PublicKeySize {
				return nil, errors.New("revoked machine must be an Ed25519 public key")
			}
			w.raw(op.Config[:])
			w.raw(op.Machine)
		case CreateBranch:
			typ = opCreateBranch
			w.raw(op.Config[:])
			w.raw(op.Root[:])
			w.str(op.Name)
		case ArchiveConfig:
			typ = opArchiveConfig
			w.raw(op.Config[:])
		case UnarchiveConfig:
			typ = opUnarchiveConfig
			w.raw(op.Config[:])
		case ArchiveProject:
			typ = opArchiveProject
		case UnarchiveProject:
			typ = opUnarchiveProject
		case RaiseFormatFloor:
			typ = opRaiseFormatFloor
			w.u16(op.Floor)
		default:
			return nil, fmt.Errorf("unknown op %T", op)
		}
		if w.err != nil {
			return nil, w.err
		}
		b = binary.BigEndian.AppendUint16(b, typ)
		b = binary.BigEndian.AppendUint32(b, uint32(len(w.b)))
		b = append(b, w.b...)
	}
	return b, nil
}

var errMalformed = errors.New("malformed payload")

func decodePayload(b []byte) (payload, error) {
	r := reader{b: b}
	p := payload{clock: hlc.Clock{Wall: r.u64(), Logical: r.u32()}}
	n := int(r.u16())
	for i := 0; i < n && r.err == nil; i++ {
		typ := r.u16()
		v := reader{b: r.bytes(int(r.u32()))}
		var op Op
		switch typ {
		case opCreateProject:
			var o CreateProject
			copy(o.Salt[:], v.bytes(len(o.Salt)))
			o.FormatFloor = v.u16()
			o.Slug = v.str()
			op = o
		case opAddMember:
			var o AddMember
			copy(o.ID[:], v.bytes(len(o.ID)))
			flags := v.bytes(1)
			o.Admin = len(flags) == 1 && flags[0]&1 != 0
			o.Name = v.str()
			op = o
		case opAddMachine:
			var o AddMachine
			o.Key = ed25519.PublicKey(append([]byte(nil), v.bytes(ed25519.PublicKeySize)...))
			copy(o.Member[:], v.bytes(len(o.Member)))
			o.Recipient = v.str()
			o.Name = v.str()
			op = o
		case opCreateEnvironment:
			var o CreateEnvironment
			copy(o.Config[:], v.bytes(len(o.Config)))
			o.Slug = v.str()
			op = o
		case opAddGrant:
			var o AddGrant
			copy(o.Config[:], v.bytes(len(o.Config)))
			o.Machine = ed25519.PublicKey(append([]byte(nil), v.bytes(ed25519.PublicKeySize)...))
			op = o
		case opRevokeGrant:
			var o RevokeGrant
			copy(o.Config[:], v.bytes(len(o.Config)))
			o.Machine = ed25519.PublicKey(append([]byte(nil), v.bytes(ed25519.PublicKeySize)...))
			op = o
		case opCreateBranch:
			var o CreateBranch
			copy(o.Config[:], v.bytes(len(o.Config)))
			copy(o.Root[:], v.bytes(len(o.Root)))
			o.Name = v.str()
			op = o
		case opArchiveConfig:
			var o ArchiveConfig
			copy(o.Config[:], v.bytes(len(o.Config)))
			op = o
		case opUnarchiveConfig:
			var o UnarchiveConfig
			copy(o.Config[:], v.bytes(len(o.Config)))
			op = o
		case opArchiveProject:
			op = ArchiveProject{}
		case opUnarchiveProject:
			op = UnarchiveProject{}
		case opRaiseFormatFloor:
			op = RaiseFormatFloor{Floor: v.u16()}
		default:
			return payload{}, fmt.Errorf("%w: unknown op type %d", errMalformed, typ)
		}
		if v.err != nil || len(v.b) != 0 {
			return payload{}, fmt.Errorf("%w: bad op of type %d", errMalformed, typ)
		}
		p.ops = append(p.ops, op)
	}
	if r.err != nil || len(r.b) != 0 {
		return payload{}, errMalformed
	}
	return p, nil
}

type writer struct {
	b   []byte
	err error
}

func (w *writer) raw(b []byte) { w.b = append(w.b, b...) }

func (w *writer) u16(v uint16) { w.b = binary.BigEndian.AppendUint16(w.b, v) }

func (w *writer) str(s string) {
	if len(s) > math.MaxUint16 {
		w.err = errors.New("string too long")
		return
	}
	w.u16(uint16(len(s)))
	w.b = append(w.b, s...)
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

func (r *reader) u64() uint64 {
	if v := r.bytes(8); v != nil {
		return binary.BigEndian.Uint64(v)
	}
	return 0
}

func (r *reader) str() string { return string(r.bytes(int(r.u16()))) }
