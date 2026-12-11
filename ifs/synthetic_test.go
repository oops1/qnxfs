package ifs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	offImageSize  = 8
	offHdrDirSize = 12
	offDirOffset  = 16
	fsOffset      = 264 // filesystem offset in uncompressed bootable images
)

func mustParse(t *testing.T, data []byte) *Image {
	t.Helper()
	img, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return img
}

func wantIs(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("got error %v, want %v", err, target)
	}
}

func wantDirent(t *testing.T, err error, kind DirentErrorKind, offset int) {
	t.Helper()
	var de *DirentError
	if !errors.As(err, &de) || de.Kind != kind || de.Offset != offset {
		t.Fatalf("got %v, want dirent kind %d at %#x", err, kind, offset)
	}
}

func checkFixtureImage(t *testing.T, img *Image, total int) {
	t.Helper()
	if img.TotalSize() != total {
		t.Fatalf("TotalSize %d, want %d", img.TotalSize(), total)
	}
	if len(img.Entries) != 10 {
		t.Fatalf("%d entries, want 10", len(img.Entries))
	}
	got, ok := img.FileBytes(shellEntry(t, img))
	if !ok || !bytes.Equal(got, shellBytes) {
		t.Fatalf("shell bytes %q ok=%v", got, ok)
	}
	if l := linkEntry(t, img); l.Kind != KindSymlink || l.Target != linkTarget {
		t.Fatalf("bad link %+v", l)
	}
}

func TestParsesUncompressedLE(t *testing.T) {
	data := buildImage(eLE, tcNone)
	img := mustParse(t, data)

	s := img.Startup
	if s == nil || s.HeaderSize != 256 || s.StartupSize != 264 || s.StoredSize != len(data) {
		t.Fatalf("startup %+v", s)
	}
	if int(s.ImagefsSize) != len(buildFilesystem(eLE)) {
		t.Fatalf("imagefs size %d", s.ImagefsSize)
	}
	if img.StartupOffset != 0 || img.Endian != LittleEndian || img.Header.Mountpoint != mountpoint {
		t.Fatalf("bad image fields")
	}
	checkFixtureImage(t, img, len(data))

	sb, ok := img.StartupBytes()
	if !ok || len(sb) != 8 || string(sb[:4]) != "\x7fELF" {
		t.Fatalf("startup bytes %q", sb)
	}
	sh := shellEntry(t, img)
	if sh.Kind != KindFile || sh.Size != len(shellBytes) || sh.Ino != fileIno || sh.Permissions() != 0o755 {
		t.Fatalf("shell %+v", sh)
	}
	bin := findEntry(t, img, "bin")
	if bin.Kind != KindDir || bin.Permissions() != 0o755 {
		t.Fatalf("bin %+v", bin)
	}
	if bin.DirentOffset != headerLen+entryOffsets[1] || bin.DirentSize != 28 {
		t.Fatalf("bin dirent pos %d/%d", bin.DirentOffset, bin.DirentSize)
	}

	devs := []struct {
		path      string
		kind      EntryKind
		dev, rdev uint32
	}{
		{"dev/console", KindChar, 0x1234, 0x5678},
		{"dev/blk", KindBlock, 0x0102, 0x0304},
		{"dev/fifo", KindFifo, 0, 0},
		{"dev/name", KindNamed, 0xAAAA, 0xBBBB},
		{"dev/sock", KindSocket, 0, 0},
	}
	for _, d := range devs {
		e := findEntry(t, img, d.path)
		if e.Kind != d.kind || e.Dev != d.dev || e.Rdev != d.rdev {
			t.Errorf("%s: %+v", d.path, e)
		}
	}
	if !bytes.Equal(img.RawBytes(), data) {
		t.Fatal("RawBytes differ")
	}
	if img.GzipFramed {
		t.Fatal("GzipFramed set")
	}
}

func TestParsesUncompressedBE(t *testing.T) {
	data := buildImage(eBE, tcNone)
	img := mustParse(t, data)
	if img.Endian != BigEndian || img.Startup.Endian != BigEndian {
		t.Fatal("endian")
	}
	checkFixtureImage(t, img, len(data))
	if e := findEntry(t, img, "dev/console"); e.Kind != KindChar || e.Dev != 0x1234 || e.Rdev != 0x5678 {
		t.Fatalf("console %+v", e)
	}
}

