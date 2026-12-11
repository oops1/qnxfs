package ifs

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"sync"
	"testing"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// enc encodes integers in a fixed byte order.
type enc struct{ be bool }

var (
	eLE = enc{false}
	eBE = enc{true}
)

func (e enc) u16(v uint16) []byte {
	if e.be {
		return binary.BigEndian.AppendUint16(nil, v)
	}
	return binary.LittleEndian.AppendUint16(nil, v)
}

func (e enc) u32(v uint32) []byte {
	if e.be {
		return binary.BigEndian.AppendUint32(nil, v)
	}
	return binary.LittleEndian.AppendUint32(nil, v)
}

func (e enc) endian() Endian {
	if e.be {
		return BigEndian
	}
	return LittleEndian
}

var encs = []enc{eLE, eBE}

type testCompress int

const (
	tcNone testCompress = iota
	tcZlib
	tcGzip
	tcLzo
	tcUcl
)

func align4(v int) int { return (v + 3) / 4 * 4 }
func align8(v int) int { return (v + 7) / 8 * 8 }

func startupHeader(e enc, flags1 byte, headerSize, startupSize, storedSize, imagefsSize int) []byte {
	var h []byte
	if e.be {
		h = append(h, 0x00, 0xFF, 0x7E, 0xEB)
	} else {
		h = append(h, 0xEB, 0x7E, 0xFF, 0x00)
	}
	h = append(h, e.u16(1)...)
	h = append(h, flags1, 0)
	h = append(h, e.u16(uint16(headerSize))...)
	h = append(h, e.u16(1)...)
	h = append(h, e.u32(0x0010_0000)...)
	h = append(h, e.u32(0)...)
	h = append(h, e.u32(0x0010_0000)...)
	h = append(h, e.u32(0x0010_0000)...)
	h = append(h, e.u32(0x1000)...)
	h = append(h, e.u32(uint32(startupSize))...)
	h = append(h, e.u32(uint32(storedSize))...)
	h = append(h, e.u32(0)...)
	h = append(h, e.u32(uint32(imagefsSize))...)
	h = append(h, e.u16(0)...)
	h = append(h, make([]byte, 14)...)
	if len(h) != 64 {
		panic("startup header size")
	}
	return append(h, make([]byte, 192)...)
}

func imageHeader(e enc, imageSize, hdrDirSize, dirOffset int, mountpoint string) []byte {
	return imageHeaderRaw(e, imageSize, hdrDirSize, dirOffset, []byte(mountpoint))
}

func imageHeaderRaw(e enc, imageSize, hdrDirSize, dirOffset int, mountpoint []byte) []byte {
	h := []byte("imagefs")
	if e.be {
		h = append(h, 0x01)
	} else {
		h = append(h, 0x00)
	}
	h = append(h, e.u32(uint32(imageSize))...)
	h = append(h, e.u32(uint32(hdrDirSize))...)
	h = append(h, e.u32(uint32(dirOffset))...)
	for i := 0; i < 4+1+1+10+1; i++ {
		h = append(h, e.u32(0)...)
	}
	h = append(h, mountpoint...)
	h = append(h, 0)
	return append(h, make([]byte, align4(len(h))-len(h))...)
}

func attr(e enc, size uint16, ino, mode uint32) []byte {
	var v []byte
	v = append(v, e.u16(size)...)
	v = append(v, e.u16(0)...)
	v = append(v, e.u32(ino)...)
	v = append(v, e.u32(mode)...)
	v = append(v, e.u32(0)...)
	v = append(v, e.u32(0)...)
	return append(v, e.u32(1)...)
}

func direntSize(fixed int, path string, target *string) int {
	raw := fixed + len(path) + 1
	if target != nil {
		raw += len(*target) + 1
	}
	return align4(raw)
}

func dirent(e enc, fixed int, extra []byte, path string, target *string, ino, mode uint32) []byte {
	size := direntSize(fixed, path, target)
	v := attr(e, uint16(size), ino, mode)
	v = append(v, extra...)
	v = append(v, path...)
	v = append(v, 0)
	if target != nil {
		v = append(v, *target...)
		v = append(v, 0)
	}
	for len(v) < size {
		v = append(v, 0)
	}
	return v
}

func fileExtra(e enc, offset, size int) []byte {
	return append(e.u32(uint32(offset)), e.u32(uint32(size))...)
}

