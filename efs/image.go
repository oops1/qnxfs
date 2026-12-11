package efs

import "bytes"

// Limits bounds parsing and reading work.
type Limits struct {
	MaxEntries      int // directory entries
	MaxFileSize     int // stored bytes per file
	MaxDecompressed int // decompressed bytes per file
	MaxDepth        int // directory nesting
}

// DefaultLimits returns 1M entries, 1 GiB files and depth 256.
func DefaultLimits() Limits {
	return Limits{MaxEntries: 1_000_000, MaxFileSize: 1 << 30, MaxDecompressed: 1 << 30, MaxDepth: 256}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxEntries <= 0 {
		l.MaxEntries = d.MaxEntries
	}
	if l.MaxFileSize <= 0 {
		l.MaxFileSize = d.MaxFileSize
	}
	if l.MaxDecompressed <= 0 {
		l.MaxDecompressed = d.MaxDecompressed
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = d.MaxDepth
	}
	return l
}

// Kind is the file type from the stat mode.
type Kind uint8

// Entry kinds.
const (
	KindUnknown Kind = iota
	KindDir
	KindFile
	KindSymlink
	KindFifo
	KindChar
	KindBlock
	KindSocket
	KindNamed
)

func (k Kind) String() string {
	if int(k) >= len(kindNames) {
		return "unknown"
	}
	return kindNames[k]
}

var kindNames = [...]string{"unknown", "dir", "file", "symlink", "fifo", "char", "block", "socket", "named"}

func kindOf(mode uint32) Kind {
	switch mode & 0xf000 {
	case 0x4000:
		return KindDir
	case 0x8000:
		return KindFile
	case 0xa000:
		return KindSymlink
	case 0x1000:
		return KindFifo
	case 0x2000:
		return KindChar
	case 0x6000:
		return KindBlock
	case 0xc000:
		return KindSocket
	case 0x5000:
		return KindNamed
	}
	return KindUnknown
}

// ExtentRef is one resolved data extent of an entry.
type ExtentRef struct {
	Ptr    ExtPtr
	Offset int // byte offset in the image
	Size   int
}

// Entry is one live directory entry.
type Entry struct {
	Path    string // slash separated, relative to the root
	RawName []byte
	Kind    Kind
	Mode    uint32
	UID     uint32
	GID     uint32
	Mtime   uint32
	Ctime   uint32
	Moves   uint8

	Size             int  // stored bytes
	Compressed       bool // inflator content
	UncompressedSize int  // from the inflator header, else Size
	Target           string

	Dirent  ExtPtr // pointer that reached the dirent
	Current ExtPtr // dirent after supersede resolution
	First   ExtPtr
	Extents []ExtentRef // directories have none
	Parent  int         // index in Entries, -1 for top level
}

// Omitted is a directory entry skipped as unreadable.
type Omitted struct {
	Parent string
	Ptr    ExtPtr
	Err    error
}

// BootInfo is the filesystem boot record.
type BootInfo struct {
	Location  ExtPtr
	RevMajor  uint8
	RevMinor  uint8
	UnitIndex uint16
	UnitTotal uint16
	UnitSpare uint16
	AlignPow2 uint16
	Root      ExtPtr
}

// Image is a parsed flash filesystem.
type Image struct {
	Endian     Endian
	UnitSize   int
	AlignPow2  uint
	Units      []Unit
	Boot       BootInfo
	Root       Entry // root directory; Path is empty
	Mountpoint string
	Entries    []Entry
	Omitted    []Omitted
	Trailing   int  // bytes after the last whole unit
	HasECC     bool // headers carry ECC (some images do not)

	data     []byte
	limits   Limits
	byLogi   map[uint16]int
	base     []int // first global head id per unit
	nheads   int
	refd     []bool // head referenced by the tree
	stamp    []uint32
	gen      uint32
	steps    int
	maxStep  int
	bootUnit int
	maxExt   int // largest data extent to write
	reserve  int // header slots to leave free per unit
}

// Detect cheaply checks for a flash filesystem at offset 0.
func Detect(data []byte) bool {
	_, pow2, ok := readUnitInfo(data)
	if !ok {
		return false
	}
	n := 1 << pow2
	if n > len(data) {
		n = len(data)
	}
	return bytes.Contains(data[:n], []byte(Signature))
}

// Parse parses an image with default limits.
func Parse(data []byte) (*Image, error) { return ParseWithLimits(data, Limits{}) }

