package ifs

import "encoding/binary"

// Startup header constants.
const (
	StartupHeaderSize = 64
	StartupHdrVersion = 1
)

// Startup header magic bytes in either byte order.
var (
	StartupMagicLE = [4]byte{0xEB, 0x7E, 0xFF, 0x00}
	StartupMagicBE = [4]byte{0x00, 0xFF, 0x7E, 0xEB}
)

// Endian is the byte order of multi-byte fields.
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

func endianFromStartupFlags1(f uint8) Endian {
	if f&0x02 != 0 {
		return BigEndian
	}
	return LittleEndian
}

func endianFromImageFlags(f uint8) Endian {
	if f&0x01 != 0 {
		return BigEndian
	}
	return LittleEndian
}

// Compress is the filesystem compression type.
type Compress uint8

// Compression types.
const (
	CompressNone Compress = iota
	CompressZlib
	CompressLzo
	CompressUcl
)

func (c Compress) String() string {
	switch c {
	case CompressNone:
		return "none"
	case CompressZlib:
		return "zlib"
	case CompressLzo:
		return "lzo"
	case CompressUcl:
		return "ucl"
	}
	return "unknown"
}

// StartupHeader is a parsed and validated startup header.
type StartupHeader struct {
	HeaderSize   int
	Machine      int16
	StartupVaddr uint32
	PaddrBias    uint32
	ImagePaddr   uint32
	RamPaddr     uint32
	RamSize      uint32
	StartupSize  int
	StoredSize   int
	ImagefsPaddr uint32
	ImagefsSize  uint32
	PrebootSize  uint16
	Endian       Endian
	Compress     Compress
	Flags1       uint8     // raw flags1 byte
	Zero0        uint16    // raw u16 at offset 50
	Reserved     [3]uint32 // raw zero[3] at offset 52
	MarkOffset   int       // offset of the image mark word
	MarkRaw      uint32    // raw image mark, 0 when unmarked
}

// headerCheck selects startup header validation strictness.
type headerCheck uint8

const (
	checkDefault headerCheck = iota // reserved fields ignored
	checkStrict                     // reserved fields must be zero
	checkLenient                    // flags2 and reserved ignored
)

func checkFor(o ParseOptions) headerCheck {
	switch {
	case o.LenientStartupHeader:
		return checkLenient
	case o.StrictStartupHeader:
		return checkStrict
	}
	return checkDefault
}

func isStartupMagic(b []byte) bool {
	return len(b) >= 4 &&
		(b[0] == 0xEB && b[1] == 0x7E && b[2] == 0xFF && b[3] == 0x00 ||
			b[0] == 0x00 && b[1] == 0xFF && b[2] == 0x7E && b[3] == 0xEB)
}

// FindStartupHeader scans data for a valid startup header.
//
// Non-zero reserved fields are accepted; see ParseOptions.
func FindStartupHeader(data []byte) (offset int, hdr StartupHeader, ok bool) {
	return findStartupHeader(data, checkDefault)
}

func findStartupHeader(data []byte, mode headerCheck) (int, StartupHeader, bool) {
	if len(data) < StartupHeaderSize {
		return 0, StartupHeader{}, false
	}
	last := len(data) - StartupHeaderSize
	for off := 0; off <= last; off++ {
		if b := data[off]; b != 0xEB && b != 0x00 {
			continue
		}
		if !isStartupMagic(data[off : off+4]) {
			continue
		}
		if hdr, err := parseStartupHeader(data, off, mode); err == nil {
			return off, hdr, true
		}
	}
	return 0, StartupHeader{}, false
}

// ParseStartupHeader parses and validates the startup header at offset.
//
// Non-zero reserved fields are kept in Zero0 and Reserved.
func ParseStartupHeader(data []byte, offset int) (StartupHeader, error) {
	return parseStartupHeader(data, offset, checkDefault)
}

// ParseStartupHeaderStrict also requires zero reserved fields.
func ParseStartupHeaderStrict(data []byte, offset int) (StartupHeader, error) {
	return parseStartupHeader(data, offset, checkStrict)
}

func parseStartupHeader(data []byte, offset int, mode headerCheck) (StartupHeader, error) {
	if offset < 0 || offset > len(data) {
		return StartupHeader{}, ErrBadOffset
	}
	b := data[offset:]
	if len(b) < StartupHeaderSize {
		return StartupHeader{}, ErrTruncated
	}
	if !isStartupMagic(b) {
		return StartupHeader{}, ErrBadStartupHeader
	}
	flags1 := b[6]
	endian := endianFromStartupFlags1(flags1)
	o := endian.order()

	if o.Uint16(b[4:]) != StartupHdrVersion {
		return StartupHeader{}, ErrBadStartupHeader
	}
	if mode != checkLenient && b[7] != 0 {
		return StartupHeader{}, ErrBadStartupHeader
	}
	if mode == checkStrict {
		for _, z := range b[50:64] {
			if z != 0 {
				return StartupHeader{}, ErrBadStartupHeaderZeros
			}
		}
	}
	headerSize := int(o.Uint16(b[8:]))
	if headerSize < StartupHeaderSize {
		return StartupHeader{}, ErrBadStartupHeader
	}
	startupSize := int(o.Uint32(b[32:]))
	storedSize := int(o.Uint32(b[36:]))
	if startupSize < headerSize || storedSize < startupSize {
		return StartupHeader{}, ErrBadStartupHeader
	}

	var comp Compress
	switch flags1 & 0x1c {
	case 0x00:
		comp = CompressNone
	case 0x04:
		comp = CompressZlib
	case 0x08:
		comp = CompressLzo
	case 0x0c:
		comp = CompressUcl
	default:
		return StartupHeader{}, &UnknownCompressionError{Flags: flags1 & 0x1c}
	}

	h := StartupHeader{
		HeaderSize:   headerSize,
		Machine:      int16(o.Uint16(b[10:])),
		StartupVaddr: o.Uint32(b[12:]),
		PaddrBias:    o.Uint32(b[16:]),
		ImagePaddr:   o.Uint32(b[20:]),
		RamPaddr:     o.Uint32(b[24:]),
		RamSize:      o.Uint32(b[28:]),
		StartupSize:  startupSize,
		StoredSize:   storedSize,
		ImagefsPaddr: o.Uint32(b[40:]),
		ImagefsSize:  o.Uint32(b[44:]),
		PrebootSize:  o.Uint16(b[48:]),
		Endian:       endian,
		Compress:     comp,
		Flags1:       flags1,
		Zero0:        o.Uint16(b[50:]),
	}
	for i := range h.Reserved {
		h.Reserved[i] = o.Uint32(b[52+4*i:])
	}
	h.MarkOffset = markOffset(b, headerSize, o)
	h.MarkRaw = o.Uint32(b[h.MarkOffset:])
	return h, nil
}
