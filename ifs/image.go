package ifs

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// Image header constants.
const (
	ImageHeaderSize = 88 // fixed part of struct image_header
	ImageSignature  = "imagefs"

	ImageFlagBigEndian = 0x01
	ImageFlagReadOnly  = 0x02
	ImageFlagInoBits   = 0x04

	MaxOmittedDirents = 100_000
)

// File type mode bits.
const (
	SIfmt   = 0o170000
	SIfifo  = 0o010000
	SIfchr  = 0o020000
	SIfdir  = 0o040000
	SIfnam  = 0o050000
	SIfblk  = 0o060000
	SIfreg  = 0o100000
	SIflnk  = 0o120000
	SIfsock = 0o140000
)

const (
	attrSize           = 24
	fileDirentFixed    = attrSize + 8
	symlinkDirentFixed = attrSize + 4
	deviceDirentFixed  = attrSize + 8
)

// ImageHeader is the parsed image filesystem header.
type ImageHeader struct {
	ImageSize, HdrDirSize, DirOffset  int
	BootIno                           [4]uint32
	ScriptIno, ChainPaddr, MountFlags uint32
	Flags                             uint8
	Mountpoint                        string
	RawMountpoint                     []byte
}

// EntryKind is the type of a directory entry.
type EntryKind uint8

// Entry kinds.
const (
	KindDir EntryKind = iota
	KindFile
	KindSymlink
	KindChar
	KindBlock
	KindFifo
	KindNamed
	KindSocket
)

func (k EntryKind) String() string {
	names := [...]string{"dir", "file", "symlink", "char", "block", "fifo", "named", "socket"}
	if int(k) < len(names) {
		return names[k]
	}
	return "unknown"
}

// Entry is one directory entry of the image filesystem.
type Entry struct {
	Path    string
	RawPath []byte
	Kind    EntryKind

	Ino, Mode, UID, GID, Mtime uint32
	ExtattrOffset              uint16

	Offset, Size int // KindFile: offset from image header, size

	Target    string // KindSymlink
	RawTarget []byte

	Dev, Rdev uint32 // device kinds

	DirentOffset, DirentSize int // relative to image header
}

// Permissions returns mode & 07777.
func (e *Entry) Permissions() uint32 { return e.Mode & 0o7777 }

// OmittedDirent records a skipped zero-inode dirent.
type OmittedDirent struct {
	Offset, Size  int
	Mode          uint32
	ExtattrOffset uint16
}

func lossy(b []byte) string { return strings.ToValidUTF8(string(b), "\uFFFD") }

