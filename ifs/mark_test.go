package ifs

import (
	"bytes"
	"errors"
	"testing"
)

func TestMarkDecode(t *testing.T) {
	cases := []struct {
		raw     uint32
		kind    MarkKind
		version uint32
		text    string
	}{
		{0x3000001a, MarkEmergency, 26, "emergency, version 26 (0x3000001a)"},
		{0x10000000, MarkApplication, 0, "application, version 0 (0x10000000)"},
		{0x00000018, MarkUnmarked, 24, "unmarked, version 24 (0x00000018)"},
		{0x5000abcd, 5, 0xabcd, "unknown (0x5), version 43981 (0x5000abcd)"},
	}
	for _, c := range cases {
		m := Mark(c.raw)
		if m.Kind() != c.kind || m.Version() != c.version || m.String() != c.text {
			t.Fatalf("%#x: %v %d %q", c.raw, m.Kind(), m.Version(), m.String())
		}
		if c.kind <= 0xF {
			if n, err := NewMark(c.kind, c.version); err != nil || n != m {
				t.Fatalf("NewMark %#x: %#x %v", c.raw, uint32(n), err)
			}
		}
	}
	if _, err := NewMark(MarkEmergency, MarkVersionMask+1); err == nil {
		t.Fatal("version overflow accepted")
	}
	if _, err := NewMark(16, 0); err == nil {
		t.Fatal("kind overflow accepted")
	}
}

// markedFx is a fixture with a whole-image checksum trailer.
func markedFx(t *testing.T, e enc, c testCompress) *fxImage {
	t.Helper()
	comp, _ := chainCodec(c)
	fx := buildFx(e, standardEntries(), fxOpts{comp: c, validStartup: true, frame: trailerFrame(comp, sumTail)})
	end := len(fx.data) - 4
	copy(fx.data[end:], e.u32(ChecksumRegion(fx.data[:end], e.endian())))
	return fx
}

func setWord(fx *fxImage, at int, v uint32) {
	copy(fx.data[at:], fx.e.u32(v))
	fixStartupSum(fx)
	end := len(fx.data) - 4
	copy(fx.data[end:], fx.e.u32(ChecksumRegion(fx.data[:end], fx.e.endian())))
}

// changedWords lists word offsets where a and b differ.
func changedWords(a, b []byte) []int {
	var out []int
	for i := 0; i+4 <= len(a); i += 4 {
		if !bytes.Equal(a[i:i+4], b[i:i+4]) {
			out = append(out, i)
		}
	}
	return out
}

func TestMarkPlacement(t *testing.T) {
	for _, e := range []enc{eLE, eBE} {
		fx := markedFx(t, e, tcUcl)
		h := fx.parse(t, fx.data).Startup
		if _, ok := h.Mark(); ok || !h.OldMark() || h.MarkOffset != MarkOldOffset {
			t.Fatalf("unmarked header %+v", h)
		}

		setWord(fx, MarkOldOffset, 0x30000018)
		h = fx.parse(t, fx.data).Startup
		if m, ok := h.Mark(); !ok || m.Kind() != MarkEmergency || m.Version() != 24 || !h.OldMark() {
			t.Fatalf("old mark %v %v", m, ok)
		}

		copy(fx.data[MarkTagOffset:], e.u16(MarkTag))
		setWord(fx, MarkNewOffset, 0x10000007)
		h = fx.parse(t, fx.data).Startup
		if m, ok := h.Mark(); !ok || m.Kind() != MarkApplication || m.Version() != 7 || h.OldMark() {
			t.Fatalf("new mark %v %v", m, ok)
		}
		if h.Reserved[0] != 0x30000018 {
			t.Fatal("zero[0] lost")
		}
	}
}

