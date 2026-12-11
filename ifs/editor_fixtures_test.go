package ifs

import (
	"encoding/binary"
	"testing"
)

// fxEntry describes one entry of an editor fixture.
type fxEntry struct {
	path    string
	kind    EntryKind
	content []byte
	target  string
	align   int    // data alignment, default 4
	share   string // reuse another file's extent
}

// fxOpts controls the container around the filesystem.
type fxOpts struct {
	comp           testCompress
	bare           bool
	prefix, suffix []byte // container bytes
	pre, post      []byte // region bytes around imagefs
	tail           []byte // uncompressed: stored bytes past imagefs_size
	dirSlack       int
	validStartup   bool
	zeroImagefs    bool // startup imagefs_size == 0
	bootPath       string
	scriptPath     string              // entry named by script_ino
	frame          func([]byte) []byte // overrides the LZO/UCL chain
}

// fxImage is a built fixture with its layout facts.
type fxImage struct {
	data    []byte
	e       enc
	opts    fxOpts
	offsets map[string]int
}

func fxMode(k EntryKind) uint32 {
	switch k {
	case KindDir:
		return 0o040755
	case KindFile:
		return 0o100644
	case KindSymlink:
		return 0o120777
	case KindChar:
		return 0o020600
	case KindBlock:
		return 0o060600
	case KindFifo:
		return 0o010600
	}
	panic("mode")
}

// buildFxFilesystem lays out header, dirents and data.
func buildFxFilesystem(e enc, entries []fxEntry, dirSlack int, bootPath, scriptPath string) ([]byte, map[string]int) {
	hl := align4(ImageHeaderSize + 1 + len(mountpoint))
	var dirents [][]byte
	sizes := make([]int, len(entries))
	for i, en := range entries {
		switch en.kind {
		case KindDir:
			sizes[i] = direntSize(24, en.path, nil)
		case KindFile, KindChar, KindBlock, KindFifo:
			sizes[i] = direntSize(32, en.path, nil)
		case KindSymlink:
			t := en.target
			sizes[i] = direntSize(28, en.path, &t)
		}
	}
	dirLen := 0
	for _, s := range sizes {
		dirLen += s
	}
	hdrDirSize := hl + dirLen + 4 + dirSlack

	offsets := map[string]int{}
	sizeOf := map[string]int{}
	cursor := hdrDirSize
	for _, en := range entries {
		if en.kind != KindFile {
			continue
		}
		if en.share != "" {
			offsets[en.path], sizeOf[en.path] = offsets[en.share], sizeOf[en.share]
			continue
		}
		a := en.align
		if a == 0 {
			a = 4
		}
		cursor = (cursor + a - 1) / a * a
		offsets[en.path], sizeOf[en.path] = cursor, len(en.content)
		cursor += len(en.content)
	}
	imageSize := align4(cursor) + 4

	fs := imageHeader(e, imageSize, hdrDirSize, hl, mountpoint)
	for i, en := range entries {
		ino := uint32(i + 1)
		switch en.kind {
		case KindDir:
			dirents = append(dirents, dirent(e, 24, nil, en.path, nil, ino, fxMode(en.kind)))
		case KindFile:
			dirents = append(dirents, dirent(e, 32, fileExtra(e, offsets[en.path], sizeOf[en.path]), en.path, nil, ino, fxMode(en.kind)))
		case KindSymlink:
			t := en.target
			extra := append(e.u16(uint16(len(en.path)+1)), e.u16(uint16(len(t)+1))...)
			dirents = append(dirents, dirent(e, 28, extra, en.path, &t, ino, fxMode(en.kind)))
		default:
			dirents = append(dirents, dirent(e, 32, deviceExtra(e, 7, 9), en.path, nil, ino, fxMode(en.kind)))
		}
		if en.path == bootPath && bootPath != "" {
			copy(fs[20:], e.u32(ino))
		}
		if en.path == scriptPath && scriptPath != "" {
			copy(fs[36:], e.u32(ino))
		}
	}
	for _, d := range dirents {
		fs = append(fs, d...)
	}
	fs = append(fs, make([]byte, imageSize-len(fs))...)
	for _, en := range entries {
		if en.kind == KindFile && en.share == "" {
			copy(fs[offsets[en.path]:], en.content)
		}
	}
	end := imageSize - 4
	copy(fs[end:], e.u32(ChecksumRegion(fs[:end], e.endian())))
	return fs, offsets
}

