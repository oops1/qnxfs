package ifs

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrBootEntry reports an edit that would break a boot entry.
//
// mkifs binds the bootstrap executable (procnto) to the address of
// its data in the image; it cannot be re-bound, so it must not move
// or change its binding. AllowBootEdits lifts the check.
var ErrBootEntry = errors.New("boot entry is protected")

// AllowBootEdits lets Replace, Delete and DeleteTree change or
// remove boot entries and the boot script as before the guard.
// ELF processing of a boot entry stays refused.
func (ed *Editor) AllowBootEdits(on bool) { ed.allowBoot = on }

// IsBootEntry reports a file bound to its address in the image:
// listed in boot_ino or flagged as a bootstrap executable.
func (ed *Editor) IsBootEntry(e *Entry) bool {
	if e == nil || e.Kind != KindFile {
		return false
	}
	if e.Ino&InoBootstrap != 0 {
		return true
	}
	ino := e.Ino & inoNumberMask
	for _, b := range ed.view.Header.BootIno {
		if b != 0 && b&inoNumberMask == ino {
			return true
		}
	}
	return false
}

// BootEntries returns the boot entries of the image.
func (ed *Editor) BootEntries() []Entry {
	var out []Entry
	for i := range ed.view.Entries {
		if ed.IsBootEntry(&ed.view.Entries[i]) {
			out = append(out, ed.view.Entries[i])
		}
	}
	return out
}

func (ed *Editor) isScriptEntry(e *Entry) bool {
	si := ed.view.Header.ScriptIno & inoNumberMask
	return e.Kind == KindFile && si != 0 && e.Ino&inoNumberMask == si
}

// ELFLoad is one loadable segment of an ELF32 file.
type ELFLoad struct {
	Offset, Vaddr, Paddr, Filesz, Memsz uint32
}

// elfShape is what binds an ELF file to an address.
type elfShape struct {
	class, data byte
	machine     uint16
	entry       uint32
	phnum       int
	loads       []ELFLoad
}

func elfShapeOf(b []byte) (*elfShape, bool) {
	if len(b) < elfHdrSize || string(b[:4]) != "\x7fELF" || b[4] != 1 {
		return nil, false
	}
	var o binary.ByteOrder = binary.LittleEndian
	switch b[5] {
	case 1:
	case 2:
		o = binary.BigEndian
	default:
		return nil, false
	}
	s := &elfShape{class: b[4], data: b[5], machine: o.Uint16(b[18:]), entry: o.Uint32(b[24:])}
	phoff, n := int(o.Uint32(b[28:])), int(o.Uint16(b[44:]))
	if o.Uint16(b[42:]) != elfPhSize || phoff < elfHdrSize || phoff+n*elfPhSize > len(b) {
		return nil, false
	}
	s.phnum = n
	for i := range n {
		p := b[phoff+i*elfPhSize:]
		if o.Uint32(p) == ptLoad {
			s.loads = append(s.loads, ELFLoad{o.Uint32(p[4:]), o.Uint32(p[8:]), o.Uint32(p[12:]), o.Uint32(p[16:]), o.Uint32(p[20:])})
		}
	}
	return s, true
}

// ELFLoads returns the loadable segments of an ELF32 file.
func ELFLoads(b []byte) ([]ELFLoad, bool) {
	s, ok := elfShapeOf(b)
	if !ok {
		return nil, false
	}
	return s.loads, true
}

// imageBase is the physical address of the imagefs header.
func (ed *Editor) imageBase() (uint32, bool) {
	if !ed.boot {
		return 0, false
	}
	return ed.startup.ImagePaddr + uint32(ed.startup.StartupSize), true
}

func bootErr(p, f string, a ...any) error {
	return fmt.Errorf("%w: /%s: "+f, append([]any{ErrBootEntry, p}, a...)...)
}

// checkBootReplace allows only in-place content bound as before.
func (ed *Editor) checkBootReplace(e *Entry, content []byte, inPlace bool) error {
	if !inPlace {
		return bootErr(e.Path, "would move from %#x", e.Offset)
	}
	old, _ := ed.view.FileBytes(e)
	was, ok := elfShapeOf(old)
	if !ok {
		if len(content) > e.Size {
			return bootErr(e.Path, "would grow from %d to %d bytes", e.Size, len(content))
		}
		return nil
	}
	ns, ok := elfShapeOf(content)
	switch {
	case !ok:
		return bootErr(e.Path, "not an ELF file")
	case ns.class != was.class || ns.data != was.data || ns.machine != was.machine:
		return bootErr(e.Path, "machine %d, class or byte order differs from %d", ns.machine, was.machine)
	case ns.phnum != was.phnum || len(ns.loads) != len(was.loads):
		return bootErr(e.Path, "%d program headers, slot has %d", ns.phnum, was.phnum)
	}
	slots := ed.BootSlots(e)
	for i, l := range ns.loads {
		w := was.loads[i]
		if l.Offset != w.Offset || l.Vaddr != w.Vaddr || l.Paddr != slots[i].Paddr {
			return bootErr(e.Path, "segment %d bound to %#x (vaddr %#x), slot is %#x (vaddr %#x)",
				i, l.Paddr, l.Vaddr, slots[i].Paddr, w.Vaddr)
		}
	}
	return nil
}

// BootSlot is the address a loadable segment of a boot entry
// is bound to.
type BootSlot struct {
	ELFLoad
	// Formula is set when Paddr equals image base + data offset
	// + segment offset, the address mkifs binds to.
	Formula bool
}

// BootSlots returns the bound segments of a boot entry; nil for
// a non-ELF file. An image that disagrees with the formula keeps
// its own addresses as the slot.
func (ed *Editor) BootSlots(e *Entry) []BootSlot {
	b, ok := ed.view.FileBytes(e)
	if !ok {
		return nil
	}
	s, ok := elfShapeOf(b)
	if !ok {
		return nil
	}
	base, known := ed.imageBase()
	out := make([]BootSlot, len(s.loads))
	for i, l := range s.loads {
		out[i] = BootSlot{l, known && l.Paddr == base+uint32(e.Offset)+l.Offset}
	}
	return out
}

// checkBootRemove refuses removing boot or script entries.
func (ed *Editor) checkBootRemove(set map[int]bool) error {
	if ed.allowBoot {
		return nil
	}
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if !set[e.DirentOffset] {
			continue
		}
		if ed.IsBootEntry(e) {
			return bootErr(e.Path, "boot program cannot be deleted")
		}
		if ed.isScriptEntry(e) {
			return bootErr(e.Path, "boot script cannot be deleted")
		}
	}
	return nil
}

// bootState records where boot entries are.
type bootState map[uint32]Entry

func (ed *Editor) bootState() bootState {
	if ed.allowBoot {
		return nil
	}
	s := bootState{}
	for _, e := range ed.BootEntries() {
		s[e.Ino&inoNumberMask] = e
	}
	return s
}

// checkBootState verifies boot entries did not move or vanish.
func (ed *Editor) checkBootState(prev bootState) error {
	for ino, p := range prev {
		var now *Entry
		for i := range ed.view.Entries {
			e := &ed.view.Entries[i]
			if e.Kind == KindFile && e.Ino&inoNumberMask == ino {
				now = e
				break
			}
		}
		switch {
		case now == nil:
			return bootErr(p.Path, "boot entry removed")
		case now.Offset != p.Offset:
			return bootErr(p.Path, "would move from %#x to %#x", p.Offset, now.Offset)
		case now.Ino != p.Ino:
			return bootErr(p.Path, "inode flags changed from %#x to %#x", p.Ino, now.Ino)
		}
	}
	return nil
}
