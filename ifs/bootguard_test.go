package ifs

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

const (
	bootPath  = "proc/boot/kernel"
	bootVbase = 0xfe000000
)

// bootELF is a fake bootstrap executable bound to address a.
func bootELF(e enc, a, shift uint32) []byte {
	b := make([]byte, 0x2100)
	for i := 0x1000; i < len(b); i++ {
		b[i] = byte(i * 13)
	}
	copy(b, "\x7fELF\x01\x01\x01")
	if e.be {
		b[5] = 2
	}
	copy(b[16:], e.u16(etExec))
	copy(b[18:], e.u16(mARM))
	copy(b[24:], e.u32(bootVbase+0x1100+shift))
	copy(b[28:], e.u32(elfHdrSize))
	copy(b[40:], e.u16(elfHdrSize))
	copy(b[42:], e.u16(elfPhSize))
	copy(b[44:], e.u16(2))
	for i, s := range [][3]uint32{{0x1000, 0x1000, 5}, {0x2000, 0x100, 6}} {
		p := b[elfHdrSize+i*elfPhSize:]
		pa := a + s[0] + shift
		for k, v := range []uint32{ptLoad, s[0], pa - a + bootVbase + shift*0, pa, s[1], s[1], s[2], 0x1000} {
			copy(p[k*4:], e.u32(v))
		}
	}
	return b
}

func bootEntries(kernel []byte) []fxEntry {
	return []fxEntry{
		{path: "", kind: KindDir},
		{path: "proc", kind: KindDir},
		{path: "proc/boot", kind: KindDir},
		{path: bootPath, kind: KindFile, content: kernel, align: 4096},
		{path: "proc/boot/.script", kind: KindFile, content: sampleScript()},
		{path: "proc/boot/libc.so", kind: KindFile, content: binContent},
		{path: "bin", kind: KindDir},
		{path: "bin/tool", kind: KindFile, content: binContent},
	}
}

// bootFx builds a fixture whose kernel is bound per the formula.
func bootFx(t *testing.T, e enc, comp testCompress, bare bool) (*fxImage, uint32) {
	t.Helper()
	o := fxOpts{comp: comp, bare: bare, validStartup: !bare, bootPath: bootPath, scriptPath: "proc/boot/.script"}
	fx := buildFx(e, bootEntries(bootELF(e, 0, 0)), o)
	base := uint32(0)
	if !bare {
		img := fx.parse(t, fx.data)
		base = img.Startup.ImagePaddr + uint32(img.Startup.StartupSize)
	}
	a := base + uint32(fx.offsets[bootPath])
	return buildFx(e, bootEntries(bootELF(e, a, 0)), o), a
}

type bootCase struct {
	name string
	e    enc
	comp testCompress
	bare bool
}

func bootCases() []bootCase {
	var out []bootCase
	for _, e := range encs {
		out = append(out, bootCase{encName(e) + "/bare", e, tcNone, true},
			bootCase{encName(e) + "/none", e, tcNone, false},
			bootCase{encName(e) + "/lzo", e, tcLzo, false},
			bootCase{encName(e) + "/ucl", e, tcUcl, false})
	}
	return out
}

func wantBoot(t *testing.T, err error, sub string) {
	t.Helper()
	if !errors.Is(err, ErrBootEntry) || !strings.Contains(err.Error(), sub) {
		t.Fatalf("want ErrBootEntry with %q, got %v", sub, err)
	}
}

func unchanged(t *testing.T, ed *Editor, before []byte) {
	t.Helper()
	if after, err := ed.Bytes(); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("image changed: %v", err)
	}
}

