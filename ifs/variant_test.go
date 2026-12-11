package ifs

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

const fxStartupSize = 260 // compressed fixture startup_size

func chainCodec(c testCompress) (func([]byte) []byte, func([]byte, int) ([]byte, error)) {
	if c == tcLzo {
		return lzo.Compress, lzo.Decompress
	}
	return ucl.CompressNRV2B, ucl.DecompressNRV2B
}

// blockFrame frames sizes[i] input bytes per block; the last repeats.
func blockFrame(t *testing.T, comp func([]byte) []byte, sizes ...int) func([]byte) []byte {
	return func(data []byte) []byte {
		var out []byte
		for i := 0; len(data) > 0; i++ {
			k := min(sizes[min(i, len(sizes)-1)], len(data))
			c := comp(data[:k])
			if len(c) > 0xFFFF {
				t.Fatalf("block of %d bytes", len(c))
			}
			out = binary.BigEndian.AppendUint16(out, uint16(len(c)))
			out = append(out, c...)
			data = data[k:]
		}
		return append(out, 0, 0)
	}
}

func fixStartupSum(fx *fxImage) {
	end := fxStartupSize - 4
	copy(fx.data[end:], fx.e.u32(ChecksumRegion(fx.data[:end], fx.e.endian())))
}

func TestReservedStartupField(t *testing.T) {
	for _, e := range []enc{eLE, eBE} {
		for _, c := range []testCompress{tcLzo, tcUcl} {
			fx := buildFx(e, standardEntries(), fxOpts{comp: c, validStartup: true})
			copy(fx.data[52:], e.u32(0x3000001a))
			copy(fx.data[60:], e.u32(0x10000000))
			fixStartupSum(fx)

			img, err := Parse(fx.data)
			if err != nil {
				t.Fatalf("%s: %v", encName(e), err)
			}
			want := [3]uint32{0x3000001a, 0, 0x10000000}
			if img.Startup.Reserved != want || img.Startup.Zero0 != 0 {
				t.Fatalf("reserved %#x", img.Startup.Reserved)
			}
			if cs, ok := img.StartupChecksum(); !ok || !cs.Valid() {
				t.Fatal("startup checksum")
			}
			if _, err := ParseAt(fx.data, 0); err != nil {
				t.Fatalf("ParseAt: %v", err)
			}
			if locs := ScanImages(fx.data); len(locs) != 1 || locs[0].End != len(fx.data) {
				t.Fatalf("ScanImages %+v", locs)
			}
			_, err = ParseStartupHeaderStrict(fx.data, 0)
			wantIs(t, err, ErrBadStartupHeaderZeros)
			if _, err := ParseWithOptions(fx.data, ParseOptions{StrictStartupHeader: true}); err == nil {
				t.Fatal("strict accepted reserved field")
			}

			ed := fx.editor(t)
			if _, err := ed.Replace("bin/small", []byte("new content\n")); err != nil {
				t.Fatal(err)
			}
			out, err := ed.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			ni, err := Parse(out)
			if err != nil {
				t.Fatal(err)
			}
			if ni.Startup.Reserved != want {
				t.Fatalf("reserved lost: %#x", ni.Startup.Reserved)
			}
			if cs, ok := ni.StartupChecksum(); !ok || !cs.Valid() {
				t.Fatal("edited startup checksum")
			}
		}
	}
}

// largeBlockEntries makes a region far above one 64 KiB block.
func largeBlockEntries() []fxEntry {
	r := newXorshift(5)
	return []fxEntry{
		{path: "", kind: KindDir},
		{path: "etc", kind: KindDir},
		{path: "etc/rc", kind: KindFile, content: []byte("#!/bin/sh\necho hi\n")},
		{path: "lib", kind: KindDir},
		{path: "lib/zero", kind: KindFile, content: make([]byte, 300_000)},
		{path: "lib/data", kind: KindFile, content: fxRand(r, 40_000)},
		{path: "etc/last", kind: KindFile, content: []byte("last file\n")},
	}
}

