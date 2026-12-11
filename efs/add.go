package efs

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Errors of adding entries.
var (
	ErrExists  = errors.New("efs: entry already exists")
	ErrBadName = errors.New("efs: invalid entry name")
	ErrNotDir  = errors.New("efs: not a directory")
)

// maxNameLen is the namelen field limit; it counts the NUL.
const maxNameLen = 254

// Type bits of the 16-bit stat mode.
const (
	modeFile    = 0x8000
	modeDir     = 0x4000
	modeSymlink = 0xa000
	permMask    = 0o7777
)

// noPtr is an erased extent pointer.
var noPtr = ExtPtr{nullLogical, nullLogical}

// mkefs block size for UCL inflator files.
const addBlockSize = 8192

// NewAttrs are the attributes of a new entry.
//
// Zero fields are filled in: Mode from the most common permissions
// of same-kind siblings, else the parent's for a directory, else
// 0644 file, 0755 directory, 0777 link; UID, GID and times from
// the parent directory.
type NewAttrs struct {
	Mode         uint32 // permission bits; type bits are set
	UID, GID     uint32
	Mtime, Ctime uint32
	Compress     bool // store a file UCL-compressed if it shrinks
}

// AddInfo describes an added entry.
type AddInfo struct {
	NewExtents   int
	UnitsTouched []int // physical unit indices
	Compacted    bool  // image compacted first
	Recompressed bool  // stored as an inflator file
}

// AddFile creates a regular file; the parent must exist.
func (ed *Editor) AddFile(path string, content []byte, a *NewAttrs) (AddInfo, error) {
	return ed.add(path, KindFile, content, a, true)
}

// Mkdir creates an empty directory; the parent must exist.
func (ed *Editor) Mkdir(path string, a *NewAttrs) (AddInfo, error) {
	return ed.add(path, KindDir, nil, a, true)
}

// AddSymlink creates a symbolic link to target.
func (ed *Editor) AddSymlink(path, target string, a *NewAttrs) (AddInfo, error) {
	if target == "" || len(target) > maxTarget || strings.IndexByte(target, 0) >= 0 {
		return AddInfo{}, fmt.Errorf("%w: link target of %s", ErrBadName, path)
	}
	return ed.add(path, KindSymlink, []byte(target), a, true)
}

// MkdirAll creates path and missing parents; all or nothing.
func (ed *Editor) MkdirAll(path string, a *NewAttrs) (int, error) {
	data, img, dirty := ed.data, ed.img, ed.dirty
	n, cur := 0, ""
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		if cur != "" {
			cur += "/"
		}
		cur += part
		if e, ok := lookup(ed.img, cur); ok {
			if e.Kind != KindDir {
				ed.data, ed.img, ed.dirty = data, img, dirty
				return 0, fmt.Errorf("%w: %s", ErrNotDir, cur)
			}
			continue
		}
		if _, err := ed.Mkdir(cur, a); err != nil {
			ed.data, ed.img, ed.dirty = data, img, dirty
			return 0, err
		}
		n++
	}
	return n, nil
}

// splitPath validates path and returns parent path and name.
func splitPath(path string) (dir, name string, err error) {
	p := strings.Trim(path, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		dir, name = p[:i], p[i+1:]
	} else {
		name = p
	}
	if strings.HasSuffix(dir, "/") || strings.Contains(dir, "//") || !validName([]byte(name)) || len(name) > maxNameLen {
		return "", "", fmt.Errorf("%w: %q", ErrBadName, name)
	}
	return dir, name, nil
}

// entryIndex returns the Entries index of e, -1 for the root.
func (img *Image) entryIndex(e *Entry) int {
	for i := range img.Entries {
		if &img.Entries[i] == e {
			return i
		}
	}
	return -1
}

