package ifs

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Editor errors, matched with errors.Is.
var (
	ErrNotFound    = errors.New("entry not found")
	ErrNotFile     = errors.New("entry is not a regular file")
	ErrDirNotEmpty = errors.New("directory is not empty")
	ErrTooLarge    = errors.New("content too large for image")
	ErrNoSpace     = errors.New("image grew beyond the padding before following data")
)

var errDeleteRoot = errors.New("cannot delete the root directory")

// Dirent field offsets of struct image_file.
const (
	direntOffsetField = attrSize
	direntSizeField   = attrSize + 4
	inoNumberMask     = 0x0fffffff
)

// ReplaceInfo describes where replaced content was written.
type ReplaceInfo struct {
	InPlace              bool // content written into the old extent
	OldOffset, NewOffset int  // relative to image header
	OldSize, NewSize     int
	BootFile             bool // listed in BootIno or ScriptIno
	ELF                  ELFReport
}

// Editor edits an IFS image in memory without moving untouched data.
//
// Edits never move data of other entries; the dirent table moves
// only when it cannot grow in place. Bytes re-emits the container
// with the original compression and patched startup header fields.
type Editor struct {
	orig []byte // original container, immutable

	boot             bool
	startup          StartupHeader
	startupOff       int
	startupEnd       int
	storedEnd        int
	tail             []byte // uncompressed: stored bytes after the region
	comp             Compress
	gz               bool
	startupValid     bool
	origRegionLength int
	origRegion       []byte      // original uncompressed region
	chunks           []origChunk // nil: no chunk reuse
	chainTail        []byte      // LZO/UCL: stored bytes after terminator
	sumTrailer       bool        // chainTail is pad plus image checksum

	pre, fs, post []byte // region = pre + image(ImageSize) + post
	endian        Endian
	limits        Limits

	buf   []byte // view buffer: prefix + fs + post
	hdr   int    // offset of fs in buf
	sum   uint32 // word sum of fs[:len(fs)-4]
	batch *batchState
	group *[]groupRec // MkdirAll undo inside a batch

	allowBoot bool // AllowBootEdits

	view      *Image
	dirty     bool
	markDirty bool     // only the startup mark changed
	enc       *encoded // cached stored bytes, nil when stale
}

// encoded is the stored form of the current region.
type encoded struct {
	stored         []byte
	reused, chunks int
}

