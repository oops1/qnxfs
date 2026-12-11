package efs

import (
	"bytes"
	"errors"
	"testing"
)

// familyImage mimics images with 4-byte alignment and no ECC.
func familyImage(t *testing.T, e Endian, noECC, packed bool) (*builder, []byte) {
	b := newBuilder(t, e, 14, 2, []uint16{1, 2, 3, 4, 5, 6, 7, 8, nullLogical})
	b.noECC = noECC
	b.maxChunk = 2048
	var pad ExtPtr
	if packed {
		u := b.byLogi[1]
		n := len(u.buf) - (len(u.heads)+1)*HeadSize - alignUp(u.top, 1<<b.align)
		pad = ExtPtr{1, uint16(b.place(u, ExtFile, pseudo(n, 9)))}
		b.cur = 2
	}
	kids := []*node{
		{name: "bin", mode: 0x41ed, kids: []*node{
			{name: "tool", mode: 0x81ed, content: pseudo(9000, 1)},
			{name: "ucl", mode: 0x81ed, content: inflator(textBlob(5000), CompressUCL, 1024, true)},
			{name: "lzo", mode: 0x81ed, content: inflator(textBlob(3000), CompressLZO, 1024, true)},
		}},
		{name: "scripts", mode: 0x41ed, kids: []*node{
			{name: "run.sh", mode: 0x81ed, content: []byte("#!/bin/sh\necho hi\n")},
			{name: "pipe", mode: 0x11b6, stub: true},
			{name: "lib", mode: 0x41ed, kids: []*node{
				{name: "a.so", mode: 0x81ed, content: pseudo(3000, 2)},
				{name: "b.so", mode: 0x81ed, content: pseudo(5000, 3)},
			}},
		}},
		{name: "data.bin", mode: 0x81a4, content: pseudo(7000, 4)},
		{name: "empty", mode: 0x81a4},
	}
	if packed {
		kids = append(kids, &node{name: "pad", mode: 0x81a4, pre: pad})
	}
	b.setRoot(b.build(&node{name: "/", mode: 0x41ed, kids: kids}))
	return b, b.bytes()
}

func noECCOK(t *testing.T, ed *Editor) {
	t.Helper()
	img := ed.Image()
	valid, bad, none := img.ECCStats()
	if img.HasECC || valid != 0 || bad != 0 || none != img.nheads {
		t.Fatalf("ECC convention broken: has=%v %d/%d/%d of %d", img.HasECC, valid, bad, none, img.nheads)
	}
}

func TestNoECCImage(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		_, data := familyImage(t, e, true, true)
		img, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if len(img.Omitted) != 0 {
			t.Fatalf("%v: omitted %v", e, img.Omitted)
		}
		if err := img.Check(); err != nil {
			t.Fatalf("%v: %v", e, err)
		}
		if img.Reclaimable() != 0 {
			t.Fatalf("%v: pristine reclaimable %d", e, img.Reclaimable())
		}
		if p, ok := lookup(img, "scripts/pipe"); !ok || p.Kind != KindFifo || p.Size != 0 {
			t.Fatalf("%v: fifo %+v", e, p)
		}
		ed, err := OpenEditor(data)
		if err != nil {
			t.Fatal(err)
		}
		noECCOK(t, ed)
		if ci, err := ed.Compact(); err != nil || len(ci.Units) != 0 || !bytes.Equal(ed.Bytes(), data) {
			t.Fatalf("%v: pristine compact %+v %v", e, ci, err)
		}
		m := modelOf(t, ed)
		step := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			verify(t, ed, m)
			noECCOK(t, ed)
		}
		err = ed.Delete("data.bin")
		delete(m, "data.bin")
		step(err)
		grown := pseudo(12000, 5)
		_, err = ed.Replace("bin/tool", grown)
		m["bin/tool"] = grown
		step(err)
		_, err = ed.Replace("scripts/lib/b.so", []byte("tiny"))
		m["scripts/lib/b.so"] = []byte("tiny")
		step(err)
		err = ed.Delete("scripts/pipe")
		delete(m, "scripts/pipe")
		step(err)
		_, err = ed.DeleteTree("scripts/lib")
		for _, p := range []string{"scripts/lib", "scripts/lib/a.so", "scripts/lib/b.so"} {
			delete(m, p)
		}
		step(err)
		compactOK(t, ed, m)
		noECCOK(t, ed)
		big := pseudo(ed.Free(), 6)
		_, err = ed.Replace("empty", big)
		m["empty"] = big
		step(err)
	}
}