// attrs fills defaults for a new entry of kind k.
func (img *Image) attrs(parent *Entry, pidx int, k Kind, a *NewAttrs) NewAttrs {
	var r NewAttrs
	if a != nil {
		r = *a
	}
	r.Mode &= permMask
	if r.Mode == 0 {
		count := map[uint32]int{}
		best := uint32(0)
		for i := range img.Entries {
			s := &img.Entries[i]
			if s.Parent != pidx || s.Kind != k {
				continue
			}
			m := s.Mode & permMask
			count[m]++
			if count[m] > count[best] {
				best = m
			}
		}
		r.Mode = best
	}
	if r.Mode == 0 && k == KindDir {
		r.Mode = parent.Mode & permMask
	}
	if r.Mode == 0 {
		r.Mode = map[Kind]uint32{KindFile: 0o644, KindDir: 0o755, KindSymlink: 0o777}[k]
	}
	r.Mode |= map[Kind]uint32{KindFile: modeFile, KindDir: modeDir, KindSymlink: modeSymlink}[k]
	if r.UID == 0 {
		r.UID = parent.UID
	}
	if r.GID == 0 {
		r.GID = parent.GID
	}
	if r.Mtime == 0 {
		r.Mtime = parent.Mtime
	}
	if r.Ctime == 0 {
		r.Ctime = parent.Ctime
	}
	return r
}

// direntText builds a dirent record as mkefs writes it.
func (img *Image) direntText(name string, first ExtPtr, a NewAttrs) []byte {
	o := img.Endian.order()
	nl := len(name) + 1
	t := make([]byte, direntFixed+align4(nl)+statSize)
	o.PutUint16(t, direntFixed)
	t[3] = byte(nl)
	o.PutUint16(t[4:], first.Logical)
	o.PutUint16(t[6:], first.Index)
	copy(t[direntFixed:], name)
	st := t[direntFixed+align4(nl):]
	o.PutUint16(st, statSize)
	o.PutUint16(st[2:], uint16(a.Mode))
	o.PutUint32(st[4:], a.UID)
	o.PutUint32(st[8:], a.GID)
	o.PutUint32(st[12:], a.Mtime)
	o.PutUint32(st[16:], a.Ctime)
	return t
}

// linkPoint is where a new child gets linked into a directory.
type linkPoint struct {
	tail  ExtPtr // header whose next is programmed
	first bool   // program `first` of the parent dirent instead
}

// linkPointOf finds the erased pointer that can take a new child.
//
// The tail is the newest version of the last element of the
// sibling chain; its next must be erased (NO_NEXT set, pointer and
// its ECC byte 0xFF), so linking only clears bits.
func (img *Image) linkPointOf(parent *Entry) (linkPoint, error) {
	if parent.First.IsNull() {
		ui, h, err := img.resolve(parent.Current)
		if err != nil {
			return linkPoint{}, err
		}
		t := img.text(&img.Units[ui], h)
		if len(t) < direntFixed || !allFF(t[4:8]) {
			return linkPoint{}, fmt.Errorf("%w: `first` of /%s is not erased", ErrUnsupportedLayout, parent.Path)
		}
		return linkPoint{first: true}, nil
	}
	seen := map[ExtPtr]bool{}
	for p := parent.First; ; {
		var next ExtPtr
		cur := p
		for {
			if seen[cur] {
				return linkPoint{}, ptrErr(cur, ErrLoop)
			}
			seen[cur] = true
			_, h, err := img.resolve(cur)
			if err != nil {
				return linkPoint{}, err
			}
			if h.HasNext() {
				next = h.Next
			}
			if !h.Superseded() {
				break
			}
			cur = h.Super
		}
		if !next.IsNull() {
			p = next
			continue
		}
		ui, h, _ := img.resolve(cur)
		u := &img.Units[ui]
		hb := img.data[u.Offset+h.Offset:][:HeadSize]
		if !h.Valid || !h.Written() || h.Flags()&flagNoNext == 0 || !allFF(hb[24:28]) ||
			img.HasECC && hb[13] != 0xff {
			return linkPoint{}, fmt.Errorf("%w: chain tail %s of /%s cannot be linked", ErrUnsupportedLayout, cur, parent.Path)
		}
		return linkPoint{tail: cur}, nil
	}
}

// item is a planned extent: atomic ones are never split.
type item struct {
	n     int
	split bool
}