func TestParsesCompressedImages(t *testing.T) {
	cases := []struct {
		name string
		c    testCompress
		want Compress
		gz   bool
	}{
		{"zlib", tcZlib, CompressZlib, false},
		{"gzip", tcGzip, CompressZlib, true},
		{"lzo", tcLzo, CompressLzo, false},
		{"ucl", tcUcl, CompressUcl, false},
	}
	for _, c := range cases {
		for _, e := range encs {
			t.Run(c.name+"/"+e.endian().String(), func(t *testing.T) {
				requireCodec(t, c.c)
				data := buildImage(e, c.c)
				img := mustParse(t, data)
				if img.Startup.Compress != c.want || img.GzipFramed != c.gz || img.Endian != e.endian() {
					t.Fatalf("compress=%v gz=%v endian=%v", img.Startup.Compress, img.GzipFramed, img.Endian)
				}
				checkFixtureImage(t, img, len(data))
				// Filesystem is the decompressed copy.
				if !bytes.Equal(img.Filesystem, buildFilesystem(e)) {
					t.Fatal("filesystem differs")
				}
			})
		}
	}
}

func TestParsesBareImagefs(t *testing.T) {
	fs := buildFilesystem(eLE)
	img := mustParse(t, fs)
	if img.Startup != nil || img.StartupOffset != 0 || img.HeaderOffset != 0 {
		t.Fatal("bare image has startup")
	}
	if _, ok := img.StartupBytes(); ok {
		t.Fatal("StartupBytes on bare")
	}
	if _, ok := img.StartupChecksum(); ok {
		t.Fatal("StartupChecksum on bare")
	}
	checkFixtureImage(t, img, len(fs))
}

func TestParseImagefsAfterPrefix(t *testing.T) {
	container := append(bytes.Repeat([]byte{0xAA}, 32), buildFilesystem(eBE)...)
	img, err := ParseImagefs(container)
	if err != nil {
		t.Fatal(err)
	}
	if img.Startup != nil || img.HeaderOffset != 32 || img.Endian != BigEndian {
		t.Fatalf("bad image: %+v", img.HeaderOffset)
	}
	checkFixtureImage(t, img, len(container))
}

func TestRejectsBadStartupHeader(t *testing.T) {
	data := buildImage(eLE, tcNone)
	data[4] = 0x09
	_, err := Parse(data)
	wantIs(t, err, ErrBadStartupHeader)

	data = buildImage(eLE, tcNone)
	data[8] = 0x10 // header_size below minimum
	_, err = Parse(data)
	wantIs(t, err, ErrBadStartupHeader)
}

func TestRejectsTruncatedImage(t *testing.T) {
	data := buildImage(eLE, tcNone)
	_, err := Parse(data[:len(data)-1])
	wantIs(t, err, ErrTruncated)
	_, err = Parse(data[:40])
	wantIs(t, err, ErrBadStartupHeader)
}

func TestRejectsBadImageHeaderSizes(t *testing.T) {
	for _, off := range []int{offImageSize, offHdrDirSize, offDirOffset} {
		data := buildImage(eLE, tcNone)
		v := uint32(0)
		if off == offImageSize {
			v = 0xFFFFFFFF
		}
		binary.LittleEndian.PutUint32(data[fsOffset+off:], v)
		_, err := Parse(data)
		wantIs(t, err, ErrBadImageHeader)
	}
}

func TestRejectsBadDirents(t *testing.T) {
	first := fsOffset + headerLen
	data := buildImage(eLE, tcNone)
	binary.LittleEndian.PutUint16(data[first:], 1)
	_, err := Parse(data)
	wantDirent(t, err, BadDirent, first)
	wantIs(t, err, ErrBadDirent)

	data = buildImage(eLE, tcNone)
	binary.LittleEndian.PutUint16(data[first+dirArea:], 0x0200)
	_, err = Parse(data)
	var de *DirentError
	if !errors.As(err, &de) {
		t.Fatalf("got %v, want DirentError", err)
	}
}

func TestRejectsFileOutsideImage(t *testing.T) {
	field := fsOffset + headerLen + 28 + 28 + 24
	data := buildImage(eLE, tcNone)
	binary.LittleEndian.PutUint32(data[field:], 0xFFFFFF00)
	_, err := Parse(data)
	wantIs(t, err, ErrBadOffset)
}

func TestStartupBytesRespectHeaderSize(t *testing.T) {
	data := buildImage(eLE, tcNone)
	sb, ok := mustParse(t, data).StartupBytes()
	if !ok || !bytes.Equal(sb, data[256:264]) {
		t.Fatalf("startup bytes %q", sb)
	}
}

func TestRejectsInvalidStartupSizes(t *testing.T) {
	data := buildImage(eLE, tcNone)
	binary.LittleEndian.PutUint32(data[32:], 8)
	_, err := Parse(data)
	wantIs(t, err, ErrBadStartupHeader)

	data = buildImage(eLE, tcNone)
	binary.LittleEndian.PutUint32(data[36:], 4)
	_, err = Parse(data)
	wantIs(t, err, ErrBadStartupHeader)
}