func TestBootReplace(t *testing.T) {
	for _, c := range bootCases() {
		t.Run(c.name, func(t *testing.T) {
			fx, a := bootFx(t, c.e, c.comp, c.bare)
			ed := fx.editor(t)
			orig, _ := ed.Bytes()
			kernel := bootELF(c.e, a, 0)
			if got, _ := ed.ReadFile(bootPath); !bytes.Equal(got, kernel) {
				t.Fatal("fixture kernel")
			}
			be := ed.BootEntries()
			if len(be) != 1 {
				t.Fatal("boot entries")
			}
			for _, sl := range ed.BootSlots(&be[0]) {
				if sl.Formula == c.bare {
					t.Fatalf("formula %+v", sl)
				}
			}

			info, err := ed.Replace(bootPath, kernel)
			mustNil(t, err)
			if !info.InPlace || !info.BootFile {
				t.Fatalf("%+v", info)
			}
			unchanged(t, ed, orig)

			_, err = ed.Replace(bootPath, bootELF(c.e, a, 0x1000))
			wantBoot(t, err, "bound to")
			_, err = ed.Replace(bootPath, append(bytes.Clone(kernel), make([]byte, 0x4000)...))
			wantBoot(t, err, "would move")
			_, err = ed.Replace(bootPath, make([]byte, len(kernel)))
			wantBoot(t, err, "not an ELF file")
			other := bytes.Clone(kernel)
			copy(other[18:], c.e.u16(mSH))
			_, err = ed.Replace(bootPath, other)
			wantBoot(t, err, "machine")
			unchanged(t, ed, orig)

			// Same binding, other code: accepted, flags and mode kept.
			patched := bytes.Clone(kernel)
			patched[0x1500] ^= 0xff
			before, _ := ed.Lookup(bootPath)
			ino, mode, off := before.Ino, before.Mode, before.Offset
			_, err = ed.Replace(bootPath, patched)
			mustNil(t, err)
			after, _ := ed.Lookup(bootPath)
			if after.Ino != ino || after.Mode != mode || after.Offset != off {
				t.Fatalf("attributes changed: %#x %o %#x", after.Ino, after.Mode, after.Offset)
			}
			out, err := ed.Bytes()
			mustNil(t, err)
			img := fx.parse(t, out)
			if c, ok := img.ImageChecksum(); ok && !c.Valid() {
				t.Fatal("checksum")
			}
		})
	}
}

func TestBootELFProcessing(t *testing.T) {
	fx, a := bootFx(t, eLE, tcNone, false)
	ed := fx.editor(t)
	orig, _ := ed.Bytes()
	kernel := bootELF(eLE, a, 0)
	info, err := ed.ReplaceWith(bootPath, kernel, ReplaceOptions{ELF: ELFAuto})
	mustNil(t, err)
	if info.ELF.Processed || info.ELF.Reason != "bootstrap executable" {
		t.Fatalf("%+v", info.ELF)
	}
	unchanged(t, ed, orig)
	_, err = ed.ReplaceWith(bootPath, kernel, ReplaceOptions{ELF: ELFProcess})
	wantBoot(t, err, "ELF-processed")
	ed.AllowBootEdits(true)
	_, err = ed.ReplaceWith(bootPath, kernel, ReplaceOptions{ELF: ELFProcess})
	wantBoot(t, err, "ELF-processed")
	unchanged(t, ed, orig)
}

func TestBootDelete(t *testing.T) {
	for _, c := range bootCases() {
		t.Run(c.name, func(t *testing.T) {
			fx, _ := bootFx(t, c.e, c.comp, c.bare)
			ed := fx.editor(t)
			orig, _ := ed.Bytes()
			wantBoot(t, ed.Delete(bootPath), bootPath)
			_, err := ed.DeleteTree("proc")
			wantBoot(t, err, bootPath)
			wantBoot(t, ed.Delete("proc/boot/.script"), "boot script")
			err = ed.Batch(func() error {
				if _, err := ed.AddFile("bin/new", []byte("x"), nil); err != nil {
					return err
				}
				mustNil(t, ed.Delete("bin/tool"))
				return ed.Delete(bootPath)
			})
			wantBoot(t, err, bootPath)
			unchanged(t, ed, orig)
			mustNil(t, ed.Delete("proc/boot/libc.so"))
		})
	}
}