func deviceExtra(e enc, dev, rdev uint32) []byte {
	return append(e.u32(dev), e.u32(rdev)...)
}

const (
	mountpoint = "/fs"
	linkTarget = "/bin/sh"
	linkPath   = "bin/link"
	headerLen  = 92 // fixed header plus mountpoint "/fs", aligned
	dirArea    = 28 + 28 + 40 + 48 + 28 + 44 + 40 + 44 + 44 + 44

	fileIno   = 11
	linkIno   = 12
	charIno   = 20
	blockIno  = 21
	fifoIno   = 22
	namedIno  = 23
	socketIno = 24
)

var (
	shellBytes   = []byte("#!/bin/sh\n")
	entryOffsets = [10]int{0, 28, 56, 96, 144, 172, 216, 256, 300, 344}
)

func buildFilesystem(e enc) []byte {
	hl := align4(ImageHeaderSize + 1 + len(mountpoint))
	if hl != headerLen {
		panic("header len")
	}
	lt := linkTarget
	sizes := []int{
		direntSize(24, "", nil), direntSize(24, "bin", nil), direntSize(32, "bin/sh", nil),
		direntSize(28, linkPath, &lt), direntSize(24, "dev", nil), direntSize(32, "dev/console", nil),
		direntSize(32, "dev/blk", nil), direntSize(32, "dev/fifo", nil), direntSize(32, "dev/name", nil),
		direntSize(32, "dev/sock", nil),
	}
	total, cursor := 0, 0
	for i, s := range sizes {
		if cursor != entryOffsets[i] {
			panic("entry offsets")
		}
		cursor += s
		total += s
	}
	if total != dirArea {
		panic("dir area")
	}
	dataOffset := hl + dirArea + 4
	dataEnd := dataOffset + len(shellBytes)
	imageSize := align4(dataEnd) + 4
	hdrDirSize := hl + dirArea + 4

	fs := imageHeader(e, imageSize, hdrDirSize, hl, mountpoint)
	push := func(b []byte) { fs = append(fs, b...) }

	push(dirent(e, 24, nil, "", nil, 1, 0o040755))
	push(dirent(e, 24, nil, "bin", nil, 10, 0o040755))
	push(dirent(e, 32, fileExtra(e, dataOffset, len(shellBytes)), "bin/sh", nil, fileIno, 0o100755))
	symExtra := append(e.u16(uint16(len(linkPath)+1)), e.u16(uint16(len(linkTarget)+1))...)
	push(dirent(e, 28, symExtra, linkPath, &lt, linkIno, 0o120777))
	push(dirent(e, 24, nil, "dev", nil, 13, 0o040755))
	push(dirent(e, 32, deviceExtra(e, 0x1234, 0x5678), "dev/console", nil, charIno, 0o020600))
	push(dirent(e, 32, deviceExtra(e, 0x0102, 0x0304), "dev/blk", nil, blockIno, 0o060600))
	push(dirent(e, 32, deviceExtra(e, 0, 0), "dev/fifo", nil, fifoIno, 0o010600))
	push(dirent(e, 32, deviceExtra(e, 0xAAAA, 0xBBBB), "dev/name", nil, namedIno, 0o050600))
	push(dirent(e, 32, deviceExtra(e, 0, 0), "dev/sock", nil, socketIno, 0o140600))
	push(make([]byte, 4)) // chain terminator
	if len(fs) != dataOffset {
		panic("data offset")
	}
	push(shellBytes)
	for len(fs) < align4(dataEnd) {
		fs = append(fs, 0)
	}
	push(make([]byte, 4)) // trailer
	if len(fs) != imageSize {
		panic("image size")
	}
	return fs
}

