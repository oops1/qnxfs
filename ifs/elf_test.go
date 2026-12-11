package ifs

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"testing"
)

const (
	mARM = 40
	mSH  = 42
)

// elfSpec describes a synthetic ELF32 file.
type elfSpec struct {
	be       bool
	machine  uint16
	typ      uint16
	sections bool // section table at all
	debug    bool // add a debug section
	qnx      bool // add QNX_info and QNX_usage
	note     bool // PT_NOTE after the loads
	loads    int  // default 2
}

// buildELF returns a file and the offset where kept data ends.
func buildELF(s elfSpec) ([]byte, int) {
	var o binary.ByteOrder = binary.LittleEndian
	if s.be {
		o = binary.BigEndian
	}
	if s.loads == 0 {
		s.loads = 2
	}
	nph := s.loads
	if s.note {
		nph++
	}
	vbase := uint32(0x08048000)
	if s.typ == etDyn {
		vbase = 0
	}
	phEnd := elfHdrSize + nph*elfPhSize
	textEnd := phEnd + 600
	dataEnd := textEnd + 200
	end := dataEnd
	b := make([]byte, dataEnd)
	for i := phEnd; i < dataEnd; i++ {
		b[i] = byte(i*7 + 1)
	}
	copy(b, "\x7fELF\x01")
	b[5], b[6] = 1, 1
	if s.be {
		b[5] = 2
	}
	o.PutUint16(b[16:], s.typ)
	o.PutUint16(b[18:], s.machine)
	o.PutUint32(b[20:], 1)
	o.PutUint32(b[24:], vbase+uint32(phEnd))
	o.PutUint32(b[28:], elfHdrSize)
	o.PutUint32(b[36:], 0x5000002)
	o.PutUint16(b[40:], elfHdrSize)
	o.PutUint16(b[42:], elfPhSize)
	o.PutUint16(b[44:], uint16(nph))
	ph := func(i int, typ, off, va, fsz, msz, flg, al uint32) {
		p := b[elfHdrSize+i*elfPhSize:]
		for k, v := range []uint32{typ, off, va, va, fsz, msz, flg, al} {
			o.PutUint32(p[k*4:], v)
		}
	}
	ph(0, ptLoad, 0, vbase, uint32(textEnd), uint32(textEnd), 5, 0x1000)
	dva := vbase + 0x1000 + uint32(textEnd)
	ph(1, ptLoad, uint32(textEnd), dva, 200, 400, 6, 0x1000)
	for i := 2; i < s.loads; i++ {
		ph(i, ptLoad, uint32(textEnd), dva, 0, 0, 6, 0x1000)
	}
	if s.note {
		note := make([]byte, 0x18)
		o.PutUint32(note[0:], 4)
		o.PutUint32(note[4:], 4)
		copy(note[12:], "QNX\x00")
		ph(nph-1, 4, uint32(len(b)), 0, uint32(len(note)), 0, 4, 4)
		b = append(b, note...)
		end = len(b)
	}
	if !s.sections {
		return append(b, make([]byte, 64)...), end
	}
	type sec struct {
		name string
		typ  uint32
		body []byte
	}
	secs := []sec{{".text", 1, nil}, {".data", 1, nil}}
	if s.debug {
		secs = append(secs, sec{".debug_info", 1, bytes.Repeat([]byte("dbg"), 50)})
	}
	if s.qnx {
		secs = append(secs, sec{"QNX_info", 1, []byte("DESCRIPTION=synthetic\x00")}, sec{"QNX_usage", 1, []byte("usage text\n")})
	}
	secs = append(secs, sec{".bss", 8, nil})
	strtab := []byte{0}
	names := []int{}
	for _, x := range secs {
		names = append(names, len(strtab))
		strtab = append(append(strtab, x.name...), 0)
	}
	shName := len(strtab)
	strtab = append(strtab, ".shstrtab\x00"...)
	offs := []int{}
	for _, x := range secs {
		offs = append(offs, len(b))
		b = append(b, x.body...)
	}
	strOff := len(b)
	b = append(b, strtab...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	shoff := len(b)
	n := len(secs) + 2
	sh := make([]byte, n*elfShSize)
	put := func(i int, name, typ, flags, off, size, align uint32) {
		h := sh[i*elfShSize:]
		for k, v := range []uint32{name, typ, flags, 0, off, size, 0, 0, align, 0} {
			o.PutUint32(h[k*4:], v)
		}
	}
	for i, x := range secs {
		off, size := uint32(offs[i]), uint32(len(x.body))
		switch x.name {
		case ".text":
			off, size = uint32(phEnd), uint32(textEnd-phEnd)
		case ".data":
			off, size = uint32(textEnd), 200
		case ".bss":
			off, size = uint32(dataEnd), 200
		}
		put(i+1, uint32(names[i]), x.typ, 2, off, size, 4)
	}
	put(n-1, uint32(shName), shtStrtab, 0, uint32(strOff), uint32(len(strtab)), 1)
	b = append(b, sh...)
	o.PutUint32(b[32:], uint32(shoff))
	o.PutUint16(b[46:], elfShSize)
	o.PutUint16(b[48:], uint16(n))
	o.PutUint16(b[50:], uint16(n-1))
	return b, end
}

func elfEndian(be bool) Endian {
	if be {
		return BigEndian
	}
	return LittleEndian
}

func TestProcessELF(t *testing.T) {
	for _, s := range []elfSpec{
		{machine: mARM, typ: etExec, sections: true, debug: true, qnx: true, note: true},
		{machine: mARM, typ: etDyn, sections: true, qnx: true},
		{machine: mSH, typ: etExec, sections: true, debug: true},
		{machine: mSH, typ: etDyn, sections: false, note: true},
		{machine: mSH, typ: etDyn, sections: true, qnx: true, be: true},
	} {
		in, kept := buildELF(s)
		orig := append([]byte(nil), in...)
		const addr = 0x81022110 + 0x5ef0
		opt := ELFOptions{Machine: s.machine, Endian: elfEndian(s.be), Addr: addr}
		out, r, err := ProcessELF(in, opt)
		if err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
		if !bytes.Equal(in, orig) {
			t.Fatal("input modified")
		}
		if len(out) != len(in) || !r.Processed {
			t.Fatalf("%+v: len %d -> %d, %+v", s, len(in), len(out), r)
		}
		f, err := elf.NewFile(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("%+v: debug/elf: %v", s, err)
		}
		var names []string
		for _, sec := range f.Sections[min(1, len(f.Sections)):] {
			names = append(names, sec.Name)
		}
		if s.qnx {
			if len(names) != 3 || names[0] != "QNX_usage" || names[1] != "QNX_info" || names[2] != ".shstrtab" {
				t.Fatalf("%+v: sections %v", s, names)
			}
			body, _ := f.Sections[2].Data()
			if string(body) != "DESCRIPTION=synthetic\x00" {
				t.Fatalf("QNX_info %q", body)
			}
		} else if len(f.Sections) != 0 {
			t.Fatalf("%+v: sections %v", s, names)
		}
		if s.sections && (len(r.Removed) == 0 || r.AlreadyStrict) {
			t.Fatalf("%+v: report %+v", s, r)
		}
		// Segments and the header except section fields are kept.
		if !bytes.Equal(out[elfHdrSize+elfPhSize*2:kept], in[elfHdrSize+elfPhSize*2:kept]) {
			t.Fatalf("%+v: segment bytes changed", s)
		}
		if !s.qnx && len(bytes.Trim(out[kept:], "\x00")) != 0 {
			t.Fatalf("%+v: tail not zeroed", s)
		}
		text, data := f.Progs[0], f.Progs[1]
		if text.Paddr != uint64(addr) || r.TextPaddr != addr {
			t.Fatalf("%+v: text paddr %#x", s, text.Paddr)
		}
		wantData := uint64(0)
		if s.typ == etDyn {
			wantData = uint64(addr) + data.Off
		}
		if data.Paddr != wantData || r.DataInPlace != (s.typ == etDyn) {
			t.Fatalf("%+v: data paddr %#x want %#x", s, data.Paddr, wantData)
		}
		again, r2, err := ProcessELF(out, opt)
		if err != nil || !bytes.Equal(again, out) || !r2.AlreadyStrict {
			t.Fatalf("%+v: not idempotent: %v %+v", s, err, r2)
		}
		moved, _, _ := ProcessELF(out, ELFOptions{Machine: s.machine, Endian: opt.Endian, Addr: addr + 0x1000})
		f2, _ := elf.NewFile(bytes.NewReader(moved))
		if f2.Progs[0].Paddr != uint64(addr+0x1000) {
			t.Fatal("reprocessing at a new address")
		}
	}
}

func TestProcessELFData(t *testing.T) {
	in, _ := buildELF(elfSpec{machine: mARM, typ: etExec})
	for _, c := range []struct {
		d    ELFData
		want bool
	}{{ELFDataDefault, false}, {ELFDataCopy, false}, {ELFDataInPlace, true}} {
		_, r, err := ProcessELF(in, ELFOptions{Endian: LittleEndian, Addr: 0x1000, Data: c.d})
		if err != nil || r.DataInPlace != c.want || (r.DataPaddr != 0) != c.want {
			t.Fatalf("%v: %+v %v", c.d, r, err)
		}
	}
}

func TestProcessELFRefusals(t *testing.T) {
	good, _ := buildELF(elfSpec{machine: mARM, typ: etExec, sections: true})
	mut := func(f func(b []byte)) []byte {
		b := append([]byte(nil), good...)
		f(b)
		return b
	}
	three, _ := buildELF(elfSpec{machine: mARM, typ: etExec, loads: 3})
	one, _ := buildELF(elfSpec{machine: mARM, typ: etExec, loads: 1})
	opt := ELFOptions{Machine: mARM, Endian: LittleEndian}
	for name, c := range map[string]struct {
		b   []byte
		opt ELFOptions
		is  error
	}{
		"text":        {[]byte("#!/bin/sh\necho\n"), opt, ErrNotELF},
		"empty":       {nil, opt, ErrNotELF},
		"short":       {good[:40], opt, ErrELFUnsupported},
		"64-bit":      {mut(func(b []byte) { b[4] = 2 }), opt, ErrELFUnsupported},
		"machine":     {good, ELFOptions{Machine: mSH, Endian: LittleEndian}, ErrELFUnsupported},
		"endian":      {good, ELFOptions{Machine: mARM, Endian: BigEndian}, ErrELFUnsupported},
		"relocatable": {mut(func(b []byte) { b[16] = 1 }), opt, ErrELFUnsupported},
		"3 loads":     {three, opt, ErrELFUnsupported},
		"1 load":      {one, opt, ErrELFUnsupported},
		"ph outside":  {mut(func(b []byte) { binary.LittleEndian.PutUint32(b[28:], uint32(len(b))) }), opt, ErrELFUnsupported},
		"seg outside": {mut(func(b []byte) { binary.LittleEndian.PutUint32(b[elfHdrSize+16:], uint32(len(b)+1)) }), opt, ErrELFUnsupported},
		"sh outside":  {mut(func(b []byte) { binary.LittleEndian.PutUint32(b[32:], uint32(len(b)-8)) }), opt, ErrELFUnsupported},
	} {
		out, r, err := ProcessELF(c.b, c.opt)
		if !errors.Is(err, c.is) || out != nil || r.Processed || r.Reason == "" {
			t.Errorf("%s: %v %+v", name, err, r)
		}
	}
}

// elfFx is an uncompressed fixture whose startup names machine m.
func elfFx(t *testing.T, e enc, m uint16) *fxImage {
	fx := buildFx(e, standardEntries(), fxOpts{comp: tcNone, validStartup: true})
	sec := fx.data[:264]
	copy(sec[10:], e.u16(m))
	copy(sec[260:], e.u32(ChecksumRegion(sec[:260], e.endian())))
	return fx
}

func checkProcessed(t *testing.T, img *Image, p string, wantInPlace bool) []byte {
	t.Helper()
	e, ok := imgLookup(img, p)
	if !ok {
		t.Fatalf("%s missing", p)
	}
	b, _ := img.FileBytes(e)
	base := img.Startup.ImagePaddr + uint32(img.Startup.StartupSize)
	phase, err := ELFPhase(b)
	if err != nil || int(base+uint32(e.Offset))%elfPage != phase {
		t.Fatalf("%s at %#x: phase %#x, %v", p, e.Offset, phase, err)
	}
	if e.Ino&InoProcessed == 0 || (e.Ino&InoDataInPlace != 0) != wantInPlace || e.Ino&InoBootstrap != 0 {
		t.Fatalf("%s: ino %#x", p, e.Ino)
	}
	if (e.Mode&sIsVTX != 0) == wantInPlace {
		t.Fatalf("%s: mode %o", p, e.Mode)
	}
	d := ELFDataCopy
	if wantInPlace {
		d = ELFDataInPlace
	}
	again, _, err := ProcessELF(b, ELFOptions{Endian: img.Endian, Addr: base + uint32(e.Offset), Data: d})
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("%s: stored file is not processed for its address: %v", p, err)
	}
	return b
}