// buildFx wraps a filesystem into a container.
func buildFx(e enc, entries []fxEntry, o fxOpts) *fxImage {
	fs, offsets := buildFxFilesystem(e, entries, o.dirSlack, o.bootPath, o.scriptPath)
	region := append(append(append([]byte(nil), o.pre...), fs...), o.post...)
	fx := &fxImage{e: e, opts: o, offsets: offsets}
	if o.bare {
		fx.data = append(append(append([]byte(nil), o.prefix...), region...), o.suffix...)
		return fx
	}
	endianFlag := byte(0)
	if e.be {
		endianFlag = 0x02
	}
	var flag byte
	var payload []byte
	startupSize := 260
	switch o.comp {
	case tcNone:
		startupSize = 264
		payload = append(region, o.tail...)
	case tcZlib:
		flag, payload = 0x04, zlibEncode(region)
	case tcGzip:
		flag, payload = 0x04, gzipEncode(region)
	case tcLzo:
		flag, payload = 0x08, lzoFrame(region)
	case tcUcl:
		flag, payload = 0x0c, uclFrame(region)
	}
	if o.frame != nil {
		payload = o.frame(region)
	}
	imagefs := len(region)
	if o.zeroImagefs {
		imagefs = 0
	}
	sec := startupHeader(e, endianFlag|flag, 256, startupSize, startupSize+len(payload), imagefs)
	sec = append(sec, make([]byte, startupSize-len(sec))...)
	copy(sec[100:], "STARTUP!")
	if o.validStartup {
		end := startupSize - 4
		copy(sec[end:], e.u32(ChecksumRegion(sec[:end], e.endian())))
	}
	data := append(append([]byte(nil), o.prefix...), sec...)
	data = append(data, payload...)
	fx.data = append(data, o.suffix...)
	return fx
}

// parse reads the fixture container back.
func (fx *fxImage) parse(t testing.TB, data []byte) *Image {
	t.Helper()
	var img *Image
	var err error
	if fx.opts.bare {
		img, err = ParseImagefs(data)
	} else {
		img, err = Parse(data)
	}
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return img
}

func (fx *fxImage) editor(t testing.TB) *Editor {
	t.Helper()
	ed, err := NewEditor(fx.parse(t, fx.data))
	if err != nil {
		t.Fatalf("NewEditor: %v", err)
	}
	return ed
}

// fxRand returns mildly compressible pseudo-random bytes.
func fxRand(r *xorshift, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		if r.below(4) == 0 {
			b[i] = r.byte()
		} else {
			b[i] = "QNX-ifs "[i%8]
		}
	}
	return b
}

// standardEntries is the default editor fixture tree.
func standardEntries() []fxEntry {
	r := newXorshift(77)
	return []fxEntry{
		{path: "", kind: KindDir},
		{path: "bin", kind: KindDir},
		{path: "bin/sh", kind: KindFile, content: fxRand(r, 3000), align: 4096},
		{path: "bin/big", kind: KindFile, content: fxRand(r, 5000)},
		{path: "bin/small", kind: KindFile, content: fxRand(r, 101)},
		{path: "bin/link", kind: KindSymlink, target: "/bin/sh"},
		{path: "bin/shared", kind: KindFile, share: "bin/small"},
		{path: "bin/empty", kind: KindFile},
		{path: "dev", kind: KindDir},
		{path: "dev/console", kind: KindChar},
		{path: "dev/blk", kind: KindBlock},
		{path: "dev/fifo", kind: KindFifo},
		{path: "etc", kind: KindDir},
		{path: "opt", kind: KindDir},
		{path: "opt/a", kind: KindFile, content: fxRand(r, 777)},
		{path: "opt/sub", kind: KindDir},
		{path: "opt/sub/b", kind: KindFile, content: fxRand(r, 64)},
		{path: "opt/sub/l", kind: KindSymlink, target: "../a"},
		{path: "optional", kind: KindFile, content: []byte("not under opt/")},
		{path: "data/last", kind: KindFile, content: fxRand(r, 999)},
	}
}

// fxVariant is one container variant of the matrix.
type fxVariant struct {
	name string
	opts fxOpts
}

func variants() []fxVariant {
	vs := []fxVariant{{"bare", fxOpts{bare: true}}}
	names := map[testCompress]string{tcNone: "none", tcZlib: "zlib", tcGzip: "gzip", tcLzo: "lzo", tcUcl: "ucl"}
	for _, c := range compressions() {
		vs = append(vs, fxVariant{names[c], fxOpts{comp: c, validStartup: true}})
	}
	return vs
}

func encName(e enc) string {
	if e.be {
		return "BE"
	}
	return "LE"
}

// startupU32 reads a startup header field of a fixture container.
func (fx *fxImage) startupU32(data []byte, at int) uint32 {
	b := data[len(fx.opts.prefix)+at:]
	if fx.e.be {
		return binary.BigEndian.Uint32(b)
	}
	return binary.LittleEndian.Uint32(b)
}

// region returns the uncompressed filesystem region of img.
func regionOf(img *Image) []byte {
	if img.Startup == nil {
		return img.Filesystem
	}
	if img.Startup.Compress == CompressNone {
		return img.Filesystem[img.StartupOffset+img.Startup.StartupSize:]
	}
	return img.Filesystem
}