func TestUnknownCompression(t *testing.T) {
	data := buildImage(eLE, tcNone)
	data[6] = 0x10
	_, err := ParseStartupHeader(data, 0)
	var uc *UnknownCompressionError
	if !errors.As(err, &uc) || uc.Flags != 0x10 {
		t.Fatalf("got %v", err)
	}
	if uc.Error() != "unknown compression flags value 0x10" {
		t.Fatalf("message %q", uc.Error())
	}
	_, err = Parse(data)
	wantIs(t, err, ErrBadStartupHeader)
}

func TestStartupHeaderOffsets(t *testing.T) {
	data := buildImage(eLE, tcNone)
	if _, err := ParseStartupHeader(data, -1); !errors.Is(err, ErrBadOffset) {
		t.Fatalf("negative: %v", err)
	}
	if _, err := ParseStartupHeader(data, len(data)+1); !errors.Is(err, ErrBadOffset) {
		t.Fatalf("past end: %v", err)
	}
	if _, err := ParseStartupHeader(data, len(data)); !errors.Is(err, ErrTruncated) {
		t.Fatalf("at end: %v", err)
	}
	if _, err := ParseStartupHeader(data, 1); !errors.Is(err, ErrBadStartupHeader) {
		t.Fatalf("bad magic: %v", err)
	}
	h, err := ParseStartupHeader(data, 0)
	if err != nil || h.Machine != 1 || h.StartupVaddr != 0x100000 || h.RamSize != 0x1000 || h.Flags1 != 0 {
		t.Fatalf("header %+v err %v", h, err)
	}
	be := buildImage(eBE, tcNone)
	h, err = ParseStartupHeader(be, 0)
	if err != nil || h.Endian != BigEndian || h.Flags1 != 0x02 {
		t.Fatalf("BE header %+v err %v", h, err)
	}
}

