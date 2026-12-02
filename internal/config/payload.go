package config

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
)

// Op types of a value Change in format 1. A new type comes with a new
// format, so an unknown type makes the payload malformed.
const (
	opSet      uint16 = 1
	opUnset    uint16 = 2
	opFlag     uint16 = 3
	opUnflag   uint16 = 4
	opRollback uint16 = 5
	opReapply  uint16 = 6
)

func encodeClock(c hlc.Clock) []byte {
	b := binary.BigEndian.AppendUint64(nil, c.Wall)
	return binary.BigEndian.AppendUint32(b, c.Logical)
}

func decodeClock(r *reader) hlc.Clock { return hlc.Clock{Wall: r.u64(), Logical: r.u32()} }

func encodePayload(clock hlc.Clock, ops []Op) ([]byte, error) {
	b := encodeClock(clock)
	b = binary.BigEndian.AppendUint16(b, uint16(len(ops)))
	for _, op := range ops {
		var w writer
		var typ uint16
		switch op := op.(type) {
		case Set:
			typ = opSet
			w.str(op.Key)
			w.u32(uint32(len(op.Value)))
			w.raw([]byte(op.Value))
		case Unset:
			typ = opUnset
			w.str(op.Key)
		case Flag:
			typ = opFlag
			w.str(op.Key)
		case Unflag:
			typ = opUnflag
			w.str(op.Key)
		case Rollback:
			typ = opRollback
			w.u16(uint16(len(op.To)))
			for _, h := range op.To {
				w.raw(h[:])
			}
		case Reapply:
			typ = opReapply
			w.raw(op.Of[:])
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

func decodePayload(b []byte) (hlc.Clock, []Op, error) {
	r := reader{b: b}
	clock := decodeClock(&r)
	n := int(r.u16())
	var ops []Op
	for i := 0; i < n && r.err == nil; i++ {
		typ := r.u16()
		v := reader{b: r.bytes(int(r.u32()))}
		var op Op
		switch typ {
		case opSet:
			key := v.str()
			op = Set{Key: key, Value: string(v.bytes(int(v.u32())))}
		case opUnset:
			op = Unset{Key: v.str()}
		case opFlag:
			op = Flag{Key: v.str()}
		case opUnflag:
			op = Unflag{Key: v.str()}
		case opRollback:
			var r Rollback
			for n := int(v.u16()); n > 0 && v.err == nil; n-- {
				r.To = append(r.To, v.hash())
			}
			op = r
		case opReapply:
			op = Reapply{Of: v.hash()}
		default:
			return hlc.Clock{}, nil, fmt.Errorf("%w: unknown op type %d", errMalformed, typ)
		}
		if v.err != nil || len(v.b) != 0 {
			return hlc.Clock{}, nil, fmt.Errorf("%w: bad op of type %d", errMalformed, typ)
		}
		ops = append(ops, op)
	}
	if r.err != nil || len(r.b) != 0 {
		return hlc.Clock{}, nil, errMalformed
	}
	return clock, ops, nil
}

type writer struct {
	b   []byte
	err error
}

func (w *writer) raw(b []byte) { w.b = append(w.b, b...) }

func (w *writer) u16(v uint16) { w.b = binary.BigEndian.AppendUint16(w.b, v) }

func (w *writer) u32(v uint32) { w.b = binary.BigEndian.AppendUint32(w.b, v) }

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

func (r *reader) hash() change.Hash {
	var h change.Hash
	copy(h[:], r.bytes(len(h)))
	return h
}