// planItems places items in order, logical units ascending.
func (img *Image) planItems(items []item) ([][]slot, bool) {
	order := make([]int, 0, len(img.byLogi))
	for _, ui := range img.byLogi {
		order = append(order, ui)
	}
	slices.SortFunc(order, func(a, b int) int { return int(img.Units[a].Logical) - int(img.Units[b].Logical) })
	out := make([][]slot, len(items))
	oi, top, nh := -1, 0, 0
	advance := func() bool {
		for oi++; oi < len(order); oi++ {
			u := &img.Units[order[oi]]
			if t, ok := img.allocatable(u); ok {
				top, nh = t, len(u.Heads)
				return true
			}
		}
		return false
	}
	if !advance() {
		return nil, false
	}
	for i, it := range items {
		rem := it.n
		for {
			u := &img.Units[order[oi]]
			room := u.Size - (nh+1+img.reserve)*HeadSize - top
			k := min(room, img.maxExt, rem)
			fits := room >= 0 && k == rem
			if it.split && rem > 0 {
				fits = k > 0 && k >= min(rem, minExtentText)
			}
			if !fits {
				if !advance() {
					return nil, false
				}
				continue
			}
			out[i] = append(out[i], slot{order[oi], nh, top, k})
			nh++
			top = alignUp(top+k, 1<<img.AlignPow2)
			if rem -= k; rem == 0 {
				break
			}
		}
	}
	return out, true
}

// newExt is a new header with its text.
type newExt struct {
	s    slot
	typ  ExtType
	text []byte
	next ExtPtr
}

// writeNew writes new headers and texts, moving LAST flags.
func (w *hdrw) writeNew(exts []newExt) {
	o := w.img.Endian.order()
	top := map[int]int{}
	for _, x := range exts {
		top[x.s.ui] = max(top[x.s.ui], x.s.idx)
	}
	for ui := range top {
		w.flags(w.head(ui, len(w.img.Units[ui].Heads)-1), flagLast, 0)
	}
	for _, x := range exts {
		u := &w.img.Units[x.s.ui]
		copy(w.buf[u.Offset+x.s.off:], x.text)
		hb := w.head(x.s.ui, x.s.idx)
		for k := range hb {
			hb[k] = 0xff
		}
		// mkefs words: written, allocated, basic, no next/super.
		st := uint16(0xfc3e) | uint16(x.typ)<<8
		if x.s.idx == top[x.s.ui] {
			st |= flagLast
		}
		for k := 0; k < statusCopies; k++ {
			o.PutUint32(hb[4*k:], uint32(st))
		}
		raw := uint32(x.s.off >> w.img.AlignPow2)
		hb[19] = byte(raw >> 16)
		o.PutUint16(hb[20:], uint16(raw))
		o.PutUint16(hb[22:], uint16(len(x.text)))
		if x.next.IsNull() {
			w.img.seal(hb)
		} else {
			w.setNext(hb, x.next)
		}
	}
}