func TestAddELF(t *testing.T) {
	for _, e := range encs {
		fx := elfFx(t, e, mSH)
		ed := fx.editor(t)
		exe, _ := buildELF(elfSpec{be: e.be, machine: mSH, typ: etExec, sections: true, debug: true, qnx: true})
		lib, _ := buildELF(elfSpec{be: e.be, machine: mSH, typ: etDyn, sections: true})
		arm, _ := buildELF(elfSpec{be: e.be, machine: mARM, typ: etExec})
		text := []byte("#!/bin/sh\n")
		before := len(ed.Image().Entries)

		if _, err := ed.AddFile("bin/arm", arm, &NewAttrs{ELF: ELFProcess}); !errors.Is(err, ErrELFUnsupported) {
			t.Fatalf("%s: wrong machine: %v", encName(e), err)
		}
		if _, err := ed.AddFile("bin/txt", text, &NewAttrs{ELF: ELFProcess}); !errors.Is(err, ErrNotELF) {
			t.Fatalf("not ELF: %v", err)
		}
		if len(ed.Image().Entries) != before {
			t.Fatal("failed add changed the image")
		}
		err := ed.Batch(func() error {
			for _, c := range []struct {
				p    string
				b    []byte
				mode ELFMode
				proc bool
			}{
				{"bin/exe", exe, ELFProcess, true},
				{"bin/libx.so", lib, ELFAuto, true},
				{"bin/arm", arm, ELFAuto, false},
				{"bin/txt", text, ELFAuto, false},
				{"bin/rawexe", exe, ELFRaw, false},
			} {
				info, err := ed.AddFile(c.p, c.b, &NewAttrs{Mode: 0o755, ELF: c.mode})
				if err != nil {
					return err
				}
				if info.ELF.Processed != c.proc || !c.proc && c.mode == ELFAuto && info.ELF.Reason == "" {
					t.Fatalf("%s: %+v", c.p, info.ELF)
				}
			}
			return nil
		})
		mustNil(t, err)
		out, err := ed.Bytes()
		mustNil(t, err)
		img := fx.parse(t, out)
		if c, _ := img.ImageChecksum(); !c.Valid() {
			t.Fatal("image checksum")
		}
		checkProcessed(t, img, "bin/exe", false)
		checkProcessed(t, img, "bin/libx.so", true)
		for p, want := range map[string][]byte{"bin/arm": arm, "bin/txt": text, "bin/rawexe": exe} {
			x, _ := imgLookup(img, p)
			b, _ := img.FileBytes(x)
			if !bytes.Equal(b, want) || x.Ino&^inoNumberMask != 0 {
				t.Fatalf("%s: raw file changed or flagged %#x", p, x.Ino)
			}
		}
		for _, x := range fx.parse(t, fx.data).Entries {
			y, ok := imgLookup(img, x.Path)
			b1, _ := fx.parse(t, fx.data).FileBytes(&x)
			b2, _ := img.FileBytes(y)
			if !ok || !bytes.Equal(b1, b2) {
				t.Fatalf("%s changed", x.Path)
			}
		}
	}
}