func TestZeroInodeQuarantine(t *testing.T) {
	data := buildImage(eLE, tcNone)
	fifo := fsOffset + headerLen + entryOffsets[7]
	clear(data[fifo+4 : fifo+8])

	img := mustParse(t, data)
	if len(img.Entries) != 9 {
		t.Fatalf("%d entries", len(img.Entries))
	}
	for _, e := range img.Entries {
		if e.Path == "dev/fifo" || e.Ino == 0 {
			t.Fatalf("zero-inode entry leaked: %+v", e)
		}
	}
	findEntry(t, img, "dev/sock")
	if len(img.Omitted) != 1 {
		t.Fatalf("%d omitted", len(img.Omitted))
	}
	want := OmittedDirent{Offset: headerLen + entryOffsets[7], Size: 44, Mode: 0o010600}
	if img.Omitted[0] != want {
		t.Fatalf("omitted %+v", img.Omitted[0])
	}

	fs := buildFilesystem(eLE)
	start := headerLen + entryOffsets[7] + 4
	clear(fs[start : start+4])
	bare, err := ParseImagefs(fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(bare.Omitted) != 1 || bare.Omitted[0] != (OmittedDirent{Offset: headerLen + entryOffsets[7], Size: 44, Mode: 0o010600}) {
		t.Fatalf("bare omitted %+v", bare.Omitted)
	}
}

func TestUnknownDirentType(t *testing.T) {
	data := buildImage(eLE, tcNone)
	fifo := fsOffset + headerLen + entryOffsets[7]
	binary.LittleEndian.PutUint32(data[fifo+8:], 0o030000)
	_, err := Parse(data)
	wantDirent(t, err, UnknownDirentType, fifo)
	wantIs(t, err, ErrUnknownDirentType)
	if !strings.Contains(err.Error(), "unknown file type") {
		t.Fatalf("message %q", err)
	}
}

func TestUnterminatedChain(t *testing.T) {
	fs := imageHeader(eLE, 128, 128, headerLen, mountpoint)
	fs = append(fs, dirent(eLE, 24, nil, "bin", nil, 10, 0o040755)...)
	_, err := ParseDirents(fs, 0, headerLen, LittleEndian)
	wantIs(t, err, ErrUnterminatedDirents)
	if _, err = ParseDirents(fs, 0, -1, LittleEndian); !errors.Is(err, ErrBadOffset) {
		t.Fatalf("negative pos: %v", err)
	}
}

func TestEntryEntriesFromParseDirents(t *testing.T) {
	fs := buildFilesystem(eBE)
	entries, err := ParseDirents(fs, 0, headerLen, BigEndian)
	if err != nil || len(entries) != 10 {
		t.Fatalf("%d entries, err %v", len(entries), err)
	}
}

func TestDecompressionLimit(t *testing.T) {
	data := buildImage(eLE, tcZlib)
	_, err := ParseWithLimits(data, Limits{MaxDecompressed: 16})
	wantIs(t, err, ErrDecompressTooLarge)
	if _, err = ParseWithLimits(data, Limits{MaxDecompressed: len(buildFilesystem(eLE))}); err != nil {
		t.Fatalf("exact limit: %v", err)
	}
}

func TestTruncatedChunkStream(t *testing.T) {
	for _, c := range []testCompress{tcLzo, tcUcl} {
		requireCodec(t, c)
		data := buildImage(eLE, c)
		data = data[:len(data)-2] // drop terminator
		binary.LittleEndian.PutUint32(data[36:], uint32(len(data)))
		_, err := Parse(data)
		wantIs(t, err, ErrTruncated)
	}
}

func TestMountlessBareImagefs(t *testing.T) {
	for _, e := range encs {
		fs := buildMountlessFilesystem(e)
		img, err := ParseImagefs(fs)
		if err != nil {
			t.Fatal(err)
		}
		if img.Startup != nil || img.Header.DirOffset != 88 || img.Header.Mountpoint != "" || len(img.Entries) != 2 {
			t.Fatalf("bad image %+v", img.Header)
		}
		if b, ok := img.FileBytes(shellEntry(t, img)); !ok || !bytes.Equal(b, shellBytes) {
			t.Fatal("file bytes")
		}
		if _, ok := img.ImageChecksum(); ok {
			t.Fatal("checksum on unpadded image")
		}
	}
}

func TestMountpointScanRejectsInvalidSizes(t *testing.T) {
	fs := buildFilesystem(eLE)
	binary.LittleEndian.PutUint32(fs[offHdrDirSize:], headerLen)
	binary.LittleEndian.PutUint32(fs[offDirOffset:], 0xFFFFFFFF)
	copy(fs[ImageHeaderSize:], "AAAA")
	_, _, err := ParseImageHeader(fs, 0)
	wantIs(t, err, ErrBadImageHeader)
	if _, err := ParseImagefs(fs); err == nil {
		t.Fatal("expected error")
	}
}

func TestHeaderLayoutMatchesParser(t *testing.T) {
	for _, e := range encs {
		fs := buildFilesystem(e)
		h, endian, err := ParseImageHeader(fs, 0)
		if err != nil || endian != e.endian() {
			t.Fatalf("err %v endian %v", err, endian)
		}
		o := binary.ByteOrder(binary.LittleEndian)
		if e.be {
			o = binary.BigEndian
		}
		if h.ImageSize != int(o.Uint32(fs[8:])) || h.HdrDirSize != int(o.Uint32(fs[12:])) ||
			h.DirOffset != int(o.Uint32(fs[16:])) || h.Flags != fs[7] {
			t.Fatalf("fields mismatch: %+v", h)
		}
		if string(fs[ImageHeaderSize:ImageHeaderSize+4]) != "/fs\x00" || h.Mountpoint != "/fs" {
			t.Fatalf("mountpoint %q", h.Mountpoint)
		}
		if ImageHeaderSize != 88 || len(h.RawMountpoint) != 3 {
			t.Fatal("header size")
		}
	}
}

func TestImageHeaderBootFields(t *testing.T) {
	fs := buildFilesystem(eBE)
	for i, v := range []uint32{1, 2, 3, 4, 5, 6} {
		binary.BigEndian.PutUint32(fs[20+4*i:], v)
	}
	binary.BigEndian.PutUint32(fs[84:], 0xCAFE)
	h, _, err := ParseImageHeader(fs, 0)
	if err != nil {
		t.Fatal(err)
	}
	if h.BootIno != [4]uint32{1, 2, 3, 4} || h.ScriptIno != 5 || h.ChainPaddr != 6 || h.MountFlags != 0xCAFE {
		t.Fatalf("%+v", h)
	}
}

func TestBareImagefsTakesPrecedence(t *testing.T) {
	fs := buildFilesystem(eLE)
	data := append([]byte(nil), fs...)
	data = append(data, startupHeader(eLE, 0, 256, 256, 300, 0)...)
	data = append(data, "LOOK-ALIKE-PAYLOAD"...)

	img := mustParse(t, data)
	if img.Startup != nil || len(img.Entries) != 10 || img.TotalSize() != len(fs) {
		t.Fatal("bare image did not take precedence")
	}
	if _, _, ok := FindStartupHeader(data); !ok {
		t.Fatal("scanner should still find the forged header")
	}
}

func TestBootPrefix(t *testing.T) {
	for _, c := range []testCompress{tcNone, tcZlib, tcGzip, tcLzo, tcUcl} {
		requireCodec(t, c)
		container := append(bytes.Repeat([]byte{0x55}, 0x40), buildImage(eLE, c)...)
		img := mustParse(t, container)
		if img.StartupOffset != 0x40 {
			t.Fatalf("startup offset %#x", img.StartupOffset)
		}
		checkFixtureImage(t, img, len(container))
		if c == tcNone {
			sb, ok := img.StartupBytes()
			if !ok || string(sb) != "\x7fELF\x00\x00\x00\x00" {
				t.Fatalf("startup bytes %q", sb)
			}
		}
	}
}

func TestPreservesRawPathBytes(t *testing.T) {
	img := mustParse(t, buildImage(eBE, tcNone))
	f := shellEntry(t, img)
	if f.Path != "bin/sh" || string(f.RawPath) != "bin/sh" {
		t.Fatal("file path")
	}
	l := linkEntry(t, img)
	if string(l.RawPath) != linkPath || string(l.RawTarget) != linkTarget {
		t.Fatal("link raw")
	}
	if len(img.Entries[0].RawPath) != 0 {
		t.Fatal("root path not empty")
	}
}

func TestNonUTF8PathsAndTargets(t *testing.T) {
	rawPath := []byte("bin/\xffsh")
	rawTarget := []byte("/bin/\xfeh")
	size := align4(28 + len(rawPath) + 1 + len(rawTarget) + 1)
	dirAreaLen := size + 4
	imageSize := headerLen + dirAreaLen + 4

	fs := imageHeader(eLE, imageSize, headerLen+dirAreaLen, headerLen, "")
	ent := attr(eLE, uint16(size), linkIno, 0o120777)
	ent = append(ent, eLE.u16(uint16(len(rawPath)+1))...)
	ent = append(ent, eLE.u16(uint16(len(rawTarget)+1))...)
	ent = append(ent, rawPath...)
	ent = append(ent, 0)
	ent = append(ent, rawTarget...)
	ent = append(ent, 0)
	ent = append(ent, make([]byte, size-len(ent))...)
	fs = append(fs, ent...)
	fs = append(fs, make([]byte, 8)...)
	if len(fs) != imageSize {
		t.Fatal("fixture size")
	}

	img, err := ParseImagefs(fs)
	if err != nil || len(img.Entries) != 1 {
		t.Fatalf("err %v", err)
	}
	e := img.Entries[0]
	if !bytes.Equal(e.RawPath, rawPath) || !bytes.Equal(e.RawTarget, rawTarget) {
		t.Fatal("raw bytes lost")
	}
	if e.Path != "bin/\uFFFDsh" || e.Target != "/bin/\uFFFDh" {
		t.Fatalf("lossy %q %q", e.Path, e.Target)
	}
}

func TestFilesystemOwnedOrShared(t *testing.T) {
	for _, c := range compressions() {
		data := buildImage(eLE, c)
		img := mustParse(t, data)
		if !bytes.Contains(img.Filesystem, []byte("imagefs")) || len(img.Filesystem) == 0 {
			t.Fatal("filesystem empty")
		}
	}
}

func TestOmittedCap(t *testing.T) {
	const entrySize = 28
	count := MaxOmittedDirents + 3
	dir := count*entrySize + 4
	imageSize := headerLen + dir + 4
	fs := imageHeader(eLE, imageSize, headerLen+dir, headerLen, "")
	for i := 0; i < count; i++ {
		d := attr(eLE, entrySize, 0, 0o040755)
		d = append(d, 'x', 0)
		d = append(d, make([]byte, entrySize-len(d))...)
		fs = append(fs, d...)
	}
	fs = append(fs, make([]byte, 8)...)
	img, err := ParseImagefs(fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Entries) != 0 || len(img.Omitted) != MaxOmittedDirents {
		t.Fatalf("%d entries, %d omitted", len(img.Entries), len(img.Omitted))
	}
}

func TestImageChecksumsAfterPatch(t *testing.T) {
	for _, e := range encs {
		data := buildImage(e, tcNone)
		img := mustParse(t, data)
		at := img.HeaderOffset + img.Header.ImageSize - 4
		first, ok := img.ImageChecksum()
		if !ok || first.Valid() {
			t.Fatalf("zero trailer must not verify: %+v", first)
		}
		copy(data[at:], e.u32(first.Computed))
		second, ok := mustParse(t, data).ImageChecksum()
		if !ok || !second.Valid() || second.Stored != first.Computed {
			t.Fatalf("after patch: %+v", second)
		}
	}
}

func TestStartupChecksumsAfterPatch(t *testing.T) {
	for _, e := range encs {
		for _, c := range compressions() {
			data := buildImage(e, c)
			img := mustParse(t, data)
			first, ok := img.StartupChecksum()
			if !ok || first.Valid() {
				t.Fatalf("zero trailer must not verify: %+v", first)
			}
			at := img.StartupOffset + img.Startup.StartupSize - 4
			copy(data[at:], e.u32(first.Computed))
			second, ok := mustParse(t, data).StartupChecksum()
			if !ok || !second.Valid() || second.Stored != first.Computed {
				t.Fatalf("after patch: %+v", second)
			}
		}
	}
}

func TestStartupChecksumUsesStartupByteOrder(t *testing.T) {
	be := buildImage(eBE, tcNone)
	fs := buildFilesystem(eBE)
	data := startupHeader(eLE, 0, 264, 264, 256+8+len(fs), len(fs))
	data = append(data, be[256:]...)

	img := mustParse(t, data)
	if img.Endian != BigEndian || img.Startup.Endian != LittleEndian {
		t.Fatal("mixed endian setup")
	}
	first, _ := img.StartupChecksum()
	binary.LittleEndian.PutUint32(data[img.StartupOffset+264-4:], first.Computed)
	second, ok := mustParse(t, data).StartupChecksum()
	if !ok || !second.Valid() {
		t.Fatalf("%+v", second)
	}
}

func TestCompressedChecksumIndependentOfCompression(t *testing.T) {
	base, _ := mustParse(t, buildImage(eLE, tcNone)).ImageChecksum()
	for _, c := range compressions() {
		got, ok := mustParse(t, buildImage(eLE, c)).ImageChecksum()
		if !ok || got.Stored != 0 || got.Computed != base.Computed {
			t.Fatalf("compress %d: %+v", c, got)
		}
	}
}

func TestChecksumRegion(t *testing.T) {
	b := []byte{1, 0, 0, 0, 2, 0, 0, 0, 9}
	if got := ChecksumRegion(b, LittleEndian); got != 0xFFFFFFFD {
		t.Fatalf("LE %#x", got)
	}
	if got := ChecksumRegion([]byte{0, 0, 0, 1, 0, 0, 0, 2}, BigEndian); got != 0xFFFFFFFD {
		t.Fatalf("BE %#x", got)
	}
}

func TestLenientStartupHeader(t *testing.T) {
	opts := ParseOptions{LenientStartupHeader: true}

	strict := ParseOptions{StrictStartupHeader: true}

	data := buildImage(eLE, tcNone)
	for i := 50; i < 64; i++ {
		data[i] = 0xAA
	}
	_, err := ParseStartupHeaderStrict(data, 0)
	wantIs(t, err, ErrBadStartupHeaderZeros)
	if _, err := ParseWithOptions(data, strict); err == nil {
		t.Fatal("strict Parse accepted damaged header")
	}
	if _, err := ParseImagefs(data); err != nil {
		t.Fatalf("ParseImagefs: %v", err)
	}
	if _, _, ok := FindStartupHeader(data); !ok {
		t.Fatal("default find rejected reserved bytes")
	}
	for _, o := range []ParseOptions{{}, opts, {LenientStartupHeader: true, StrictStartupHeader: true}} {
		img, err := ParseWithOptions(data, o)
		if err != nil {
			t.Fatalf("%+v: %v", o, err)
		}
		if len(img.Entries) != 10 || img.Startup.Zero0 != 0xAAAA || img.Startup.Reserved[2] != 0xAAAAAAAA {
			t.Fatalf("%+v: startup %+v", o, img.Startup)
		}
	}

	data = buildImage(eLE, tcNone)
	data[7] = 0x80 // flags2
	_, err = ParseStartupHeader(data, 0)
	wantIs(t, err, ErrBadStartupHeader)
	if _, err := Parse(data); err == nil {
		t.Fatal("strict accepted flags2")
	}
	if _, err := ParseWithOptions(data, opts); err != nil {
		t.Fatalf("lenient: %v", err)
	}
	if _, err := ParseWithOptions(data, ParseOptions{}); err == nil {
		t.Fatal("default options must be strict")
	}
}

func TestParseImagefsAt(t *testing.T) {
	container := append(bytes.Repeat([]byte{0xAA}, 32), buildFilesystem(eLE)...)
	img, err := ParseImagefsAt(container, 32)
	if err != nil || img.HeaderOffset != 32 || len(img.Entries) != 10 {
		t.Fatalf("err %v", err)
	}
	if _, err := ParseImagefsAt(container, 0); err == nil {
		t.Fatal("wrong offset accepted")
	}
	if _, err := ParseImagefsAt(container, -1); !errors.Is(err, ErrBadOffset) {
		t.Fatalf("negative: %v", err)
	}
	if _, err := ParseImagefsAt(container, len(container)+1); !errors.Is(err, ErrBadOffset) {
		t.Fatalf("past end: %v", err)
	}
}

func TestParseImagefsFindsHeaderAfterLookalike(t *testing.T) {
	container := append([]byte("imagefs\x00"), bytes.Repeat([]byte{0xAA}, 40)...)
	container = append(container, buildFilesystem(eLE)...)
	img, err := ParseImagefs(container)
	if err != nil || img.HeaderOffset != 48 || len(img.Entries) != 10 {
		t.Fatalf("err %v", err)
	}
}

func TestEntryLimit(t *testing.T) {
	fs := buildFilesystem(eLE)
	_, err := ParseImagefsWithLimits(fs, Limits{MaxEntries: 4})
	wantIs(t, err, ErrLimitsExceeded)
	if _, err = ParseImagefsWithLimits(fs, Limits{MaxEntries: 10}); err != nil {
		t.Fatal(err)
	}
	data := buildImage(eLE, tcNone)
	_, err = ParseWithLimits(data, Limits{MaxEntries: 4})
	wantIs(t, err, ErrLimitsExceeded)
	if _, err = ParseWithLimits(data, Limits{MaxEntries: 10}); err != nil {
		t.Fatal(err)
	}
}

func buildMountpointFS(mp []byte) []byte {
	hl := align4(ImageHeaderSize + len(mp) + 1)
	dir := 28 + 4
	size := hl + dir + 4
	fs := imageHeaderRaw(eLE, size, hl+dir, hl, mp)
	fs = append(fs, dirent(eLE, 24, nil, "bin", nil, 10, 0o040755)...)
	return append(fs, make([]byte, 8)...)
}

func TestMountpointLimit(t *testing.T) {
	fs := buildMountpointFS([]byte("/very/deep/mountpoint"))
	_, err := ParseImagefsWithLimits(fs, Limits{MaxMountpointLen: 8})
	wantIs(t, err, ErrLimitsExceeded)
	img, err := ParseImagefsWithLimits(fs, Limits{MaxMountpointLen: 21})
	if err != nil || img.Header.Mountpoint != "/very/deep/mountpoint" || len(img.Entries) != 1 {
		t.Fatalf("err %v", err)
	}
}

func TestRawMountpointNonUTF8(t *testing.T) {
	mp := []byte("/mnt/\xff\xfe")
	img, err := ParseImagefs(buildMountpointFS(mp))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Header.RawMountpoint, mp) || img.Header.Mountpoint != "/mnt/\uFFFD" {
		t.Fatalf("%q %q", img.Header.RawMountpoint, img.Header.Mountpoint)
	}
}

