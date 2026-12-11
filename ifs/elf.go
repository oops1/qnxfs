package ifs

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ELFMode selects how AddFile and ReplaceWith store ELF files.
type ELFMode int

// ELF storage modes; the zero value stores files as given.
const (
	ELFRaw     ELFMode = iota // store as given, like mkifs [+raw]
	ELFProcess                // process like mkifs or fail
	ELFAuto                   // process suitable ELF files, else raw
)

func (m ELFMode) String() string {
	switch m {
	case ELFRaw:
		return "raw"
	case ELFProcess:
		return "process"
	case ELFAuto:
		return "auto"
	}
	return fmt.Sprintf("ELFMode(%d)", int(m))
}

// ELFData selects where a processed file's data segment is used.
type ELFData int

// Data segment placement; the default follows mkifs.
const (
	ELFDataDefault ELFData = iota // libraries in place, executables copied
	ELFDataCopy                   // copied to RAM; p_paddr 0
	ELFDataInPlace                // used from the image; runs once
)

// Inode flag bits mkifs sets on processed ELF files.
const (
	InoProcessed   = 0x80000000 // every processed ELF file
	InoDataInPlace = 0x40000000 // data segment used in place
	InoBootstrap   = 0x20000000 // bootstrap executable; never set here
	sIsVTX         = 0o1000     // mkifs sets it on copied-data executables
)

// Errors of ELF processing.
var (
	ErrNotELF         = errors.New("not an ELF file")
	ErrELFUnsupported = errors.New("ELF file cannot be processed")
)

// ELFOptions control ProcessELF.
type ELFOptions struct {
	Machine uint16 // required e_machine; 0 accepts any
	Endian  Endian // required byte order
	Addr    uint32 // physical address of the file's first byte
	Data    ELFData
}

// ELFReport describes what ProcessELF did or why it did not.
type ELFReport struct {
	Processed     bool
	Reason        string // why the file was stored raw
	Type          uint16 // ET_EXEC 2, ET_DYN 3
	Machine       uint16
	Removed       []string // section names dropped
	Kept          []string // section names kept
	ZeroedBytes   int      // bytes after the kept data cleared
	TextPaddr     uint32
	DataPaddr     uint32
	DataInPlace   bool
	AlreadyStrict bool // input needed no stripping
}

const (
	elfHdrSize = 52
	elfPhSize  = 32
	elfShSize  = 40
	ptLoad     = 1
	etExec     = 2
	etDyn      = 3
	shtStrtab  = 3
	elfPage    = 4096
)

// elfFile is a checked ELF32 file.
type elfFile struct {
	b        []byte
	o        binary.ByteOrder
	endian   Endian
	typ      uint16
	machine  uint16
	phoff    int
	phnum    int
	shoff    int
	shnum    int
	shstrndx int
	text     int // index of the first PT_LOAD
	data     int // index of the second PT_LOAD
}

func elfErr(f string, a ...any) error {
	return fmt.Errorf("%w: "+f, append([]any{ErrELFUnsupported}, a...)...)
}