func TestReplaceELF(t *testing.T) {
	fx := elfFx(t, eLE, mARM)
	ed := fx.editor(t)
	exe, _ := buildELF(elfSpec{machine: mARM, typ: etExec, sections: true, qnx: true})
	info, err := ed.AddFile("bin/exe", exe, &NewAttrs{ELF: ELFProcess})
	mustNil(t, err)
	stored, _ := ed.ReadFile("bin/exe")
	snap, err := ed.Bytes()
	mustNil(t, err)

	// The same input again lands in place with the same bytes.
	r, err := ed.ReplaceWith("bin/exe", exe, ReplaceOptions{ELF: ELFProcess})
	mustNil(t, err)
	if !r.InPlace || r.NewOffset != info.Offset || !r.ELF.Processed {
		t.Fatalf("%+v", r)
	}
	again, _ := ed.Bytes()
	if !bytes.Equal(again, snap) {
		t.Fatal("replacing with the same ELF changed the image")
	}
	// Processed output given back is a fixed point too.
	if _, err := ed.ReplaceWith("bin/exe", stored, ReplaceOptions{ELF: ELFAuto}); err != nil {
		t.Fatal(err)
	}
	if again, _ = ed.Bytes(); !bytes.Equal(again, snap) {
		t.Fatal("replacing with processed bytes changed the image")
	}

	// A raw file at the wrong phase is moved when processed.
	r, err = ed.ReplaceWith("bin/small", exe, ReplaceOptions{ELF: ELFProcess})
	mustNil(t, err)
	out, _ := ed.Bytes()
	img := fx.parse(t, out)
	checkProcessed(t, img, "bin/small", false)
	if r.InPlace {
		t.Fatalf("%+v", r)
	}
	// ELFRaw replace clears nothing and stores as given.
	r, err = ed.ReplaceWith("bin/big", exe, ReplaceOptions{})
	mustNil(t, err)
	if r.ELF.Processed {
		t.Fatal("raw replace processed")
	}
	if b, _ := ed.ReadFile("bin/big"); !bytes.Equal(b, exe) {
		t.Fatal("raw replace content")
	}
	// Plain Replace of a processed file keeps today's behaviour.
	_, err = ed.Replace("bin/exe", []byte("plain"))
	mustNil(t, err)
	if b, _ := ed.ReadFile("bin/exe"); string(b) != "plain" {
		t.Fatal("plain replace")
	}
	// Wrong machine in process mode fails and changes nothing.
	sh, _ := buildELF(elfSpec{machine: mSH, typ: etExec})
	before, _ := ed.Bytes()
	if _, err := ed.ReplaceWith("bin/big", sh, ReplaceOptions{ELF: ELFProcess}); !errors.Is(err, ErrELFUnsupported) {
		t.Fatal(err)
	}
	if after, _ := ed.Bytes(); !bytes.Equal(after, before) {
		t.Fatal("refused replace changed the image")
	}
}