func TestBootRenameMove(t *testing.T) {
	for _, c := range bootCases() {
		t.Run(c.name, func(t *testing.T) {
			fx, _ := bootFx(t, c.e, c.comp, c.bare)
			ed := fx.editor(t)
			e0, _ := ed.Lookup(bootPath)
			want := *e0
			bootIno := ed.Image().Header.BootIno
			mustNil(t, ed.Rename(bootPath, "kernel2"))
			mustNil(t, ed.Move("proc/boot", "proc/b2"))
			err := ed.Batch(func() error {
				for i := range 200 {
					if _, err := ed.AddFile(strings.Repeat("n", 40)+string(rune('a'+i%26))+strings.Repeat("x", i), []byte("y"), nil); err != nil {
						return err
					}
				}
				return nil
			})
			mustNil(t, err)
			out, err := ed.Bytes()
			mustNil(t, err)
			img := fx.parse(t, out)
			if img.Header.BootIno != bootIno {
				t.Fatal("boot_ino changed")
			}
			var e *Entry
			for i := range img.Entries {
				if img.Entries[i].Path == "proc/b2/kernel2" {
					e = &img.Entries[i]
				}
			}
			if e == nil || e.Offset != want.Offset || e.Ino != want.Ino || e.Size != want.Size {
				t.Fatalf("kernel moved: %+v", e)
			}
			b, _ := img.FileBytes(e)
			k, _ := fx.parse(t, fx.data).FileBytes(&want)
			if !bytes.Equal(b, k) {
				t.Fatal("kernel bytes changed")
			}
		})
	}
}

func TestBootAllowEdits(t *testing.T) {
	fx, a := bootFx(t, eBE, tcNone, false)
	ed := fx.editor(t)
	ed.AllowBootEdits(true)
	info, err := ed.Replace(bootPath, append(bootELF(eBE, a, 0), make([]byte, 0x4000)...))
	mustNil(t, err)
	if info.InPlace {
		t.Fatal("expected a move")
	}
	mustNil(t, ed.Delete("proc/boot/.script"))
	mustNil(t, ed.Delete(bootPath))
	if len(ed.BootEntries()) != 0 {
		t.Fatal("still there")
	}
}

func TestBootFlagOnly(t *testing.T) {
	fx := buildFx(eLE, bootEntries(bootELF(eLE, 0, 0)), fxOpts{bare: true})
	ed := fx.editor(t)
	e, _ := ed.Lookup(bootPath)
	b, _ := ed.Bytes()
	copy(b[e.DirentOffset+4:], eLE.u32(e.Ino|InoProcessed|InoDataInPlace|InoBootstrap))
	end := len(b) - 4
	copy(b[end:], eLE.u32(ChecksumRegion(b[:end], LittleEndian)))
	ed2, err := NewEditor(fx.parse(t, b))
	mustNil(t, err)
	e2, _ := ed2.Lookup(bootPath)
	if !ed2.IsBootEntry(e2) {
		t.Fatal("flag not recognised")
	}
	wantBoot(t, ed2.Delete(bootPath), bootPath)
}

func TestBootStateCheck(t *testing.T) {
	fx, _ := bootFx(t, eLE, tcNone, true)
	ed := fx.editor(t)
	prev := ed.bootState()
	mustNil(t, ed.checkBootState(prev))
	for ino, p := range prev {
		moved := p
		moved.Offset += 4096
		wantBoot(t, ed.checkBootState(bootState{ino: moved}), "would move")
		flags := p
		flags.Ino ^= InoProcessed
		wantBoot(t, ed.checkBootState(bootState{ino: flags}), "flags")
	}
	wantBoot(t, ed.checkBootState(bootState{999: Entry{Path: "gone"}}), "removed")
}

func TestBootNonELF(t *testing.T) {
	for _, c := range matrix(nil) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			e, _ := ed.Lookup("bin/sh")
			if !ed.IsBootEntry(e) || ed.BootSlots(e) != nil {
				t.Fatal("bin/sh")
			}
			_, err := ed.Replace("bin/sh", make([]byte, e.Size+1))
			wantBoot(t, err, "")
			_, err = ed.Replace("bin/sh", make([]byte, e.Size))
			mustNil(t, err)
		})
	}
}

func TestBootDeleteImplicitDir(t *testing.T) {
	var ent []fxEntry
	for _, e := range bootEntries(bootELF(eLE, 0, 0)) {
		if e.kind != KindDir || e.path == "" {
			ent = append(ent, e)
		}
	}
	ed := buildFx(eLE, ent, fxOpts{bare: true, bootPath: bootPath}).editor(t)
	_, err := ed.DeleteTree("proc/")
	wantBoot(t, err, bootPath)
	n, err := ed.DeleteTree("/bin")
	if err != nil || n != 1 {
		t.Fatalf("implicit dir: %d %v", n, err)
	}
	if _, err := ed.DeleteTree("nothing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
