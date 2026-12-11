package ifs

import (
	"bytes"
	"math"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// blockCodec compresses and decodes one LZO/UCL block.
type blockCodec struct {
	comp func([]byte) []byte
	dec  func([]byte, int) ([]byte, error)
}

func codecFor(c Compress) (blockCodec, bool) {
	switch c {
	case CompressLzo:
		return blockCodec{lzo.Compress, lzo.Decompress}, true
	case CompressUcl:
		return blockCodec{ucl.CompressNRV2B, ucl.DecompressNRV2B}, true
	}
	return blockCodec{}, false
}

// origChunk is one block of the original chunk chain.
type origChunk struct {
	block      []byte // compressed bytes, no length prefix
	start, end int    // decoded range within the region
}

// chunkTable maps stored chunks to region ranges; nil on any mismatch.
func chunkTable(stored, region []byte, c Compress) []origChunk {
	codec, ok := codecFor(c)
	if !ok {
		return nil
	}
	var out []origChunk
	pos, at := 0, 0
	for {
		block, err := nextBlock(stored, &pos)
		if err != nil {
			return nil
		}
		if block == nil {
			break
		}
		dec, err := codec.dec(block, len(region)-at)
		end := at + len(dec)
		if err != nil || end > len(region) || !bytes.Equal(dec, region[at:end]) {
			return nil
		}
		out = append(out, origChunk{block, at, end})
		at = end
	}
	if at != len(region) {
		return nil
	}
	return out
}

// reuseChain encodes region, copying chunks whose bytes are unchanged.
func reuseChain(region, orig []byte, table []origChunk, codec blockCodec) ([]byte, int, error) {
	var out []byte
	var err error
	pos, reused := 0, 0
	for _, c := range table {
		if c.start < pos || c.end > len(region) || c.end > len(orig) ||
			!bytes.Equal(region[c.start:c.end], orig[c.start:c.end]) {
			continue
		}
		if out, err = appendChunks(out, region[pos:c.start], codec); err != nil {
			return nil, 0, err
		}
		out = append(out, byte(len(c.block)>>8), byte(len(c.block)))
		out = append(out, c.block...)
		pos = c.end
		reused++
	}
	if out, err = appendChunks(out, region[pos:], codec); err != nil {
		return nil, 0, err
	}
	return append(out, 0, 0), reused, nil
}

// chunkChain emits [len u16 BE][block]... [0 0] with verified blocks.
func chunkChain(data []byte, codec blockCodec) ([]byte, error) {
	out, err := appendChunks(nil, data, codec)
	if err != nil {
		return nil, err
	}
	return append(out, 0, 0), nil
}

// appendChunks appends verified framed blocks for data.
func appendChunks(out, data []byte, codec blockCodec) ([]byte, error) {
	for pos := 0; pos < len(data); {
		n := min(BlockMaxOutput, len(data)-pos)
		var block []byte
		for {
			block = codec.comp(data[pos : pos+n])
			if len(block) > 0 && len(block) <= math.MaxUint16 {
				break
			}
			if n == 1 {
				return nil, &DecompressError{Msg: "cannot frame compressed block"}
			}
			n /= 2
		}
		got, err := codec.dec(block, BlockMaxOutput)
		if err != nil || !bytes.Equal(got, data[pos:pos+n]) {
			return nil, &DecompressError{Msg: "compressed block does not round-trip", Err: err}
		}
		out = append(out, byte(len(block)>>8), byte(len(block)))
		out = append(out, block...)
		pos += n
	}
	return out, nil
}

// chainTail returns stored bytes after the chunk terminator.
func chainTail(image []byte, startupSize int) ([]byte, bool) {
	if startupSize < 0 || startupSize > len(image) {
		return nil, false
	}
	end, ok := chainEnd(image[startupSize:])
	if !ok {
		return nil, false
	}
	return image[startupSize+end:], true
}

// isSumTrailer reports zero padding plus one checksum word.
func isSumTrailer(image, tail []byte) bool {
	n := len(tail)
	if n < 4 || n > 7 || len(image)%4 != 0 {
		return false
	}
	for _, b := range tail[:n-4] {
		if b != 0 {
			return false
		}
	}
	return true
}

// StoredChecksum returns the whole stored image checksum pair.
//
// Some LZO/UCL images end with zero padding and a word after the
// chunk terminator that makes the stored image sum to zero.
// ok is false when the image has no such trailer.
func (img *Image) StoredChecksum() (Checksums, bool) {
	s := img.Startup
	if s == nil || s.Compress != CompressLzo && s.Compress != CompressUcl {
		return Checksums{}, false
	}
	image, ok := span(img.source, img.StartupOffset, img.StartupOffset+s.StoredSize)
	if !ok {
		return Checksums{}, false
	}
	tail, ok := chainTail(image, s.StartupSize)
	if !ok || !isSumTrailer(image, tail) {
		return Checksums{}, false
	}
	end := len(image) - 4
	return Checksums{
		Stored:   s.Endian.order().Uint32(image[end:]),
		Computed: ChecksumRegion(image[:end], s.Endian),
	}, true
}