// parseELF checks the parts of an ELF32 file processing touches.
func parseELF(b []byte) (*elfFile, error) {
	if len(b) < 4 || string(b[:4]) != "\x7fELF" {
		return nil, ErrNotELF
	}
	if len(b) < elfHdrSize {
		return nil, elfErr("truncated header")
	}
	if b[4] != 1 {
		return nil, elfErr("not 32-bit")
	}
	f := &elfFile{b: b}
	switch b[5] {
	case 1:
		f.o, f.endian = binary.LittleEndian, LittleEndian
	case 2:
		f.o, f.endian = binary.BigEndian, BigEndian
	default:
		return nil, elfErr("bad data encoding %d", b[5])
	}
	o := f.o
	f.typ, f.machine = o.Uint16(b[16:]), o.Uint16(b[18:])
	if f.typ != etExec && f.typ != etDyn {
		return nil, elfErr("type %d is not an executable or shared object", f.typ)
	}
	f.phoff, f.shoff = int(o.Uint32(b[28:])), int(o.Uint32(b[32:]))
	f.phnum, f.shnum, f.shstrndx = int(o.Uint16(b[44:])), int(o.Uint16(b[48:])), int(o.Uint16(b[50:]))
	if o.Uint16(b[42:]) != elfPhSize || f.phnum == 0 || f.phoff < elfHdrSize || f.phoff+f.phnum*elfPhSize > len(b) {
		return nil, elfErr("bad program header table")
	}
	f.text, f.data = -1, -1
	for i := 0; i < f.phnum; i++ {
		p := f.ph(i)
		off, fsz := int(o.Uint32(p[4:])), int(o.Uint32(p[16:]))
		if off+fsz > len(b) || off < 0 || fsz < 0 {
			return nil, elfErr("segment %d outside the file", i)
		}
		if o.Uint32(p) != ptLoad {
			continue
		}
		switch {
		case f.text < 0:
			f.text = i
		case f.data < 0:
			f.data = i
		default:
			return nil, elfErr("more than two loadable segments")
		}
	}
	if f.text < 0 || f.data < 0 {
		return nil, elfErr("not exactly two loadable segments")
	}
	if f.shnum > 0 {
		if o.Uint16(b[46:]) != elfShSize || f.shoff+f.shnum*elfShSize > len(b) || f.shstrndx >= f.shnum {
			return nil, elfErr("bad section header table")
		}
		for i := 0; i < f.shnum; i++ {
			s := f.sh(i)
			if o.Uint32(s[4:]) != 8 && int(o.Uint32(s[16:]))+int(o.Uint32(s[20:])) > len(b) {
				return nil, elfErr("section %d outside the file", i)
			}
		}
	}
	return f, nil
}

func (f *elfFile) ph(i int) []byte { return f.b[f.phoff+i*elfPhSize:][:elfPhSize] }
func (f *elfFile) sh(i int) []byte { return f.b[f.shoff+i*elfShSize:][:elfShSize] }

func (f *elfFile) secName(i int) string {
	st := f.sh(f.shstrndx)
	off, size := int(f.o.Uint32(st[16:])), int(f.o.Uint32(st[20:]))
	n := int(f.o.Uint32(f.sh(i)))
	if n >= size {
		return ""
	}
	s := f.b[off+n : off+size]
	for k, c := range s {
		if c == 0 {
			return string(s[:k])
		}
	}
	return string(s)
}

// phase is p_vaddr - p_offset of the text segment, modulo a page.
func (f *elfFile) phase() int {
	p := f.ph(f.text)
	return int(f.o.Uint32(p[8:])-f.o.Uint32(p[4:])) & (elfPage - 1)
}

// keptEnd is where mkifs puts the section header table.
func (f *elfFile) keptEnd() int {
	end := f.phoff + f.phnum*elfPhSize
	for i := 0; i < f.phnum; i++ {
		p := f.ph(i)
		// Headers with p_flags 0 are not kept (observed).
		if f.o.Uint32(p[24:]) != 0 {
			end = max(end, int(f.o.Uint32(p[4:])+f.o.Uint32(p[16:])))
		}
	}
	return end
}

// inOutputForm reports a section table as ProcessELF writes it.
func (f *elfFile) inOutputForm(shoff, removed int) bool {
	return removed == 0 && f.shnum > 0 && f.shoff == shoff && f.shstrndx == f.shnum-1
}

func keepSection(name string) bool { return name == "QNX_info" || name == "QNX_usage" }

