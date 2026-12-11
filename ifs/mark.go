package ifs

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Image mark layout used by some boot loaders.
//
// The mark is a word in the startup header: at offset 68 when the
// u16 at offset 64 is MarkTag, otherwise in zero[0] at offset 52
// (the older placement). The top four bits give the kind; loaders
// read only those. The low 28 bits are kept as a version.
const (
	MarkTag          = 0x8000
	MarkTagOffset    = 64
	MarkNewOffset    = 68
	MarkOldOffset    = 52
	markKindShift    = 28
	MarkVersionMask  = 1<<markKindShift - 1
	markNewMinHeader = MarkNewOffset + 4
)

// ErrNoStartupHeader reports an edit that needs a startup header.
var ErrNoStartupHeader = errors.New("image has no startup header")

// MarkKind is the top four bits of an image mark.
type MarkKind uint8

// Known mark kinds.
const (
	MarkUnmarked    MarkKind = 0
	MarkApplication MarkKind = 1
	MarkEmergency   MarkKind = 3
)

func (k MarkKind) String() string {
	switch k {
	case MarkUnmarked:
		return "unmarked"
	case MarkApplication:
		return "application"
	case MarkEmergency:
		return "emergency"
	}
	return fmt.Sprintf("unknown (%#x)", uint8(k))
}

// Mark is a raw image mark word.
type Mark uint32

// NewMark builds a mark from a kind and a version.
func NewMark(kind MarkKind, version uint32) (Mark, error) {
	if kind > 0xF {
		return 0, fmt.Errorf("mark kind %d out of range", kind)
	}
	if version > MarkVersionMask {
		return 0, fmt.Errorf("mark version %d out of range", version)
	}
	return Mark(uint32(kind)<<markKindShift | version), nil
}

// Kind returns the top four bits.
func (m Mark) Kind() MarkKind { return MarkKind(m >> markKindShift) }

// Version returns the low 28 bits.
func (m Mark) Version() uint32 { return uint32(m) & MarkVersionMask }

func (m Mark) String() string {
	return fmt.Sprintf("%s, version %d (%#08x)", m.Kind(), m.Version(), uint32(m))
}

// Mark returns the image mark; ok is false when it is zero.
func (h StartupHeader) Mark() (m Mark, ok bool) {
	return Mark(h.MarkRaw), h.MarkRaw != 0
}

// OldMark reports the mark sits in zero[0] at offset 52.
func (h StartupHeader) OldMark() bool { return h.MarkOffset != MarkNewOffset }

func markOffset(b []byte, headerSize int, o binary.ByteOrder) int {
	if headerSize >= markNewMinHeader && len(b) >= markNewMinHeader &&
		o.Uint16(b[MarkTagOffset:]) == MarkTag {
		return MarkNewOffset
	}
	return MarkOldOffset
}

// SetMark sets the image mark written by Bytes.
//
// Only the mark word changes; the startup checksum and a whole
// image trailer are recomputed when they were valid.
func (ed *Editor) SetMark(m Mark) error {
	if !ed.boot {
		return ErrNoStartupHeader
	}
	if uint32(m) == ed.startup.MarkRaw {
		return nil
	}
	ed.startup.MarkRaw = uint32(m)
	if ed.startup.MarkOffset == MarkOldOffset {
		ed.startup.Reserved[0] = uint32(m)
	}
	s := ed.startup
	ed.view.Startup = &s
	ed.markDirty, ed.enc = true, nil
	return nil
}

// Mark returns the current image mark of the editor.
func (ed *Editor) Mark() (Mark, bool) {
	if !ed.boot {
		return 0, false
	}
	return ed.startup.Mark()
}