func TestAddELFBareImage(t *testing.T) {
	fx := buildFx(eLE, standardEntries(), fxOpts{bare: true})
	ed := fx.editor(t)
	exe, _ := buildELF(elfSpec{machine: mARM, typ: etExec})
	if _, err := ed.AddFile("bin/exe", exe, &NewAttrs{ELF: ELFProcess}); !errors.Is(err, ErrELFUnsupported) {
		t.Fatalf("no address known: %v", err)
	}
	info, err := ed.AddFile("bin/exe", exe, &NewAttrs{ELF: ELFAuto})
	mustNil(t, err)
	if info.ELF.Processed || info.ELF.Reason == "" {
		t.Fatalf("%+v", info.ELF)
	}
}

func TestELFBatchRollback(t *testing.T) {
	fx := elfFx(t, eLE, mARM)
	ed := fx.editor(t)
	before, _ := ed.Bytes()
	exe, _ := buildELF(elfSpec{machine: mARM, typ: etExec, sections: true})
	sh, _ := buildELF(elfSpec{machine: mSH, typ: etExec})
	err := ed.Batch(func() error {
		if _, err := ed.AddFile("bin/exe", exe, &NewAttrs{ELF: ELFProcess}); err != nil {
			return err
		}
		_, err := ed.AddFile("bin/sh4", sh, &NewAttrs{ELF: ELFProcess})
		return err
	})
	if !errors.Is(err, ErrELFUnsupported) {
		t.Fatal(err)
	}
	if after, _ := ed.Bytes(); !bytes.Equal(after, before) {
		t.Fatal("batch not rolled back")
	}
}

func imgLookup(img *Image, p string) (*Entry, bool) {
	for i := range img.Entries {
		if img.Entries[i].Path == p {
			return &img.Entries[i], true
		}
	}
	return nil, false
}
