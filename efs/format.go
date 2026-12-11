package efs

import (
	"encoding/binary"
	"fmt"
)

// On-flash constants.
const (
	HeadSize      = 32         // extent header size
	Signature     = "QSSL_F3S" // boot info signature
	unitInfoSize  = 16
	bootInfoSize  = 24
	direntFixed   = 8
	statSize      = 20
	minUnitPow2   = 8
	maxUnitPow2   = 30
	maxAlignPow2  = 16
	nullLogical   = 0xffff
	erasedStatus  = 0xffffffff
	bootSigOffset = 4
)

// Extent status flags (low 16 bits of a status word, active low).
const (
	flagNoWrite = 0x0001
	flagNoNext  = 0x0002
	flagNoSuper = 0x0004
	flagNoSplit = 0x0008
	condMask    = 0x0070
	flagLast    = 0x0080
	typeMask    = 0x0300
	flagBasic   = 0x0400
)

// Endian is the image byte order.
type Endian uint8

// Byte orders.
const (
	LittleEndian Endian = iota
	BigEndian
)

func (e Endian) String() string {
	if e == BigEndian {
		return "big"
	}
	return "little"
}

func (e Endian) order() binary.ByteOrder {
	if e == BigEndian {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

// ExtPtr addresses an extent by logical unit and header index.
type ExtPtr struct {
	Logical uint16
	Index   uint16
}

// IsNull reports an unset pointer.
func (p ExtPtr) IsNull() bool { return p.Logical == 0 || p.Logical == nullLogical }

func (p ExtPtr) String() string {
	if p.IsNull() {
		return "-"
	}
	return fmt.Sprintf("%d:%d", p.Logical, p.Index)
}

// ExtType is the extent type field.
type ExtType uint8

// Extent types.
const (
	ExtXIP ExtType = iota
	ExtSys
	ExtDir
	ExtFile
)

func (t ExtType) String() string {
	return [...]string{"xip", "sys", "dir", "file"}[t&3]
}

// Cond is the extent condition field.
type Cond uint8

// Extent conditions as stored (3-bit field).
const (
	CondBad     Cond = 0
	CondDeleted Cond = 1
	CondAlloc   Cond = 3
	CondFree    Cond = 7
)

func (c Cond) String() string {
	switch c {
	case CondBad:
		return "bad"
	case CondDeleted:
		return "deleted"
	case CondAlloc:
		return "alloc"
	case CondFree:
		return "free"
	}
	return fmt.Sprintf("cond%d", uint8(c))
}

// Head is one decoded extent header.
type Head struct {
	Index      int
	Offset     int // header offset within unit
	Status     [3]uint32
	ECC        [3]byte
	RawOffset  uint32 // text offset in alignment units
	TextOffset int    // byte offset within unit
	TextSize   int
	Next       ExtPtr
	Super      ExtPtr
	Valid      bool // text lies inside the unit
	ECCValid   bool // stored ECC matches HeaderECC
}

// Flags returns the merged status bits; cleared bits win.
func (h *Head) Flags() uint16 {
	return uint16(h.Status[0] & h.Status[1] & h.Status[2])
}

// Type returns the extent type.
func (h *Head) Type() ExtType { return ExtType(h.Flags() & typeMask >> 8) }

// Cond returns the extent condition.
func (h *Head) Cond() Cond { return Cond(h.Flags() & condMask >> 4) }

// Written reports that the text was fully programmed.
func (h *Head) Written() bool { return h.Flags()&flagNoWrite == 0 }

// HasNext reports a programmed next pointer.
func (h *Head) HasNext() bool { return h.Flags()&flagNoNext == 0 && !h.Next.IsNull() }

// Superseded reports a programmed supersede pointer.
func (h *Head) Superseded() bool { return h.Flags()&flagNoSuper == 0 && !h.Super.IsNull() }

// Last reports the last header of its unit.
func (h *Head) Last() bool { return h.Flags()&flagLast != 0 }

// Basic reports the basic-extent flag (active low).
func (h *Head) Basic() bool { return h.Flags()&flagBasic == 0 }

// Split reports an incomplete (split) extent.
func (h *Head) Split() bool { return h.Flags()&flagNoSplit == 0 }

// Live reports an allocated, written extent.
func (h *Head) Live() bool { return h.Valid && h.Cond() == CondAlloc && h.Written() }

func (h *Head) erased() bool {
	return h.Status[0] == erasedStatus && h.Status[1] == erasedStatus && h.Status[2] == erasedStatus
}

// UnitState classifies a physical unit.
type UnitState uint8

// Unit states.
const (
	UnitData    UnitState = iota // has a logical number
	UnitSpare                    // formatted, no logical number
	UnitErased                   // blank flash
	UnitInvalid                  // unrecognised content
)

func (s UnitState) String() string {
	return [...]string{"data", "spare", "erased", "invalid"}[s&3]
}

// Unit is one physical erase unit.
type Unit struct {
	Index      int // physical index
	Offset     int // byte offset in the image
	Size       int
	State      UnitState
	Logical    uint16
	Age        uint32
	EraseCount uint32
	InfoFlags  uint8 // unit info pad byte
	MD5        [16]byte
	Boot       ExtPtr // boot pointer from unit info
	Duplicate  bool   // lost a logical number clash
	Heads      []Head
}

func (img *Image) parseHeads(u *Unit, d []byte) {
	o := img.Endian.order()
	maxHeads := len(d) / HeadSize
	for i := 0; i < maxHeads; i++ {
		off := len(d) - HeadSize*(i+1)
		b := d[off : off+HeadSize]
		h := Head{Index: i, Offset: off}
		for k := 0; k < 3; k++ {
			h.Status[k] = o.Uint32(b[4*k:])
		}
		if h.erased() {
			break
		}
		copy(h.ECC[:], b[12:15])
		h.ECCValid = HeaderECC(b) == h.ECC
		h.RawOffset = uint32(b[19])<<16 | uint32(o.Uint16(b[20:]))
		h.TextSize = int(o.Uint16(b[22:]))
		h.Next = ExtPtr{o.Uint16(b[24:]), o.Uint16(b[26:])}
		h.Super = ExtPtr{o.Uint16(b[28:]), o.Uint16(b[30:])}
		u.Heads = append(u.Heads, h)
		if h.Last() {
			break
		}
	}
}

// placeText resolves text offsets once alignment is known.
func (img *Image) placeText(u *Unit) {
	limit := u.Size - len(u.Heads)*HeadSize
	for i := range u.Heads {
		h := &u.Heads[i]
		off := uint64(h.RawOffset) << img.AlignPow2
		end := off + uint64(h.TextSize)
		h.Valid = end <= uint64(limit)
		if h.Valid {
			h.TextOffset = int(off)
		}
	}
}

func (img *Image) text(u *Unit, h *Head) []byte {
	if !h.Valid {
		return nil
	}
	return img.data[u.Offset+h.TextOffset : u.Offset+h.TextOffset+h.TextSize]
}

// readUnitInfo decodes the unit info at offset 0.
func readUnitInfo(b []byte) (e Endian, pow2 uint16, ok bool) {
	if len(b) < unitInfoSize {
		return 0, 0, false
	}
	switch b[2] {
	case 'L':
		e = LittleEndian
	case 'B':
		e = BigEndian
	default:
		return 0, 0, false
	}
	o := e.order()
	if int(o.Uint16(b)) < unitInfoSize {
		return 0, 0, false
	}
	pow2 = o.Uint16(b[4:])
	if pow2 < minUnitPow2 || pow2 > maxUnitPow2 {
		return 0, 0, false
	}
	return e, pow2, true
}