func TestParseAt(t *testing.T) {
	container := append(bytes.Repeat([]byte{0x55}, 0x40), buildImage(eLE, tcNone)...)
	img, err := ParseAt(container, 0x40)
	if err != nil || img.StartupOffset != 0x40 || len(img.Entries) != 10 || img.TotalSize() != len(container) {
		t.Fatalf("err %v", err)
	}
	if _, err := ParseAt(container, 0); err == nil {
		t.Fatal("invalid offset accepted")
	}

	container = append(bytes.Repeat([]byte{0x55}, 0x20), buildImage(eBE, tcNone)...)
	img, err = ParseAt(container, 0x20)
	if err != nil || img.Endian != BigEndian || len(img.Entries) != 10 {
		t.Fatalf("BE err %v", err)
	}
}

func TestFindImageHeaderMatches(t *testing.T) {
	container := append([]byte("imagefs"), buildFilesystem(eLE)...)
	if got := FindImageHeaderMatches(container); !reflect.DeepEqual(got, []int{0, 7}) {
		t.Fatalf("matches %v", got)
	}
	if off, ok := FindImageHeader(container); !ok || off != 0 {
		t.Fatal("FindImageHeader")
	}
	if FindImageHeaderMatches([]byte("no signature here")) != nil {
		t.Fatal("expected none")
	}
	if _, ok := FindImageHeader([]byte("imagef")); ok {
		t.Fatal("short input")
	}
	if got := FindImageHeaderMatches([]byte("imagefs")); !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("exact signature: %v", got)
	}
}

