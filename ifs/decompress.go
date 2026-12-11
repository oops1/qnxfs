package ifs

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// BlockMaxOutput is the input size of one encoded LZO/UCL block.
//
// Decoding accepts larger blocks; some mkifs builds fill each
// block up to 64 KiB of compressed bytes instead.
const BlockMaxOutput = 64 * 1024

// Limits bounds parsing work; zero fields select defaults.
type Limits struct {
	MaxDecompressed, MaxEntries, MaxMountpointLen int
}

// DefaultLimits returns 256 MiB, 1M entries and a 4 KiB mountpoint.
func DefaultLimits() Limits {
	return Limits{MaxDecompressed: 256 * 1024 * 1024, MaxEntries: 1_000_000, MaxMountpointLen: 4096}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxDecompressed <= 0 {
		l.MaxDecompressed = d.MaxDecompressed
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = d.MaxEntries
	}
	if l.MaxMountpointLen <= 0 {
		l.MaxMountpointLen = d.MaxMountpointLen
	}
	return l
}

func isGzip(region []byte) bool {
	return len(region) >= 2 && region[0] == 0x1f && region[1] == 0x8b
}

// DecompressRegion decompresses a compressed filesystem region.
func DecompressRegion(region []byte, kind Compress, limits Limits) ([]byte, error) {
	limits = limits.withDefaults()
	switch kind {
	case CompressZlib:
		return zlibStream(region, limits)
	case CompressLzo:
		return lzoChunks(region, limits)
	case CompressUcl:
		return uclChunks(region, limits)
	}
	return nil, &DecompressError{Msg: "region is not compressed"}
}

func zlibStream(region []byte, limits Limits) ([]byte, error) {
	var r io.Reader
	if isGzip(region) {
		zr, err := gzip.NewReader(bytes.NewReader(region))
		if err != nil {
			return nil, decompressErr("zlib", err)
		}
		r = zr
	} else {
		zr, err := zlib.NewReader(bytes.NewReader(region))
		if err != nil {
			return nil, decompressErr("zlib", err)
		}
		r = zr
	}
	var out []byte
	chunk := make([]byte, 32*1024)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			if len(out) > limits.MaxDecompressed-n {
				return nil, ErrDecompressTooLarge
			}
			out = append(out, chunk[:n]...)
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, decompressErr("zlib", err)
		}
	}
}

// chainEnd returns the offset just past the zero terminator.
func chainEnd(region []byte) (int, bool) {
	pos := 0
	for {
		block, err := nextBlock(region, &pos)
		if err != nil {
			return 0, false
		}
		if block == nil {
			return pos, true
		}
	}
}

// nextBlock returns the next chunk, or nil at the zero terminator.
func nextBlock(region []byte, pos *int) ([]byte, error) {
	p := *pos
	if len(region)-p < 2 {
		return nil, ErrTruncated
	}
	n := int(region[p])<<8 | int(region[p+1])
	p += 2
	*pos = p
	if n == 0 {
		return nil, nil
	}
	if len(region)-p < n {
		return nil, ErrTruncated
	}
	*pos = p + n
	return region[p : p+n], nil
}

func lzoChunks(region []byte, limits Limits) ([]byte, error) {
	var out []byte
	pos := 0
	for {
		block, err := nextBlock(region, &pos)
		if err != nil {
			return nil, err
		}
		if block == nil {
			return out, nil
		}
		left := limits.MaxDecompressed - len(out)
		if left <= 0 {
			return nil, ErrDecompressTooLarge
		}
		dec, err := lzo.Decompress(block, left)
		if err != nil {
			if errors.Is(err, lzo.ErrOutputOverrun) {
				return nil, ErrDecompressTooLarge
			}
			return nil, decompressErr("lzo", err)
		}
		if len(dec) > left {
			return nil, ErrDecompressTooLarge
		}
		out = append(out, dec...)
	}
}

func uclChunks(region []byte, limits Limits) ([]byte, error) {
	var out []byte
	pos := 0
	for {
		block, err := nextBlock(region, &pos)
		if err != nil {
			return nil, err
		}
		if block == nil {
			return out, nil
		}
		budget := limits.MaxDecompressed - len(out)
		if budget <= 0 {
			return nil, ErrDecompressTooLarge
		}
		dec, err := ucl.DecompressNRV2B(block, budget)
		if err != nil {
			if errors.Is(err, ucl.ErrOutputOverrun) {
				return nil, ErrDecompressTooLarge
			}
			return nil, decompressErr("ucl", err)
		}
		if len(dec) > budget {
			return nil, ErrDecompressTooLarge
		}
		out = append(out, dec...)
	}
}