// OpenEditor parses data and returns an editor for it.
func OpenEditor(data []byte) (*Editor, error) {
	img, err := Parse(data)
	if errors.Is(err, ErrBadStartupHeader) {
		// Bare imagefs behind unrelated bytes.
		if bare, e2 := ParseImagefs(data); e2 == nil {
			img, err = bare, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return NewEditor(img)
}

// NewEditor returns an editor over a private copy of img.
//
// Bytes before the startup header, earlier images included, are kept.
func NewEditor(img *Image) (*Editor, error) {
	if img == nil || img.source == nil {
		return nil, errors.New("qnxifs: nil image")
	}
	ed := &Editor{
		orig:   bytes.Clone(img.source),
		endian: img.Endian,
		limits: DefaultLimits(),
	}
	ed.limits.MaxEntries = max(ed.limits.MaxEntries, len(img.Entries)+len(img.Omitted)+1)
	ed.limits.MaxMountpointLen = max(ed.limits.MaxMountpointLen, len(img.Header.RawMountpoint))
	hdr, size := img.HeaderOffset, img.Header.ImageSize
	if hdr < 0 || hdr+size > len(img.Filesystem) {
		return nil, ErrBadOffset
	}

	var region []byte
	regionHdr := hdr
	if img.Startup == nil {
		region = ed.orig
	} else {
		ed.boot = true
		ed.startup = *img.Startup
		ed.startupOff = img.StartupOffset
		ed.startupEnd = img.StartupOffset + img.Startup.StartupSize
		ed.storedEnd = img.StartupOffset + img.Startup.StoredSize
		ed.comp = img.Startup.Compress
		ed.gz = img.GzipFramed
		if c, ok := img.StartupChecksum(); ok && c.Valid() {
			ed.startupValid = true
		}
		if ed.storedEnd > len(ed.orig) || ed.startupEnd > ed.storedEnd {
			return nil, ErrBadStartupHeader
		}
		if ed.comp == CompressNone {
			fsEnd := len(img.Filesystem)
			if fsEnd < ed.startupEnd || fsEnd > ed.storedEnd || hdr < ed.startupEnd {
				return nil, ErrBadOffset
			}
			region = ed.orig[ed.startupEnd:fsEnd]
			ed.tail = ed.orig[fsEnd:ed.storedEnd]
			regionHdr = hdr - ed.startupEnd
		} else {
			region = fullRegion(ed.orig[ed.startupEnd:ed.storedEnd], img)
			ed.chunks = chunkTable(ed.orig[ed.startupEnd:ed.storedEnd], region, ed.comp)
			if ed.chunks != nil {
				ed.origRegion = region
			}
			if ed.comp == CompressLzo || ed.comp == CompressUcl {
				ed.chainTail, _ = chainTail(ed.orig[ed.startupOff:ed.storedEnd], ed.startup.StartupSize)
				c, ok := img.StoredChecksum()
				ed.sumTrailer = ok && c.Valid()
			}
		}
	}
	ed.origRegionLength = len(region)
	ed.pre = bytes.Clone(region[:regionHdr])
	ed.post = bytes.Clone(region[regionHdr+size:])
	var buf []byte
	if ed.boot && ed.comp == CompressNone {
		buf = append(buf, ed.orig[:ed.startupEnd]...)
	}
	buf = append(buf, ed.pre...)
	ed.hdr = len(buf)
	buf = append(buf, region[regionHdr:regionHdr+size]...)
	buf = append(buf, ed.post...)
	fs := buf[ed.hdr : ed.hdr+size]
	if err := ed.install(buf, size, -ChecksumRegion(fs[:max(size-4, 0)], ed.endian)); err != nil {
		return nil, err
	}
	return ed, nil
}

// fullRegion decodes the whole compressed region, keeping extra bytes.
func fullRegion(stored []byte, img *Image) []byte {
	lim := DefaultLimits()
	lim.MaxDecompressed = max(lim.MaxDecompressed, len(img.Filesystem))
	dec, err := DecompressRegion(stored, img.Startup.Compress, lim)
	if err != nil || !bytes.HasPrefix(dec, img.Filesystem) {
		return bytes.Clone(img.Filesystem)
	}
	return dec
}

// install makes buf the current region and refreshes the view.
func (ed *Editor) install(buf []byte, size int, sum uint32) error {
	hdr := ed.hdr
	parts, err := filesystemParts(buf, hdr, ed.limits)
	if err != nil {
		return err
	}
	v := &Image{
		HeaderOffset: hdr,
		Header:       parts.header,
		Endian:       parts.endian,
		Entries:      parts.entries,
		Omitted:      parts.omitted,
		Filesystem:   buf,
		source:       buf,
	}
	if ed.boot {
		s := ed.startup
		v.Startup = &s
		v.StartupOffset = ed.startupOff
		v.GzipFramed = ed.gz
		v.source = ed.orig
	}
	ed.buf, ed.fs, ed.sum, ed.view, ed.enc = buf, buf[hdr:hdr+size], sum, v, nil
	return nil
}

// reinstall installs restored bytes; they parsed before.
func (ed *Editor) reinstall(buf []byte, size int, sum uint32) {
	if err := ed.install(buf, size, sum); err != nil {
		panic("qnxifs: restored image does not parse: " + err.Error())
	}
}

// Image returns the current parsed view; treat it as read-only.
//
// Outside a batch a view stays valid after later edits; inside a
// batch only until the next operation.
//
// For bootable images Startup and RawBytes describe the original
// container; Bytes applies the size updates.
func (ed *Editor) Image() *Image { return ed.view }

// Dirty reports whether the image or its mark was modified.
func (ed *Editor) Dirty() bool { return ed.dirty || ed.markDirty }

func cleanPath(path string) string { return strings.TrimLeft(path, "/") }

func (ed *Editor) lookup(path string) *Entry {
	p := cleanPath(path)
	for i := range ed.view.Entries {
		if ed.view.Entries[i].Path == p {
			return &ed.view.Entries[i]
		}
	}
	return nil
}

// Lookup finds an entry by path; a leading "/" is ignored.
func (ed *Editor) Lookup(path string) (*Entry, bool) {
	e := ed.lookup(path)
	return e, e != nil
}

// ReadFile returns a copy of a regular file's content.
func (ed *Editor) ReadFile(path string) ([]byte, error) {
	e := ed.lookup(path)
	if e == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e.Kind != KindFile {
		return nil, fmt.Errorf("%w: %s", ErrNotFile, path)
	}
	b, ok := ed.view.FileBytes(e)
	if !ok {
		return nil, ErrBadOffset
	}
	return bytes.Clone(b), nil
}

func isChild(parent, p string) bool {
	if parent == "" {
		return p != ""
	}
	return strings.HasPrefix(p, parent+"/")
}

// Delete removes a file, symlink, device or empty directory.
func (ed *Editor) Delete(path string) error {
	e := ed.lookup(path)
	if e == nil {
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e.Path == "" {
		return errDeleteRoot
	}
	if e.Kind == KindDir {
		for i := range ed.view.Entries {
			if isChild(e.Path, ed.view.Entries[i].Path) {
				return fmt.Errorf("%w: %s", ErrDirNotEmpty, path)
			}
		}
	}
	return ed.remove(map[int]bool{e.DirentOffset: true})
}

// DeleteTree removes an entry and everything under it. A directory
// implied only by its entries' paths is removed with them.
func (ed *Editor) DeleteTree(path string) (int, error) {
	e := ed.lookup(path)
	p := strings.Trim(path, "/")
	if p == "" {
		return 0, errDeleteRoot
	}
	set := map[int]bool{}
	if e != nil {
		set[e.DirentOffset] = true
	}
	if e == nil || e.Kind == KindDir {
		for i := range ed.view.Entries {
			if isChild(p, ed.view.Entries[i].Path) {
				set[ed.view.Entries[i].DirentOffset] = true
			}
		}
	}
	if len(set) == 0 {
		return 0, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if err := ed.remove(set); err != nil {
		return 0, err
	}
	return len(set), nil
}

func overlaps(a, b *Entry) bool {
	return a.Size > 0 && b.Size > 0 && a.Offset < b.Offset+b.Size && b.Offset < a.Offset+a.Size
}

// shared reports whether another kept file overlaps e.
func (ed *Editor) shared(e *Entry, skip map[int]bool) bool {
	for i := range ed.view.Entries {
		o := &ed.view.Entries[i]
		if o.Kind == KindFile && !skip[o.DirentOffset] && overlaps(e, o) {
			return true
		}
	}
	return false
}

// remove drops the dirents at the given offsets.
func (ed *Editor) remove(set map[int]bool) error {
	if err := ed.checkBootRemove(set); err != nil {
		return err
	}
	h := ed.view.Header
	o := ed.endian.order()
	fs := ed.fs
	var chain []byte
	pos := h.DirOffset
	for {
		if pos+2 > h.HdrDirSize {
			return ErrUnterminatedDirents
		}
		size := int(o.Uint16(fs[pos:]))
		if size == 0 {
			break
		}
		if !set[pos] {
			chain = append(chain, fs[pos:pos+size]...)
		}
		pos += size
	}
	end := pos + 2
	var clears [][2]int
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind != KindFile || !set[e.DirentOffset] || e.Size == 0 {
			continue
		}
		if !touchesMeta(h, e.Offset, e.Size) && !ed.shared(e, set) {
			clears = append(clears, [2]int{e.Offset, e.Size})
		}
	}
	drop := ed.indexes(set)
	w := ed.begin(0)
	w.put(h.DirOffset, chain)
	w.zero(h.DirOffset+len(chain), end-h.DirOffset-len(chain))
	for _, c := range clears {
		w.zero(c[0], c[1])
	}
	if err := ed.finish(w); err != nil {
		return err
	}
	ed.noteRemove(drop)
	return nil
}

// finish writes the image checksum and installs w.
func (ed *Editor) finish(w *work) error {
	w.putU32(w.size-4, -w.sum)
	prev := ed.bootState()
	pbuf, psize, psum := ed.buf, len(ed.fs), ed.sum
	if err := ed.install(w.buf, w.size, w.sum); err != nil {
		return w.fail(err)
	}
	if err := ed.checkBootState(prev); err != nil {
		if w.track {
			return w.fail(err)
		}
		ed.reinstall(pbuf, psize, psum)
		return err
	}
	if ed.group != nil {
		*ed.group = append(*ed.group, groupRec{w.undo, w.size0, w.sum0})
	}
	ed.dirty = true
	return nil
}

func alignUp(v, a int) int { return (v + a - 1) / a * a }

// touchesMeta reports an extent over the header or dirent table.
func touchesMeta(h ImageHeader, off, size int) bool {
	hdrEnd := min(h.DirOffset, ImageHeaderSize+len(h.RawMountpoint)+1)
	return off < hdrEnd || off < h.HdrDirSize && off+size > h.DirOffset
}

func (ed *Editor) isBoot(e *Entry) bool {
	h := ed.view.Header
	ino := e.Ino & inoNumberMask
	for _, b := range h.BootIno {
		if b != 0 && b&inoNumberMask == ino {
			return true
		}
	}
	return h.ScriptIno != 0 && h.ScriptIno&inoNumberMask == ino
}

// Replace replaces the content of a regular file.
func (ed *Editor) Replace(path string, content []byte) (ReplaceInfo, error) {
	return ed.replace(path, content, nil)
}

func (ed *Editor) replace(path string, content []byte, ep *elfPlan) (ReplaceInfo, error) {
	e := ed.lookup(path)
	if e == nil {
		return ReplaceInfo{}, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e.Kind != KindFile {
		return ReplaceInfo{}, fmt.Errorf("%w: %s", ErrNotFile, path)
	}
	h := ed.view.Header
	n := len(content)
	info := ReplaceInfo{
		OldOffset: e.Offset, OldSize: e.Size,
		NewOffset: e.Offset, NewSize: n,
		BootFile: ed.isBoot(e),
	}
	// Extents touching header or dirents are never rewritten.
	movable := e.Size > 0 && !touchesMeta(h, e.Offset, e.Size) && !ed.shared(e, map[int]bool{e.DirentOffset: true})

	next, last := h.ImageSize-4, true
	for i := range ed.view.Entries {
		o := &ed.view.Entries[i]
		if o.Kind == KindFile && o.DirentOffset != e.DirentOffset && o.Size > 0 &&
			o.Offset >= e.Offset && o.Offset < next {
			next, last = o.Offset, false
		}
	}
	if h.DirOffset > e.Offset && h.DirOffset < next {
		next, last = h.DirOffset, false // relocated table
	}
	capacity := max(next-e.Offset, 0)
	if ep != nil && !ep.fits(e.Offset) {
		capacity, last = -1, false // wrong page phase
	}

	imageSize := h.ImageSize
	off := e.Offset
	switch {
	case n == 0:
		info.InPlace = true
	case movable && (n <= capacity || last) && capacity >= 0:
		info.InPlace = true
		if end := e.Offset + n; end+4 > imageSize {
			imageSize = alignUp(end, 4) + 4
		}
	default:
		align := 4
		if e.Offset%4096 == 0 && e.Size > 0 {
			align = 4096
		}
		off = alignUp(h.ImageSize-4, align)
		switch {
		case ep != nil:
			off = ep.offset(h.ImageSize - 4)
		case isELF(content) && align != 4096:
			off = ed.dataOffset(h.ImageSize-4, content)
		}
		imageSize = alignUp(off+n, 4) + 4
		info.NewOffset = off
	}
	if n > math.MaxUint32 || imageSize > math.MaxUint32 {
		return ReplaceInfo{}, ErrTooLarge
	}
	if ed.IsBootEntry(e) {
		if ep != nil {
			return ReplaceInfo{}, bootErr(e.Path, "bootstrap executable cannot be ELF-processed")
		}
		if !ed.allowBoot {
			if err := ed.checkBootReplace(e, content, info.InPlace); err != nil {
				return ReplaceInfo{}, err
			}
		}
	}
	idx := ed.indexOf(e)
	ino, mode := e.Ino, e.Mode
	if ep != nil {
		var err error
		if content, err = ep.process(off); err != nil {
			return ReplaceInfo{}, err
		}
		info.ELF = ep.report
		ino, mode = ep.ino(ino), ep.mode(mode)
	}
	w := ed.begin(imageSize - h.ImageSize)
	w.resize(imageSize)
	switch {
	case info.InPlace && n > 0:
		w.put(off, content)
		if movable {
			w.zero(off+n, e.Offset+e.Size-off-n)
		}
	case !info.InPlace:
		w.put(off, content)
		if movable {
			w.zero(e.Offset, e.Size)
		}
	case movable:
		w.zero(e.Offset, e.Size)
	}
	w.putU32(e.DirentOffset+4, ino)
	w.putU32(e.DirentOffset+8, mode)
	w.putU32(e.DirentOffset+direntOffsetField, uint32(info.NewOffset))
	w.putU32(e.DirentOffset+direntSizeField, uint32(n))
	w.putU32(8, uint32(imageSize))
	if err := ed.finish(w); err != nil {
		return ReplaceInfo{}, err
	}
	ed.noteReplace(idx, content, info.NewOffset, ino, mode)
	return info, nil
}

// Bytes returns the complete container with all edits applied.
//
// An unmodified editor returns the original input. The image trailer
// checksum is always recomputed after edits; the startup one only
// when it was valid originally.
//
// For bootable images, bytes after the image keep their absolute
// offset when any exist: growth consumes leading 0xFF/0x00 padding
// (ErrNoSpace when it is too short) and shrinkage inserts filler.
// An image ending at EOF, or a bare imagefs, may change the length.
func (ed *Editor) Bytes() ([]byte, error) {
	if !ed.Dirty() {
		return bytes.Clone(ed.orig), nil
	}
	if !ed.boot {
		return ed.region(), nil
	}
	e, err := ed.encode()
	if err != nil {
		return nil, err
	}
	stored := e.stored
	delta := len(ed.pre) + len(ed.fs) + len(ed.post) - ed.origRegionLength
	suffix, err := ed.suffix(ed.startup.StartupSize + len(stored) - ed.startup.StoredSize)
	if err != nil {
		return nil, err
	}

	sec := bytes.Clone(ed.orig[ed.startupOff:ed.startupEnd])
	so := ed.startup.Endian.order()
	put := func(at int, v int) error {
		if v < 0 || v > math.MaxUint32 {
			return ErrTooLarge
		}
		so.PutUint32(sec[at:], uint32(v))
		return nil
	}
	if ed.startup.ImagefsSize != 0 {
		if err := put(44, int(ed.startup.ImagefsSize)+delta); err != nil {
			return nil, err
		}
	}
	if err := put(36, ed.startup.StartupSize+len(stored)); err != nil {
		return nil, err
	}
	if delta > 0 {
		if err := put(28, int(ed.startup.RamSize)+delta); err != nil {
			return nil, err
		}
	}
	so.PutUint32(sec[ed.startup.MarkOffset:], ed.startup.MarkRaw)
	if ed.startupValid {
		end := ed.startup.StartupSize - 4
		so.PutUint32(sec[end:], ChecksumRegion(sec[:end], ed.startup.Endian))
	}

	out := make([]byte, 0, ed.startupOff+len(sec)+len(stored)+len(suffix))
	out = append(out, ed.orig[:ed.startupOff]...)
	out = append(out, sec...)
	out = append(out, stored...)
	if ed.sumTrailer {
		end := len(out) - 4
		so.PutUint32(out[end:], ChecksumRegion(out[ed.startupOff:end], ed.startup.Endian))
	}
	return append(out, suffix...), nil
}

// region returns pre + fs + post as a new slice.
func (ed *Editor) region() []byte {
	region := make([]byte, 0, len(ed.pre)+len(ed.fs)+len(ed.post))
	region = append(region, ed.pre...)
	region = append(region, ed.fs...)
	return append(region, ed.post...)
}

// encode returns the stored region bytes, cached until the next edit.
func (ed *Editor) encode() (*encoded, error) {
	if ed.enc != nil {
		return ed.enc, nil
	}
	e := &encoded{chunks: len(ed.chunks)}
	var err error
	switch {
	case !ed.dirty:
		e.stored, e.reused = ed.orig[ed.startupEnd:ed.storedEnd], len(ed.chunks)
	case ed.comp == CompressNone:
		e.stored = append(ed.region(), ed.tail...)
	case ed.chunks != nil:
		codec, _ := codecFor(ed.comp)
		e.stored, e.reused, err = reuseChain(ed.region(), ed.origRegion, ed.chunks, codec)
	default:
		e.stored, err = compressRegion(ed.region(), ed.comp, ed.gz)
	}
	if err != nil {
		return nil, err
	}
	if ed.dirty && (ed.comp == CompressLzo || ed.comp == CompressUcl) {
		e.stored = ed.withChainTail(e.stored)
	}
	ed.enc = e
	return e, nil
}

// withChainTail re-adds the bytes that followed the terminator.
//
// A checksum trailer is re-padded; Bytes fills in the word.
func (ed *Editor) withChainTail(chain []byte) []byte {
	if !ed.sumTrailer {
		return append(chain, ed.chainTail...)
	}
	pad := (4 - (ed.startup.StartupSize+len(chain))%4) % 4
	return append(chain, make([]byte, pad+4)...)
}

// fillRun returns the filler byte and length of the padding run.
func fillRun(s []byte) (byte, int) {
	if len(s) == 0 || s[0] != 0xFF && s[0] != 0x00 {
		return 0xFF, 0
	}
	n := 1
	for n < len(s) && s[n] == s[0] {
		n++
	}
	// A big-endian startup magic begins with 0x00.
	if s[0] == 0 && isStartupMagic(s[n-1:]) {
		n--
	}
	if n == 0 {
		return 0xFF, 0
	}
	return s[0], n
}

// suffix returns the bytes after the image for a growth of g.
func (ed *Editor) suffix(g int) ([]byte, error) {
	s := ed.orig[ed.storedEnd:]
	if len(s) == 0 {
		return nil, nil
	}
	fill, pad := fillRun(s)
	switch {
	case g > pad:
		return nil, &NoSpaceError{Need: g, Available: pad}
	case g >= 0:
		return s[g:], nil
	}
	return append(bytes.Repeat([]byte{fill}, -g), s...), nil
}

// StoredSize returns the stored image size Bytes would write.
//
// For bootable images it is the new stored_size; for a bare
// imagefs, the image_size.
func (ed *Editor) StoredSize() (int, error) {
	if !ed.boot {
		return ed.view.Header.ImageSize, nil
	}
	e, err := ed.encode()
	if err != nil {
		return 0, err
	}
	return ed.startup.StartupSize + len(e.stored), nil
}

// Slack reports padding left for growth before following data.
//
// bounded is false when the image ends at EOF or is a bare
// imagefs. A negative value means Bytes fails with ErrNoSpace.
func (ed *Editor) Slack() (available int, bounded bool) {
	if !ed.boot || ed.storedEnd == len(ed.orig) {
		return 0, false
	}
	_, pad := fillRun(ed.orig[ed.storedEnd:])
	n, err := ed.StoredSize()
	if err != nil {
		return pad, true
	}
	return pad - (n - ed.startup.StoredSize), true
}

// ReusedChunks reports original LZO/UCL chunks kept verbatim.
//
// total is zero when chunk reuse is unavailable.
func (ed *Editor) ReusedChunks() (reused, total int) {
	if !ed.boot {
		return 0, 0
	}
	e, err := ed.encode()
	if err != nil {
		return 0, len(ed.chunks)
	}
	return e.reused, e.chunks
}

// compressRegion encodes region like the original stored region.
func compressRegion(region []byte, c Compress, gz bool) ([]byte, error) {
	switch c {
	case CompressZlib:
		var b bytes.Buffer
		if gz {
			w, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
			w.Write(region)
			if err := w.Close(); err != nil {
				return nil, err
			}
		} else {
			w, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
			w.Write(region)
			if err := w.Close(); err != nil {
				return nil, err
			}
		}
		return b.Bytes(), nil
	case CompressLzo, CompressUcl:
		codec, _ := codecFor(c)
		return chunkChain(region, codec)
	}
	return nil, &UnknownCompressionError{Flags: uint8(c) << 2}
}

// NoSpaceError carries the numbers of an ErrNoSpace failure.
type NoSpaceError struct {
	Need      int // bytes the image grew by
	Available int // padding before the following data
}

func (e *NoSpaceError) Error() string {
	return fmt.Sprintf("%v: need %d bytes, %d available", ErrNoSpace, e.Need, e.Available)
}

// Unwrap makes errors.Is(err, ErrNoSpace) true.
func (e *NoSpaceError) Unwrap() error { return ErrNoSpace }