// cstring returns the bytes up to the first NUL.
func cstring(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

func matchesSignature(data []byte, off int) bool {
	return string(data[off:off+len(ImageSignature)]) == ImageSignature
}

// FindImageHeader returns the first "imagefs" signature offset.
func FindImageHeader(data []byte) (int, bool) {
	i := bytes.Index(data, []byte(ImageSignature))
	return i, i >= 0
}

// FindImageHeaderMatches returns every "imagefs" signature offset.
func FindImageHeaderMatches(data []byte) []int {
	var out []int
	for off := 0; off+len(ImageSignature) <= len(data); off++ {
		i := bytes.IndexByte(data[off:len(data)-len(ImageSignature)+1], 'i')
		if i < 0 {
			break
		}
		off += i
		if matchesSignature(data, off) {
			out = append(out, off)
		}
	}
	return out
}

// ParseImageHeader parses and validates the image header at offset.
func ParseImageHeader(data []byte, offset int) (ImageHeader, Endian, error) {
	if offset < 0 || offset > len(data) {
		return ImageHeader{}, 0, ErrBadOffset
	}
	b := data[offset:]
	if len(b) < ImageHeaderSize {
		return ImageHeader{}, 0, ErrTruncated
	}
	endian := endianFromImageFlags(b[7])
	o := endian.order()
	if string(b[:7]) != ImageSignature {
		return ImageHeader{}, 0, ErrBadImageHeader
	}
	h := ImageHeader{
		ImageSize:  int(o.Uint32(b[8:])),
		HdrDirSize: int(o.Uint32(b[12:])),
		DirOffset:  int(o.Uint32(b[16:])),
		ScriptIno:  o.Uint32(b[36:]),
		ChainPaddr: o.Uint32(b[40:]),
		MountFlags: o.Uint32(b[84:]),
		Flags:      b[7],
	}
	for i := range h.BootIno {
		h.BootIno[i] = o.Uint32(b[20+4*i:])
	}
	if err := ValidateImageHeader(data, offset, &h); err != nil {
		return ImageHeader{}, 0, err
	}
	end := min(h.DirOffset, len(b))
	raw := cstring(b[ImageHeaderSize:end])
	h.RawMountpoint = append([]byte(nil), raw...)
	h.Mountpoint = lossy(raw)
	return h, endian, nil
}

// ValidateImageHeader checks the recorded sizes against data.
func ValidateImageHeader(data []byte, headerOffset int, h *ImageHeader) error {
	if headerOffset < 0 || headerOffset > len(data) {
		return ErrBadOffset
	}
	available := len(data) - headerOffset
	if h.DirOffset < ImageHeaderSize ||
		h.DirOffset > h.HdrDirSize ||
		h.HdrDirSize < 0 ||
		h.ImageSize < h.HdrDirSize+4 ||
		h.ImageSize > available {
		return ErrBadImageHeader
	}
	return nil
}

// ParseDirents walks the dirent chain starting at dirPos.
func ParseDirents(data []byte, base, dirPos int, endian Endian) ([]Entry, error) {
	if base < 0 || dirPos < 0 {
		return nil, ErrBadOffset
	}
	entries, _, err := parseDirentsBounded(data, base, dirPos, len(data), len(data), endian, DefaultLimits())
	return entries, err
}

func parseDirentsBounded(data []byte, base, dirPos, dirEnd, dataEnd int, endian Endian, limits Limits) ([]Entry, []OmittedDirent, error) {
	var entries []Entry
	var omitted []OmittedDirent
	o := endian.order()
	pos := dirPos
	for {
		headerEnd := pos + 2
		if pos < 0 || headerEnd > dirEnd || headerEnd > dataEnd || headerEnd > len(data) {
			return nil, nil, &DirentError{Kind: UnterminatedDirents, Offset: pos}
		}
		size := int(o.Uint16(data[pos:]))
		if size == 0 {
			return entries, omitted, nil
		}
		if size < attrSize {
			return nil, nil, &DirentError{Kind: BadDirent, Offset: pos}
		}
		end := pos + size
		if end > dirEnd || end > dataEnd || end > len(data) {
			return nil, nil, &DirentError{Kind: BadDirent, Offset: pos}
		}
		dirent := data[pos:end]
		ino := o.Uint32(dirent[4:])
		mode := o.Uint32(dirent[8:])
		extattr := o.Uint16(dirent[2:])

		if ino == 0 {
			if len(omitted) < MaxOmittedDirents && pos >= base {
				omitted = append(omitted, OmittedDirent{Offset: pos - base, Size: size, Mode: mode, ExtattrOffset: extattr})
			}
			pos = end
			continue
		}

		e := Entry{
			Ino:           ino,
			Mode:          mode,
			GID:           o.Uint32(dirent[12:]),
			UID:           o.Uint32(dirent[16:]),
			Mtime:         o.Uint32(dirent[20:]),
			ExtattrOffset: extattr,
			DirentSize:    size,
		}
		if pos >= base {
			e.DirentOffset = pos - base
		}
		var err error
		switch mode & SIfmt {
		case SIfreg:
			err = parseFileEntry(&e, data, base, pos, dirent, o, dataEnd)
		case SIfdir:
			parseDirEntry(&e, dirent)
		case SIflnk:
			err = parseSymlinkEntry(&e, pos, dirent, endian)
		case SIfchr, SIfblk, SIfifo, SIfnam, SIfsock:
			err = parseDeviceEntry(&e, pos, dirent, endian)
		default:
			err = &DirentError{Kind: UnknownDirentType, Offset: pos}
		}
		if err != nil {
			return nil, nil, err
		}
		if len(entries) >= limits.MaxEntries {
			return nil, nil, ErrLimitsExceeded
		}
		entries = append(entries, e)
		pos = end
	}
}

func setPath(e *Entry, raw []byte) {
	e.RawPath = append([]byte(nil), raw...)
	e.Path = lossy(raw)
}

func parseFileEntry(e *Entry, data []byte, base, pos int, dirent []byte, o binary.ByteOrder, dataEnd int) error {
	if len(dirent) < fileDirentFixed {
		return &DirentError{Kind: BadDirent, Offset: pos}
	}
	off := int(o.Uint32(dirent[attrSize:]))
	size := int(o.Uint32(dirent[attrSize+4:]))
	setPath(e, cstring(dirent[fileDirentFixed:]))

	abs := base + off + size // each term < 2^32, base < len(data)
	if base < 0 || abs > dataEnd || abs > len(data) {
		return ErrBadOffset
	}
	e.Kind = KindFile
	e.Offset, e.Size = off, size
	return nil
}

func parseDirEntry(e *Entry, dirent []byte) {
	e.Kind = KindDir
	if len(dirent) > attrSize {
		setPath(e, cstring(dirent[attrSize:]))
	} else {
		setPath(e, nil)
	}
}

func parseSymlinkEntry(e *Entry, pos int, dirent []byte, endian Endian) error {
	bad := &DirentError{Kind: BadDirent, Offset: pos}
	if len(dirent) < symlinkDirentFixed {
		return bad
	}
	o := endian.order()
	symOffset := int(o.Uint16(dirent[attrSize:]))
	symSize := int(o.Uint16(dirent[attrSize+2:]))
	pathEnd := symlinkDirentFixed + symOffset
	if pathEnd > len(dirent) {
		return bad
	}
	setPath(e, cstring(dirent[symlinkDirentFixed:pathEnd]))
	e.Kind = KindSymlink
	if symSize == 0 {
		e.Target, e.RawTarget = "", []byte{}
		return nil
	}
	targetEnd := pathEnd + symSize
	if targetEnd > len(dirent) {
		return bad
	}
	raw := cstring(dirent[pathEnd:targetEnd])
	e.RawTarget = append([]byte(nil), raw...)
	e.Target = lossy(raw)
	return nil
}

func parseDeviceEntry(e *Entry, pos int, dirent []byte, endian Endian) error {
	if len(dirent) < deviceDirentFixed {
		return &DirentError{Kind: BadDirent, Offset: pos}
	}
	o := endian.order()
	e.Dev = o.Uint32(dirent[attrSize:])
	e.Rdev = o.Uint32(dirent[attrSize+4:])
	switch e.Mode & SIfmt {
	case SIfchr:
		e.Kind = KindChar
	case SIfblk:
		e.Kind = KindBlock
	case SIfnam:
		e.Kind = KindNamed
	case SIfsock:
		e.Kind = KindSocket
	default:
		e.Kind = KindFifo
	}
	setPath(e, cstring(dirent[deviceDirentFixed:]))
	return nil
}