func (ed *Editor) add(path string, kind Kind, data []byte, a *NewAttrs, mayCompact bool) (AddInfo, error) {
	img := ed.img
	dir, name, err := splitPath(path)
	if err != nil {
		return AddInfo{}, err
	}
	full := strings.TrimPrefix(dir+"/"+name, "/")
	parent, ok := lookup(img, dir)
	if !ok {
		return AddInfo{}, fmt.Errorf("%w: /%s", ErrNotFound, dir)
	}
	if parent.Kind != KindDir {
		return AddInfo{}, fmt.Errorf("%w: /%s", ErrNotDir, dir)
	}
	pidx := img.entryIndex(parent)
	for i := range img.Entries {
		if s := &img.Entries[i]; s.Parent == pidx && string(s.RawName) == name {
			return AddInfo{}, fmt.Errorf("%w: /%s", ErrExists, full)
		}
	}
	if err := img.Check(); err != nil {
		return AddInfo{}, fmt.Errorf("before edit: %w", err)
	}
	attr := img.attrs(parent, pidx, kind, a)
	var info AddInfo
	stored := data
	if kind == KindFile {
		if _, ok := ParseInflatorHeader(data); ok {
			return AddInfo{}, fmt.Errorf("%w: %s: content would read as compressed", ErrUnsupportedLayout, full)
		}
		if attr.Compress {
			hdr := InflatorHeader{BlockSize: addBlockSize, Type: CompressUCL}
			if z, ok := deflate(data, hdr); ok && len(z) < len(data) {
				stored, info.Recompressed = z, true
			}
		}
	}
	lp, err := img.linkPointOf(parent)
	if err != nil {
		return AddInfo{}, err
	}
	dsize := direntFixed + align4(len(name)+1) + statSize
	items := []item{{dsize, false}}
	switch {
	case kind == KindDir || len(stored) == 0:
		items = append(items, item{0, false}) // mkefs stub
	default:
		items = append(items, item{len(stored), true})
	}
	plan, ok := img.planItems(items)
	if !ok {
		free, rec := img.Free(), 0
		if mayCompact && img.fitsCompacted(items) {
			return ed.compactThenAdd(path, kind, data, a)
		}
		if mayCompact {
			rec = img.Reclaimable()
		}
		return AddInfo{}, fmt.Errorf("%w: /%s needs %d bytes (dirent %d, data %d), %d free, %d reclaimable",
			ErrNoSpace, full, dsize+len(stored), dsize, len(stored), free, rec)
	}
	ptr := func(s slot) ExtPtr { return slotPtr(img, s) }
	dirent := ptr(plan[0][0])
	exts := []newExt{{s: plan[0][0], typ: ExtDir, text: img.direntText(name, ptr(plan[1][0]), attr), next: noPtr}}
	typ := ExtFile
	if kind == KindDir {
		typ = ExtDir
	}
	rest := stored
	for i, s := range plan[1] {
		next := noPtr
		if i+1 < len(plan[1]) {
			next = ptr(plan[1][i+1])
		}
		exts = append(exts, newExt{s: s, typ: typ, text: rest[:s.n], next: next})
		rest = rest[s.n:]
	}
	w := &hdrw{img, slices.Clone(ed.data)}
	w.writeNew(exts)
	changed := map[string]bool{}
	if lp.first {
		ui, h, _ := img.resolve(parent.Current)
		t := w.buf[img.Units[ui].Offset+h.TextOffset:]
		o := img.Endian.order()
		o.PutUint16(t[4:], dirent.Logical)
		o.PutUint16(t[6:], dirent.Index)
		changed[parent.Path] = true
	} else {
		ui, h, _ := img.resolve(lp.tail)
		w.setNext(w.head(ui, h.Index), dirent)
	}
	old := ed.data
	err = ed.commit(w.buf, nil, changed, map[string]bool{full: true}, func(ni *Image) error {
		for i := range w.buf {
			if w.buf[i]&^old[i] != 0 {
				return fmt.Errorf("byte %#x: bits set, not only cleared", i)
			}
		}
		ne, _ := lookup(ni, full)
		if ne.Kind != kind || ne.Mode != attr.Mode || ne.UID != attr.UID || ne.GID != attr.GID ||
			ne.Mtime != attr.Mtime || ne.Ctime != attr.Ctime || ne.Dirent != dirent {
			return fmt.Errorf("new entry /%s reads back wrong", full)
		}
		if kind != KindDir {
			raw, err := ni.ReadFileRaw(ne)
			if err != nil || !bytes.Equal(raw, stored) {
				return fmt.Errorf("read-back mismatch")
			}
			if got, err := ni.ReadFile(ne); err != nil || !bytes.Equal(got, data) {
				return fmt.Errorf("read-back mismatch after inflate")
			}
		}
		return nil
	})
	if err != nil {
		return AddInfo{}, fmt.Errorf("/%s: %w", full, err)
	}
	info.NewExtents = len(exts)
	info.UnitsTouched = img.diffUnits(old, ed.data)
	return info, nil
}

// fitsCompacted reports whether items fit after compaction.
func (img *Image) fitsCompacted(items []item) bool {
	buf, units, _ := img.compacted()
	if len(units) == 0 {
		return false
	}
	ni, err := Parse(buf)
	if err != nil {
		return false
	}
	ni.maxExt, ni.reserve = img.maxExt, img.reserve
	_, ok := ni.planItems(items)
	return ok
}

// compactThenAdd compacts, then adds; all or nothing.
func (ed *Editor) compactThenAdd(path string, kind Kind, data []byte, a *NewAttrs) (AddInfo, error) {
	old, img, dirty := ed.data, ed.img, ed.dirty
	_, err := ed.Compact()
	if err == nil {
		var info AddInfo
		if info, err = ed.add(path, kind, data, a, false); err == nil {
			info.Compacted = true
			info.UnitsTouched = img.diffUnits(old, ed.data)
			return info, nil
		}
	}
	ed.data, ed.img, ed.dirty = old, img, dirty
	return AddInfo{}, err
}
