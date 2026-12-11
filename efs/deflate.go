package efs

import (
	"bytes"
	"encoding/binary"

	"github.com/oops1/qnxfs/ucl"
)

// deflate packs content as UCL in the framing of hdr.
// ok is false if a block does not shrink.
func deflate(content []byte, hdr InflatorHeader) (out []byte, ok bool) {
	if hdr.Type != CompressUCL || hdr.BlockSize == 0 {
		return nil, false
	}
	le := binary.LittleEndian
	out = make([]byte, inflatorHeaderSize, inflatorHeaderSize+len(content)/2)
	copy(out, InflatorSignature)
	le.PutUint32(out[8:], uint32(len(content)))
	le.PutUint16(out[12:], hdr.BlockSize)
	out[14], out[15] = hdr.Type, hdr.Flags
	var prevNext, prevU uint16
	for rest := content; len(rest) > 0; {
		n := min(len(rest), int(hdr.BlockSize))
		c := ucl.CompressNRV2B(rest[:n])
		if len(c) >= n || len(c)+blockHeaderSize > 0xffff {
			return nil, false
		}
		next := uint16(len(c) + blockHeaderSize)
		var h [blockHeaderSize]byte
		le.PutUint16(h[0:], prevNext)
		le.PutUint16(h[2:], next)
		le.PutUint16(h[4:], prevU)
		le.PutUint16(h[6:], uint16(n))
		out = append(append(out, h[:]...), c...)
		prevNext, prevU = next, uint16(n)
		rest = rest[n:]
	}
	var end [blockHeaderSize]byte
	le.PutUint16(end[0:], prevNext)
	le.PutUint16(end[4:], prevU)
	out = append(out, end[:]...)
	back, err := Inflate(out, len(content))
	if err != nil || !bytes.Equal(back, content) {
		return nil, false
	}
	return out, true
}