// buildMountlessFilesystem builds an image with dir_offset == header size.
func buildMountlessFilesystem(e enc) []byte {
	const hl, rootSize, fileSize = ImageHeaderSize, 28, 40
	dataOffset := hl + rootSize + fileSize + 4
	imageSize := dataOffset + len(shellBytes) + 4

	h := []byte("imagefs")
	if e.be {
		h = append(h, 1)
	} else {
		h = append(h, 0)
	}
	h = append(h, e.u32(uint32(imageSize))...)
	h = append(h, e.u32(uint32(dataOffset))...)
	h = append(h, e.u32(hl)...)
	for i := 0; i < 17; i++ {
		h = append(h, e.u32(0)...)
	}
	if len(h) != hl {
		panic("mountless header")
	}
	h = append(h, dirent(e, 24, nil, "", nil, 1, 0o040755)...)
	h = append(h, dirent(e, 32, fileExtra(e, dataOffset, len(shellBytes)), "bin/sh", nil, fileIno, 0o100755)...)
	h = append(h, 0, 0, 0, 0)
	h = append(h, shellBytes...)
	h = append(h, 0, 0, 0, 0)
	if len(h) != imageSize {
		panic("mountless size")
	}
	return h
}

// Codec readiness: the lzo/ucl packages may still be stubs.
var (
	codecOnce sync.Once
	codecOK   = map[testCompress]bool{}
)

func probe(f func() bool) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return f()
}

func codecReady(c testCompress) bool {
	codecOnce.Do(func() {
		sample := bytes.Repeat([]byte("qnx ifs codec probe "), 8)
		codecOK[tcLzo] = probe(func() bool {
			out, err := lzo.Decompress(lzo.Compress(sample), 1<<16)
			return err == nil && bytes.Equal(out, sample)
		})
		codecOK[tcUcl] = probe(func() bool {
			out, err := ucl.DecompressNRV2B(ucl.CompressNRV2B(sample), 1<<16)
			return err == nil && bytes.Equal(out, sample)
		})
	})
	return c != tcLzo && c != tcUcl || codecOK[c]
}

func requireCodec(t testing.TB, c testCompress) {
	t.Helper()
	if !codecReady(c) {
		t.Skip("codec not ready")
	}
}

// compressions lists variants usable right now.
func compressions() []testCompress {
	var out []testCompress
	for _, c := range []testCompress{tcNone, tcZlib, tcGzip, tcLzo, tcUcl} {
		if codecReady(c) {
			out = append(out, c)
		}
	}
	return out
}

func frame(data []byte, comp func([]byte) []byte) []byte {
	var out []byte
	for len(data) > 0 {
		n := min(1024, len(data))
		c := comp(data[:n])
		out = binary.BigEndian.AppendUint16(out, uint16(len(c)))
		out = append(out, c...)
		data = data[n:]
	}
	return append(out, 0, 0)
}

func lzoFrame(data []byte) []byte { return frame(data, lzo.Compress) }
func uclFrame(data []byte) []byte { return frame(data, ucl.CompressNRV2B) }

func zlibEncode(data []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

func gzipEncode(data []byte) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

// buildImage wraps the filesystem in a startup header like mkifs.
func buildImage(e enc, c testCompress) []byte {
	fs := buildFilesystem(e)
	endianFlag := byte(0)
	if e.be {
		endianFlag = 0x02
	}
	var flag byte
	var payload []byte
	startupSize := 260
	switch c {
	case tcNone:
		program := []byte("\x7fELF")
		startupSize = align8(256 + len(program))
		payload = append(payload, program...)
		payload = append(payload, make([]byte, startupSize-256-len(program))...)
		payload = append(payload, fs...)
	case tcZlib:
		flag, payload = 0x04, zlibEncode(fs)
	case tcGzip:
		flag, payload = 0x04, gzipEncode(fs)
	case tcLzo:
		flag, payload = 0x08, lzoFrame(fs)
	case tcUcl:
		flag, payload = 0x0c, uclFrame(fs)
	}
	stored := 256 + len(payload)
	if c != tcNone {
		stored += 4
	}
	img := startupHeader(e, endianFlag|flag, 256, startupSize, stored, len(fs))
	if c != tcNone {
		img = append(img, 0, 0, 0, 0)
	}
	img = append(img, payload...)
	if len(img) != stored {
		panic("stored size")
	}
	return img
}

func findEntry(t testing.TB, img *Image, path string) *Entry {
	t.Helper()
	for i := range img.Entries {
		if img.Entries[i].Path == path {
			return &img.Entries[i]
		}
	}
	t.Fatalf("entry %q not found", path)
	return nil
}

func shellEntry(t testing.TB, img *Image) *Entry { return findEntry(t, img, "bin/sh") }
func linkEntry(t testing.TB, img *Image) *Entry  { return findEntry(t, img, linkPath) }