// ParseWithLimits parses an image bounded by l.
func ParseWithLimits(data []byte, l Limits) (*Image, error) {
	endian, pow2, ok := readUnitInfo(data)
	if !ok {
		return nil, ErrNotEFS
	}
	img := &Image{Endian: endian, UnitSize: 1 << pow2, data: data, limits: l.withDefaults()}
	if len(data) < img.UnitSize {
		return nil, ErrTruncated
	}
	n := len(data) / img.UnitSize
	img.Trailing = len(data) % img.UnitSize
	img.Units = make([]Unit, n)
	for i := range img.Units {
		u := &img.Units[i]
		u.Index, u.Offset, u.Size = i, i*img.UnitSize, img.UnitSize
		img.parseHeads(u, data[u.Offset:u.Offset+u.Size])
	}
	return img.build(pow2, nil)
}

// reparse parses buf where only touched units changed.
func (img *Image) reparse(buf []byte, touched map[int]bool) (*Image, error) {
	ni := &Image{Endian: img.Endian, UnitSize: img.UnitSize, data: buf, limits: img.limits, Trailing: img.Trailing}
	ni.Units = make([]Unit, len(img.Units))
	placed := map[int]bool{}
	for i := range ni.Units {
		u := &ni.Units[i]
		if touched[i] {
			u.Index, u.Offset, u.Size = i, i*ni.UnitSize, ni.UnitSize
			ni.parseHeads(u, buf[u.Offset:u.Offset+u.Size])
			continue
		}
		o := &img.Units[i]
		*u = Unit{Index: i, Offset: o.Offset, Size: o.Size, Heads: o.Heads}
		placed[i] = true
	}
	pow2 := uint16(0)
	for 1<<pow2 < ni.UnitSize {
		pow2++
	}
	ni, err := ni.build(pow2, placed)
	if err == nil {
		ni.maxExt, ni.reserve = img.maxExt, img.reserve
	}
	return ni, err
}

// build finishes parsing once unit headers are read.
func (img *Image) build(pow2 uint16, placed map[int]bool) (*Image, error) {
	n := len(img.Units)
	if err := img.findBoot(); err != nil {
		return nil, err
	}
	img.base = make([]int, n)
	for i := range img.Units {
		if !placed[i] {
			img.placeText(&img.Units[i])
		}
		img.base[i] = img.nheads
		img.nheads += len(img.Units[i].Heads)
		for hi := range img.Units[i].Heads {
			if img.Units[i].Heads[hi].ECC != noECC {
				img.HasECC = true
			}
		}
	}
	img.classifyUnits(uint16(pow2))
	img.refd = make([]bool, img.nheads)
	img.stamp = make([]uint32, img.nheads)
	img.maxStep = 4*img.nheads + 1024
	if err := img.walkRoot(); err != nil {
		return nil, err
	}
	if placed == nil {
		img.maxExt, img.reserve = img.conventions()
	}
	return img, nil
}

// findBoot locates boot info and derives the alignment.
func (img *Image) findBoot() error {
	o := img.Endian.order()
	sig := []byte(Signature)
	for ui := range img.Units {
		u := &img.Units[ui]
		if len(u.Heads) < 3 || u.Heads[2].Type() != ExtSys {
			continue
		}
		h := &u.Heads[2]
		if h.TextSize < bootInfoSize {
			continue
		}
		for a := uint(0); a <= maxAlignPow2; a++ {
			off := uint64(h.RawOffset) << a
			if off+uint64(h.TextSize) > uint64(u.Size) {
				break
			}
			t := img.data[u.Offset+int(off):][:h.TextSize]
			// Layout: size rev sig[8] index total spare align root.
			if !bytes.Equal(t[bootSigOffset:bootSigOffset+len(sig)], sig) || uint(o.Uint16(t[18:])) != a {
				continue
			}
			if int(o.Uint16(t)) < bootInfoSize {
				return ErrBadBoot
			}
			img.AlignPow2 = a
			img.bootUnit = ui
			img.Boot = BootInfo{
				Location:  ExtPtr{Logical: nullLogical, Index: 2},
				RevMajor:  t[2],
				RevMinor:  t[3],
				UnitIndex: o.Uint16(t[12:]),
				UnitTotal: o.Uint16(t[14:]),
				UnitSpare: o.Uint16(t[16:]),
				AlignPow2: uint16(a),
				Root:      ExtPtr{o.Uint16(t[20:]), o.Uint16(t[22:])},
			}
			if img.Boot.UnitTotal == 0 {
				return ErrBadBoot
			}
			return nil
		}
	}
	return ErrNoBoot
}