func TestCorruptHeaderFallsThrough(t *testing.T) {
	container := buildFilesystem(eLE)
	binary.LittleEndian.PutUint32(container[offDirOffset:], 0)
	fake := len(container)
	container = append(container, buildFilesystem(eBE)...)
	img, err := ParseImagefs(container)
	if err != nil || img.HeaderOffset != fake || img.Endian != BigEndian {
		t.Fatalf("err %v", err)
	}
}

func TestDirentErrorSurvivesLaterLookalike(t *testing.T) {
	fs := buildFilesystem(eLE)
	binary.LittleEndian.PutUint16(fs[headerLen:], 1)
	fs = append(fs, "imagefs"...)
	fs = append(fs, make([]byte, 8)...)
	_, err := ParseImagefs(fs)
	wantDirent(t, err, BadDirent, headerLen)
}

func TestFileBytesGuards(t *testing.T) {
	img := mustParse(t, buildImage(eLE, tcNone))
	if _, ok := img.FileBytes(findEntry(t, img, "bin")); ok {
		t.Fatal("dir has bytes")
	}
	for _, e := range []Entry{
		{Kind: KindFile, Offset: -1, Size: 1},
		{Kind: KindFile, Offset: 1 << 40, Size: 1},
		{Kind: KindFile, Offset: 0, Size: 1 << 62},
		{Kind: KindFile, Offset: 1 << 62, Size: 1 << 62},
	} {
		if _, ok := img.FileBytes(&e); ok {
			t.Fatalf("accepted %+v", e)
		}
	}
	if _, ok := img.FileBytes(nil); ok {
		t.Fatal("nil entry")
	}
}