// ProcessELF prepares an executable or shared library for the image.
//
// It does what mkifs was observed to do to ordinary files: sections
// other than QNX_info and QNX_usage are dropped, a new section header
// table and the kept sections follow the last kept segment, the rest
// of the file is zeroed (the length is kept), and p_paddr of the
// text segment, and of the data segment if used in place, is set to
// its address in the image. Segment contents are not changed; nothing
// is relocated or linked. Processing a processed file at the same
// address changes nothing. Errors wrap ErrNotELF or ErrELFUnsupported.
func ProcessELF(data []byte, opt ELFOptions) ([]byte, ELFReport, error) {
	f, err := parseELF(data)
	if err != nil {
		return nil, ELFReport{Reason: err.Error()}, err
	}
	r := ELFReport{Type: f.typ, Machine: f.machine}
	switch {
	case opt.Machine != 0 && f.machine != opt.Machine:
		err = elfErr("machine %d, image is %d", f.machine, opt.Machine)
	case f.endian != opt.Endian:
		err = elfErr("byte order differs from the image")
	}
	if err != nil {
		r.Reason = err.Error()
		return nil, r, err
	}
	o := f.o
	type kept struct {
		hdr  []byte
		body []byte
		name string
	}
	var ks []kept
	for i := 1; i < f.shnum; i++ {
		if i == f.shstrndx {
			continue
		}
		n := f.secName(i)
		s := f.sh(i)
		if !keepSection(n) || o.Uint32(s[4:]) == 8 {
			r.Removed = append(r.Removed, n)
			continue
		}
		off, size := o.Uint32(s[16:]), o.Uint32(s[20:])
		ks = append(ks, kept{s, data[off : off+size], n})
		r.Kept = append(r.Kept, n)
	}
	shoff := f.keptEnd()
	if !f.inOutputForm(shoff, len(r.Removed)) {
		// mkifs writes them in reverse input order (observed).
		for i, j := 0, len(ks)-1; i < j; i, j = i+1, j-1 {
			ks[i], ks[j] = ks[j], ks[i]
		}
		for i, k := range ks {
			r.Kept[i] = k.name
		}
	}
	end := shoff
	var strtab []byte
	if len(ks) > 0 {
		strtab = append([]byte{0}, ".shstrtab\x00"...)
		end += (len(ks) + 2) * elfShSize
		for _, k := range ks {
			end += len(k.body)
		}
		for _, k := range ks {
			strtab = append(append(strtab, k.name...), 0)
		}
		end += len(strtab)
	}
	out := make([]byte, max(len(data), end))
	copy(out, data[:shoff])
	r.ZeroedBytes = len(out) - end
	o.PutUint32(out[32:], 0)
	o.PutUint16(out[46:], 0)
	o.PutUint16(out[48:], 0)
	o.PutUint16(out[50:], 0)
	if len(ks) > 0 {
		n := len(ks) + 2
		o.PutUint32(out[32:], uint32(shoff))
		o.PutUint16(out[46:], elfShSize)
		o.PutUint16(out[48:], uint16(n))
		o.PutUint16(out[50:], uint16(n-1))
		pos := shoff + n*elfShSize
		name := 1 + len(".shstrtab\x00")
		for i, k := range ks {
			h := out[shoff+(i+1)*elfShSize:]
			copy(h[:elfShSize], k.hdr)
			o.PutUint32(h, uint32(name))
			o.PutUint32(h[16:], uint32(pos))
			o.PutUint32(h[20:], uint32(len(k.body)))
			pos += copy(out[pos:], k.body)
			name += len(k.name) + 1
		}
		h := out[shoff+(n-1)*elfShSize:]
		o.PutUint32(h, 1)
		o.PutUint32(h[4:], shtStrtab)
		o.PutUint32(h[16:], uint32(pos))
		o.PutUint32(h[20:], uint32(len(strtab)))
		o.PutUint32(h[32:], 1)
		copy(out[pos:], strtab)
	}
	r.DataInPlace = opt.Data == ELFDataInPlace || opt.Data == ELFDataDefault && f.typ == etDyn
	text := out[f.phoff+f.text*elfPhSize:]
	r.TextPaddr = opt.Addr + o.Uint32(text[4:])
	o.PutUint32(text[12:], r.TextPaddr)
	dp := out[f.phoff+f.data*elfPhSize:]
	if r.DataInPlace {
		r.DataPaddr = opt.Addr + o.Uint32(dp[4:])
	}
	o.PutUint32(dp[12:], r.DataPaddr)
	r.Processed = true
	r.AlreadyStrict = len(r.Removed) == 0
	return out, r, nil
}

// ELFPhase returns the in-page offset the file's text needs.
//
// A processed file must start at a physical address a with
// a mod 4096 equal to this value, so its text maps in place.
func ELFPhase(data []byte) (int, error) {
	f, err := parseELF(data)
	if err != nil {
		return 0, err
	}
	return f.phase(), nil
}