func TestEditorSetMark(t *testing.T) {
	for _, e := range []enc{eLE, eBE} {
		for _, c := range []testCompress{tcLzo, tcUcl} {
			fx := markedFx(t, e, c)
			setWord(fx, MarkOldOffset, 0x3000001a)
			ed := fx.editor(t)
			want, _ := NewMark(MarkApplication, 2156)
			if err := ed.SetMark(want); err != nil {
				t.Fatal(err)
			}
			if !ed.Dirty() {
				t.Fatal("not dirty")
			}
			if m, _ := ed.Mark(); m != want {
				t.Fatalf("editor mark %v", m)
			}
			out, err := ed.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if r, n := ed.ReusedChunks(); r != n || n == 0 {
				t.Fatalf("reused %d/%d", r, n)
			}
			if len(out) != len(fx.data) {
				t.Fatalf("length %d -> %d", len(fx.data), len(out))
			}
			for _, at := range changedWords(fx.data, out) {
				if at != MarkOldOffset && at != fxStartupSize-4 && at != len(out)-4 {
					t.Fatalf("word %#x changed", at)
				}
			}
			img := fx.parse(t, out)
			if m, _ := img.Startup.Mark(); m != want {
				t.Fatalf("written mark %v", m)
			}
			if cs, ok := img.StartupChecksum(); !ok || !cs.Valid() {
				t.Fatal("startup checksum")
			}
			if cs, ok := img.StoredChecksum(); !ok || !cs.Valid() {
				t.Fatal("stored checksum")
			}

			// Other edits keep the mark.
			ed = fx.editor(t)
			if _, err := ed.Replace("bin/small", []byte("abc")); err != nil {
				t.Fatal(err)
			}
			out, err = ed.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if m, _ := fx.parse(t, out).Startup.Mark(); m != 0x3000001a {
				t.Fatalf("mark changed by replace: %v", m)
			}
		}
	}
}

func TestEditorSetMarkNewPlacement(t *testing.T) {
	fx := buildFx(eLE, standardEntries(), fxOpts{comp: tcNone, validStartup: true})
	copy(fx.data[MarkTagOffset:], eLE.u16(MarkTag))
	end := 264 - 4
	copy(fx.data[end:], eLE.u32(ChecksumRegion(fx.data[:end], LittleEndian)))
	ed := fx.editor(t)
	if err := ed.SetMark(Mark(0x30000001)); err != nil {
		t.Fatal(err)
	}
	out, err := ed.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range changedWords(fx.data, out) {
		if at != MarkNewOffset && at != end {
			t.Fatalf("word %#x changed", at)
		}
	}
	img := fx.parse(t, out)
	if m, _ := img.Startup.Mark(); m != 0x30000001 || img.Startup.Reserved[0] != 0 {
		t.Fatalf("mark %v reserved %#x", m, img.Startup.Reserved)
	}
	if cs, _ := img.StartupChecksum(); !cs.Valid() {
		t.Fatal("startup checksum")
	}
}

func TestEditorSetMarkEdgeCases(t *testing.T) {
	bare := buildFx(eLE, standardEntries(), fxOpts{bare: true})
	if err := bare.editor(t).SetMark(1); !errors.Is(err, ErrNoStartupHeader) {
		t.Fatalf("bare: %v", err)
	}

	fx := buildFx(eLE, standardEntries(), fxOpts{comp: tcUcl, validStartup: true})
	ed := fx.editor(t)
	if err := ed.SetMark(0); err != nil || ed.Dirty() {
		t.Fatalf("same mark: dirty %v err %v", ed.Dirty(), err)
	}

	// A stale startup checksum is not rewritten.
	fx = buildFx(eLE, standardEntries(), fxOpts{comp: tcUcl})
	ed = fx.editor(t)
	if err := ed.SetMark(Mark(0x10000000)); err != nil {
		t.Fatal(err)
	}
	out, err := ed.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range changedWords(fx.data, out) {
		if at != MarkOldOffset {
			t.Fatalf("word %#x changed", at)
		}
	}
}
