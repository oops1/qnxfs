package efs

import (
	"encoding/binary"
	"fmt"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// Inflator format constants.
const (
	InflatorSignature  = "iwlyfmbp"
	inflatorHeaderSize = 16
	blockHeaderSize    = 8
)

// Inflator compression types.
const (
	CompressLZO uint8 = 0
	CompressUCL uint8 = 1
)

// InflatorHeader is the header of a compressed file.
type InflatorHeader struct {
	Size      uint32 // uncompressed file size
	BlockSize uint16
	Type      uint8
	Flags     uint8
}

// ParseInflatorHeader decodes a little-endian inflator header.
func ParseInflatorHeader(b []byte) (InflatorHeader, bool) {
	if len(b) < inflatorHeaderSize || string(b[:8]) != InflatorSignature {
		return InflatorHeader{}, false
	}
	le := binary.LittleEndian
	return InflatorHeader{Size: le.Uint32(b[8:]), BlockSize: le.Uint16(b[12:]), Type: b[14], Flags: b[15]}, true
}

// ReadFileRaw returns the stored bytes of an entry.
func (img *Image) ReadFileRaw(e *Entry) ([]byte, error) {
	if e == nil || e.Kind == KindDir {
		return nil, ErrNotFile
	}
	total := 0
	for _, x := range e.Extents {
		if x.Offset < 0 || x.Size < 0 || x.Offset > len(img.data)-x.Size {
			return nil, ptrErr(x.Ptr, ErrBadExtent)
		}
		total += x.Size
		if total > img.limits.MaxFileSize {
			return nil, ErrFileTooLarge
		}
	}
	out := make([]byte, 0, total)
	for _, x := range e.Extents {
		out = append(out, img.data[x.Offset:x.Offset+x.Size]...)
	}
	return out, nil
}

// ReadFile returns entry content, decompressing inflator data.
func (img *Image) ReadFile(e *Entry) ([]byte, error) {
	raw, err := img.ReadFileRaw(e)
	if err != nil || !e.Compressed {
		return raw, err
	}
	return Inflate(raw, img.limits.MaxDecompressed)
}

// Inflate decodes inflator data of at most maxOut bytes.
func Inflate(raw []byte, maxOut int) ([]byte, error) {
	hdr, ok := ParseInflatorHeader(raw)
	if !ok {
		return nil, ErrBadInflator
	}
	if hdr.Type != CompressLZO && hdr.Type != CompressUCL {
		return nil, fmt.Errorf("%w: %d", ErrUnknownCompress, hdr.Type)
	}
	size := int(hdr.Size)
	if size < 0 || size > maxOut {
		return nil, ErrFileTooLarge
	}
	if hdr.BlockSize == 0 && size > 0 {
		return nil, ErrBadInflator
	}
	le := binary.LittleEndian
	// Cap the preallocation by what the input can produce.
	out := make([]byte, 0, min(size, len(raw)*64))
	pos := inflatorHeaderSize
	for len(out) < size {
		if pos > len(raw)-blockHeaderSize {
			return nil, fmt.Errorf("%w: truncated at %#x", ErrBadInflator, pos)
		}
		next := int(le.Uint16(raw[pos+2:]))
		usize := int(le.Uint16(raw[pos+6:]))
		if next == 0 {
			break
		}
		end := pos + next
		if next <= blockHeaderSize || end > len(raw) || usize == 0 || usize > int(hdr.BlockSize) || usize > size-len(out) {
			return nil, fmt.Errorf("%w: bad block at %#x", ErrBadInflator, pos)
		}
		src := raw[pos+blockHeaderSize : end]
		var blk []byte
		var err error
		if hdr.Type == CompressLZO {
			blk, err = lzo.Decompress(src, usize)
		} else {
			blk, err = ucl.DecompressNRV2B(src, usize)
		}
		if err != nil {
			return nil, fmt.Errorf("%w at %#x: %w", ErrDecompressFailed, pos, err)
		}
		if len(blk) != usize {
			return nil, fmt.Errorf("%w at %#x: short block", ErrDecompressFailed, pos)
		}
		out = append(out, blk...)
		pos = end
	}
	if len(out) != size {
		return nil, fmt.Errorf("%w: %d of %d bytes", ErrBadInflator, len(out), size)
	}
	return out, nil
}