func TestECCConventionMismatch(t *testing.T) {
	for _, noECC := range []bool{false, true} {
		_, data := familyImage(t, LittleEndian, noECC, false)
		img, _ := Parse(data)
		u := &img.Units[0]
		hb := data[u.Offset+u.Heads[3].Offset:][:HeadSize]
		if noECC {
			ecc := HeaderECC(hb)
			copy(hb[12:15], ecc[:])
		} else {
			copy(hb[12:15], []byte{0xff, 0xff, 0xff})
		}
		img, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if img.VerifyECC() == 0 || !errors.Is(img.Check(), ErrInconsistent) {
			t.Fatalf("noECC=%v: mixed convention accepted", noECC)
		}
	}
}

func TestConventions(t *testing.T) {
	f := buildFixture(t, LittleEndian, 6)
	img, _ := Parse(f.img)
	if img.maxExt != defaultMaxExtent || img.reserve != 1 {
		t.Fatalf("fixture: max %d reserve %d", img.maxExt, img.reserve)
	}
	b, data := familyImage(t, LittleEndian, true, false)
	img, _ = Parse(data)
	if img.maxExt != b.maxChunk || img.reserve != 1 {
		t.Fatalf("loose: max %d reserve %d", img.maxExt, img.reserve)
	}
	_, data = familyImage(t, LittleEndian, true, true)
	ed, err := OpenEditor(data)
	if err != nil {
		t.Fatal(err)
	}
	if ed.img.reserve != 0 {
		t.Fatalf("packed: reserve %d", ed.img.reserve)
	}
	if _, err := ed.Replace("data.bin", pseudo(20000, 7)); err != nil {
		t.Fatal(err)
	}
	for _, u := range ed.Image().Units {
		for _, h := range u.Heads {
			if h.Type() == ExtFile && h.Live() && h.TextSize > ed.img.maxExt {
				t.Fatalf("extent of %d bytes, limit %d", h.TextSize, ed.img.maxExt)
			}
		}
	}
}

func TestRecompress(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		_, data := familyImage(t, e, true, false)
		ed, err := OpenEditor(data)
		if err != nil {
			t.Fatal(err)
		}
		m := modelOf(t, ed)
		for _, n := range []int{9000, 700, 0} {
			plain := textBlob(n)
			info, err := ed.Replace("bin/ucl", plain)
			if err != nil {
				t.Fatal(err)
			}
			m["bin/ucl"] = plain
			verify(t, ed, m)
			ne, _ := lookup(ed.Image(), "bin/ucl")
			raw, _ := ed.Image().ReadFileRaw(ne)
			if !info.Recompressed || !ne.Compressed || !bytes.Equal(raw, inflator(plain, CompressUCL, 1024, true)) {
				t.Fatalf("%v %d: recompressed=%v framing differs", e, n, info.Recompressed)
			}
		}
		info, err := ed.Replace("bin/lzo", []byte("plain now"))
		if err != nil || info.Recompressed {
			t.Fatalf("lzo: %+v %v", info, err)
		}
		m["bin/lzo"] = []byte("plain now")
		verify(t, ed, m)
		if ne, _ := lookup(ed.Image(), "bin/lzo"); ne.Compressed {
			t.Fatal("lzo still compressed")
		}
		if _, err := ed.Replace("data.bin", inflator([]byte("x"), CompressUCL, 1024, true)); !errors.Is(err, ErrUnsupportedLayout) {
			t.Fatalf("signature content: %v", err)
		}
	}
}

func TestDeflateIncompressible(t *testing.T) {
	if _, ok := deflate(pseudo(5000, 8), InflatorHeader{BlockSize: 1024, Type: CompressUCL}); ok {
		t.Fatal("random data compressed")
	}
	if _, ok := deflate(textBlob(5000), InflatorHeader{BlockSize: 1024, Type: CompressLZO}); ok {
		t.Fatal("lzo accepted")
	}
}
