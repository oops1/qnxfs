package ifs

import (
	"cmp"
	"fmt"
)

// ReplaceOptions select how ReplaceWith stores content.
type ReplaceOptions struct {
	ELF     ELFMode
	ELFData ELFData
}

// ReplaceWith is Replace with ELF processing options.
//
// A processed file is placed at the page phase its text needs (in
// place only if the old offset has it) and its inode flags and
// mode get the mkifs bits. ELFRaw behaves exactly like Replace.
func (ed *Editor) ReplaceWith(path string, content []byte, o ReplaceOptions) (ReplaceInfo, error) {
	if e := ed.lookup(path); e != nil && ed.IsBootEntry(e) && o.ELF != ELFRaw {
		r := ELFReport{Reason: "bootstrap executable"}
		if o.ELF == ELFProcess {
			return ReplaceInfo{ELF: r}, bootErr(e.Path, "bootstrap executable cannot be ELF-processed")
		}
		info, err := ed.replace(path, content, nil)
		info.ELF = r
		return info, err
	}
	ep, r, err := ed.elfPlanFor(content, o.ELF, o.ELFData)
	if err != nil {
		return ReplaceInfo{ELF: r}, err
	}
	if ep == nil {
		info, err := ed.replace(path, content, nil)
		info.ELF = r
		return info, err
	}
	return ed.replace(path, ep.pre, ep)
}

// elfPlan is a file to be processed once its offset is known.
type elfPlan struct {
	src, pre []byte // input; output at address 0
	opt      ELFOptions
	base     uint32
	phase    int
	inPlace  bool
	report   ELFReport
}

func (p *elfPlan) need() int {
	return (p.phase - int(p.base%elfPage) + elfPage) % elfPage
}

func (p *elfPlan) fits(off int) bool { return off%elfPage == p.need() }

// offset is the first offset at or after start with the right phase.
func (p *elfPlan) offset(start int) int {
	off := start - start%elfPage + p.need()
	if off < start {
		off += elfPage
	}
	return off
}

func (p *elfPlan) process(off int) ([]byte, error) {
	o := p.opt
	o.Addr = p.base + uint32(off)
	out, r, err := ProcessELF(p.src, o)
	p.report = r
	return out, err
}

func (p *elfPlan) ino(i uint32) uint32 {
	i = i&^(InoProcessed|InoDataInPlace) | InoProcessed
	if p.inPlace {
		i |= InoDataInPlace
	}
	return i
}

func (p *elfPlan) mode(m uint32) uint32 {
	m &^= sIsVTX
	if !p.inPlace {
		m |= sIsVTX
	}
	return m
}

// elfPlanFor decides whether content is processed; nil means raw.
func (ed *Editor) elfPlanFor(content []byte, mode ELFMode, data ELFData) (*elfPlan, ELFReport, error) {
	if mode == ELFRaw {
		return nil, ELFReport{Reason: "raw mode"}, nil
	}
	fail := func(err error) (*elfPlan, ELFReport, error) {
		r := ELFReport{Reason: err.Error()}
		if mode == ELFAuto {
			return nil, r, nil
		}
		return nil, r, err
	}
	f, err := parseELF(content)
	if err != nil {
		return fail(err)
	}
	machine, base, why := ed.elfTarget()
	switch {
	case why != "":
		return fail(fmt.Errorf("%w: %s", ErrELFUnsupported, why))
	case machine == 0 && mode == ELFAuto:
		return fail(fmt.Errorf("%w: image machine unknown", ErrELFUnsupported))
	}
	opt := ELFOptions{Machine: machine, Endian: ed.endian, Data: data}
	pre, r, err := ProcessELF(content, opt)
	if err != nil {
		return fail(err)
	}
	return &elfPlan{src: content, pre: pre, opt: opt, base: base, phase: f.phase(), inPlace: r.DataInPlace, report: r}, r, nil
}

// elfTarget finds the image's machine and the physical address of
// its imagefs header; why is set when the address is unknown.
func (ed *Editor) elfTarget() (machine uint16, base uint32, why string) {
	machines := map[uint16]int{}
	bases := map[uint32]int{}
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		b, ok := ed.view.FileBytes(e)
		if e.Kind != KindFile || !ok {
			continue
		}
		f, err := parseELF(b)
		if err != nil {
			continue
		}
		machines[f.machine]++
		if e.Ino&InoProcessed != 0 {
			p := f.ph(f.text)
			bases[f.o.Uint32(p[12:])-f.o.Uint32(p[4:])-uint32(e.Offset)]++
		}
	}
	if ed.boot && ed.startup.Machine != 0 {
		machine = uint16(ed.startup.Machine)
	} else {
		machine = majority(machines)
	}
	switch {
	case len(bases) > 0:
		base = majority(bases)
	case ed.boot:
		base = ed.startup.ImagePaddr + uint32(ed.startup.StartupSize)
	default:
		why = "no startup header or processed ELF file gives the image address"
	}
	return machine, base, why
}

func majority[K cmp.Ordered](m map[K]int) K {
	var best K
	n := 0
	for k, c := range m {
		if c > n || c == n && k < best {
			best, n = k, c
		}
	}
	return best
}