func TestDecompressRegionErrors(t *testing.T) {
	var de *DecompressError
	_, err := DecompressRegion([]byte{1, 2, 3}, CompressNone, Limits{})
	if !errors.As(err, &de) || de.Msg != "region is not compressed" {
		t.Fatalf("none: %v", err)
	}
	_, err = DecompressRegion([]byte{1, 2, 3}, CompressZlib, Limits{})
	if !errors.As(err, &de) || !strings.HasPrefix(err.Error(), "decompression failed: zlib: ") {
		t.Fatalf("bad zlib: %v", err)
	}

	payload := bytes.Repeat([]byte("abcdefgh"), 1000)
	z := zlibEncode(payload)
	_, err = DecompressRegion(z[:len(z)-6], CompressZlib, Limits{})
	if !errors.As(err, &de) {
		t.Fatalf("truncated zlib: %v", err)
	}
	g := gzipEncode(payload)
	_, err = DecompressRegion(g[:len(g)-6], CompressZlib, Limits{})
	if !errors.As(err, &de) {
		t.Fatalf("truncated gzip: %v", err)
	}
	_, err = DecompressRegion(append(append([]byte(nil), g...), 0xDE, 0xAD, 0xBE, 0xEF), CompressZlib, Limits{})
	if !errors.As(err, &de) {
		t.Fatalf("gzip trailing garbage: %v", err)
	}
	out, err := DecompressRegion(append(append([]byte(nil), g...), g...), CompressZlib, Limits{})
	if err != nil || len(out) != 2*len(payload) {
		t.Fatalf("multistream gzip: %d %v", len(out), err)
	}
	if out, err = DecompressRegion(append(append([]byte(nil), z...), 1, 2, 3), CompressZlib, Limits{}); err != nil || !bytes.Equal(out, payload) {
		t.Fatalf("zlib trailing bytes: %v", err)
	}
	_, err = DecompressRegion(g, CompressZlib, Limits{MaxDecompressed: 100})
	wantIs(t, err, ErrDecompressTooLarge)
}