func TestLargeOutputBlocks(t *testing.T) {
	for _, e := range []enc{eLE, eBE} {
		for _, c := range []testCompress{tcLzo, tcUcl} {
			comp, dec := chainCodec(c)
			fx := buildFx(e, largeBlockEntries(), fxOpts{comp: c, validStartup: true, frame: blockFrame(t, comp, 4096, 200_000)})
			at := fxStartupSize + 2 + int(binary.BigEndian.Uint16(fx.data[fxStartupSize:]))
			big := fx.data[at : at+2+int(binary.BigEndian.Uint16(fx.data[at:]))]
			if d, err := dec(big[2:], 1<<20); err != nil || len(d) != 200_000 {
				t.Fatalf("fixture block %d bytes, %v", len(d), err)
			}

			img := fx.parse(t, fx.data)
			for _, en := range largeBlockEntries() {
				if en.kind != KindFile {
					continue
				}
				got, ok := img.FileBytes(findEntry(t, img, en.path))
				if !ok || !bytes.Equal(got, en.content) {
					t.Fatalf("%s differs", en.path)
				}
			}
			_, err := ParseWithLimits(fx.data, Limits{MaxDecompressed: 100_000})
			wantIs(t, err, ErrDecompressTooLarge)

			ed := fx.editor(t)
			if _, err := ed.Replace("etc/last", []byte("changed\n")); err != nil {
				t.Fatal(err)
			}
			out, err := ed.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if reused, total := ed.ReusedChunks(); total != 3 || reused != 1 {
				t.Fatalf("reused %d/%d", reused, total)
			}
			if !bytes.Contains(out[fxStartupSize:], big) {
				t.Fatal("large block not reused verbatim")
			}
			ni := fx.parse(t, out)
			if cs, ok := ni.ImageChecksum(); !ok || !cs.Valid() {
				t.Fatal("image checksum")
			}
			got, _ := ni.FileBytes(findEntry(t, ni, "lib/data"))
			if !bytes.Equal(got, largeBlockEntries()[5].content) {
				t.Fatal("untouched file changed")
			}
		}
	}
}

// trailerFrame appends tail after a framed chain.
func trailerFrame(comp func([]byte) []byte, tail func(chain []byte) []byte) func([]byte) []byte {
	return func(data []byte) []byte {
		chain := frame(data, comp)
		return append(chain, tail(chain)...)
	}
}

func sumTail(chain []byte) []byte {
	pad := (4 - (fxStartupSize+len(chain))%4) % 4
	return make([]byte, pad+4)
}

func TestStoredChecksumTrailer(t *testing.T) {
	for _, e := range []enc{eLE, eBE} {
		for _, c := range []testCompress{tcLzo, tcUcl} {
			comp, _ := chainCodec(c)
			fx := buildFx(e, standardEntries(), fxOpts{comp: c, validStartup: true, frame: trailerFrame(comp, sumTail)})
			end := len(fx.data) - 4
			copy(fx.data[end:], e.u32(ChecksumRegion(fx.data[:end], e.endian())))

			img := fx.parse(t, fx.data)
			if cs, ok := img.StoredChecksum(); !ok || !cs.Valid() {
				t.Fatalf("stored checksum %+v %v", cs, ok)
			}
			for _, grow := range []int{1, 2, 3, 5000} {
				ed := fx.editor(t)
				if _, err := ed.Replace("bin/small", bytes.Repeat([]byte{'x'}, grow)); err != nil {
					t.Fatal(err)
				}
				out, err := ed.Bytes()
				if err != nil {
					t.Fatal(err)
				}
				ni := fx.parse(t, out)
				cs, ok := ni.StoredChecksum()
				if !ok || !cs.Valid() || len(out)%4 != 0 || ni.Startup.StoredSize != len(out) {
					t.Fatalf("grow %d: %+v %v len %d", grow, cs, ok, len(out))
				}
				if n, _ := ed.StoredSize(); n != len(out) {
					t.Fatalf("StoredSize %d, len %d", n, len(out))
				}
			}

			// Stale trailer stays as it was.
			bad := bytes.Clone(fx.data)
			bad[len(bad)-1] ^= 0xFF
			img = fx.parse(t, bad)
			if cs, ok := img.StoredChecksum(); !ok || cs.Valid() {
				t.Fatal("bad trailer reported valid")
			}
			ed, err := NewEditor(img)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ed.Replace("bin/small", []byte("y")); err != nil {
				t.Fatal(err)
			}
			out, err := ed.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out[len(out)-4:], bad[len(bad)-4:]) {
				t.Fatal("stale trailer rewritten")
			}
		}
	}
}

func TestChainTailKept(t *testing.T) {
	junk := []byte("JUNK!!")
	for _, c := range []testCompress{tcLzo, tcUcl} {
		comp, _ := chainCodec(c)
		fx := buildFx(eLE, standardEntries(), fxOpts{comp: c, frame: trailerFrame(comp, func([]byte) []byte { return junk })})
		img := fx.parse(t, fx.data)
		if _, ok := img.StoredChecksum(); ok {
			t.Fatal("junk taken for checksum")
		}
		ed := fx.editor(t)
		if err := ed.Delete("opt/a"); err != nil {
			t.Fatal(err)
		}
		out, err := ed.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(out, junk) {
			t.Fatal("tail dropped")
		}
		if _, err := Parse(out); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := (&Image{}).StoredChecksum(); ok {
		t.Fatal("bare image has stored checksum")
	}
}