func TestChunkChainFraming(t *testing.T) {
	for _, k := range []Compress{CompressLzo, CompressUcl} {
		_, err := DecompressRegion(nil, k, Limits{})
		wantIs(t, err, ErrTruncated)
		_, err = DecompressRegion([]byte{0}, k, Limits{})
		wantIs(t, err, ErrTruncated)
		_, err = DecompressRegion([]byte{0, 5, 1, 2}, k, Limits{})
		wantIs(t, err, ErrTruncated)
		out, err := DecompressRegion([]byte{0, 0}, k, Limits{})
		if err != nil || len(out) != 0 {
			t.Fatalf("empty chain: %v", err)
		}
	}
}

func TestCodecRoundTripThroughChain(t *testing.T) {
	payload := bytes.Repeat([]byte("QNX image filesystem "), 400)
	for _, c := range []struct {
		t testCompress
		k Compress
		f func([]byte) []byte
	}{{tcLzo, CompressLzo, lzoFrame}, {tcUcl, CompressUcl, uclFrame}} {
		requireCodec(t, c.t)
		out, err := DecompressRegion(c.f(payload), c.k, Limits{})
		if err != nil || !bytes.Equal(out, payload) {
			t.Fatalf("%v: %v", c.k, err)
		}
		_, err = DecompressRegion(c.f(payload), c.k, Limits{MaxDecompressed: 100})
		wantIs(t, err, ErrDecompressTooLarge)
	}
}

func TestStrings(t *testing.T) {
	if CompressLzo.String() != "lzo" || KindSymlink.String() != "symlink" || BigEndian.String() != "big" {
		t.Fatal("String methods")
	}
	if (&DirentError{Kind: BadDirent, Offset: 0x10}).Error() !=
		"malformed image filesystem directory entry at offset 0x10" {
		t.Fatal("dirent message")
	}
	if ErrTruncated.Error() != "data truncated while parsing" {
		t.Fatal("truncated message")
	}
}
