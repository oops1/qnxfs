package efs

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// Allocation defaults; layout limits come from the image.
const (
	defaultMaxExtent = 16384 // mkefs, when no evidence
	minExtentText    = 1024  // no crumbs below this
)

// conventions derives extent size and spare slots from mkefs output.
func (img *Image) conventions() (maxExt, reserve int) {
	reserve = 1
	for ui := range img.Units {
		u := &img.Units[ui]
		if u.State != UnitData {
			continue
		}
		top := 0
		for hi := range u.Heads {
			h := &u.Heads[hi]
			top = max(top, h.TextOffset+h.TextSize)
			if h.Type() == ExtFile && h.Live() {
				maxExt = max(maxExt, h.TextSize)
			}
		}
		// mkefs of one family keeps a free header slot.
		if u.Size-len(u.Heads)*HeadSize-alignUp(top, 1<<img.AlignPow2) < HeadSize {
			reserve = 0
		}
	}
	if maxExt < minExtentText {
		maxExt = defaultMaxExtent
	}
	return maxExt, reserve
}

// Status bits of new file extents, as mkefs writes them.
const (
	fileStatus   = 0xff3e // written, alloc, file, no next
	condDelBit   = 0x0020 // alloc (011) -> deleted (001)
	statusCopies = 3
)

// ReplaceInfo describes a Replace.
type ReplaceInfo struct {
	OldSize, NewSize int  // stored bytes
	InPlace          bool // same-size path used
	NewExtents       int
	FreedExtents     int
	UnitsTouched     []int // physical unit indices
	Compacted        bool  // image compacted first
	Reclaimed        int   // bytes regained by that
	Recompressed     bool  // stored in the file's inflator framing
}

// chainExt is one extent of a data chain.
type chainExt struct {
	ptr ExtPtr
	ui  int
	h   *Head
}

// plainChain returns a file chain of live, never superseded extents.
func (img *Image) plainChain(first ExtPtr) ([]chainExt, error) {
	var out []chainExt
	for p := first; !p.IsNull(); {
		if len(out) > img.nheads {
			return nil, ptrErr(p, ErrLoop)
		}
		ui, h, err := img.resolve(p)
		if err != nil {
			return nil, err
		}
		if h.Type() != ExtFile || !h.Live() || h.Superseded() || h.Split() {
			return nil, fmt.Errorf("%w: extent %s is not a plain file extent", ErrUnsupportedLayout, p)
		}
		out = append(out, chainExt{p, ui, h})
		if !h.HasNext() {
			break
		}
		p = h.Next
	}
	return out, nil
}

// anyChain returns the latest live extents reachable from first.
func (img *Image) anyChain(first ExtPtr) ([]chainExt, error) {
	var out []chainExt
	seen := map[ExtPtr]bool{}
	for p := first; !p.IsNull(); {
		var next ExtPtr
		for {
			if seen[p] {
				return nil, ptrErr(p, ErrLoop)
			}
			seen[p] = true
			ui, h, err := img.resolve(p)
			if err != nil {
				return nil, err
			}
			if h.HasNext() {
				next = h.Next
			}
			if !h.Superseded() {
				if h.Live() {
					out = append(out, chainExt{p, ui, h})
				}
				break
			}
			p = h.Super
		}
		p = next
	}
	return out, nil
}

// hdrw writes into a copy of the image, or in place in a batch.
type hdrw struct {
	img     *Image
	buf     []byte
	old     []byte         // pre-edit bytes when buf is a copy
	undo    map[int][]byte // pre-edit units when writing in place
	touched map[int]bool
}

// writer starts an edit of the current image.
func (ed *Editor) writer() *hdrw {
	w := &hdrw{img: ed.img, touched: map[int]bool{}}
	if ed.batch != nil {
		w.buf, w.undo = ed.data, map[int][]byte{}
	} else {
		w.buf, w.old = slices.Clone(ed.data), ed.data
	}
	return w
}

// mark registers unit ui before it is written.
func (w *hdrw) mark(ui int) {
	if w.touched[ui] {
		return
	}
	w.touched[ui] = true
	if w.undo != nil {
		u := &w.img.Units[ui]
		w.undo[ui] = slices.Clone(w.buf[u.Offset : u.Offset+u.Size])
	}
}

// orig returns the pre-edit bytes of unit ui.
func (w *hdrw) orig(ui int) []byte {
	u := &w.img.Units[ui]
	if b, ok := w.undo[ui]; ok {
		return b
	}
	if w.old != nil {
		return w.old[u.Offset : u.Offset+u.Size]
	}
	return w.buf[u.Offset : u.Offset+u.Size]
}

// changed lists touched units whose bytes differ, ascending.
func (w *hdrw) changed() []int {
	var out []int
	for ui := range w.touched {
		u := &w.img.Units[ui]
		if !bytes.Equal(w.orig(ui), w.buf[u.Offset:u.Offset+u.Size]) {
			out = append(out, ui)
		}
	}
	slices.Sort(out)
	return out
}

// onlyCleared checks that no bit went from 0 to 1.
func (w *hdrw) onlyCleared() error {
	for ui := range w.touched {
		u := &w.img.Units[ui]
		a, b := w.orig(ui), w.buf[u.Offset:u.Offset+u.Size]
		for i := range a {
			if b[i]&^a[i] != 0 {
				return fmt.Errorf("byte %#x: bits set, not only cleared", u.Offset+i)
			}
		}
	}
	return nil
}

// abort undoes in-place writes of an unfinished edit.
func (w *hdrw) abort() {
	for ui, b := range w.undo {
		copy(w.buf[w.img.Units[ui].Offset:], b)
	}
	w.undo = nil
}

func (w *hdrw) head(ui, hi int) []byte {
	w.mark(ui)
	u := &w.img.Units[ui]
	off := u.Offset + u.Size - HeadSize*(hi+1)
	return w.buf[off : off+HeadSize]
}

// checkFirst runs Check before an edit, once per batch.
func (ed *Editor) checkFirst() error {
	if ed.batch != nil {
		return nil
	}
	if err := ed.img.Check(); err != nil {
		return fmt.Errorf("before edit: %w", err)
	}
	return nil
}

// finish verifies and adopts w; a batch defers verification.
func (ed *Editor) finish(w *hdrw, verify func(ni *Image) error) error {
	var ni *Image
	var err error
	if ed.batch != nil {
		ni, err = ed.img.reparse(w.buf, w.touched)
	} else {
		ni, err = Parse(w.buf)
	}
	if err != nil {
		return fmt.Errorf("re-parse failed, edit discarded: %w", err)
	}
	if ed.batch == nil {
		if err := ni.Check(); err != nil {
			return fmt.Errorf("%w, edit discarded", err)
		}
		if verify != nil {
			if err := verify(ni); err != nil {
				return fmt.Errorf("%w, edit discarded", err)
			}
		}
	}
	ed.adopt(w.buf, ni)
	w.undo = nil
	return nil
}

// flags clears then sets status bits in all copies.
func (w *hdrw) flags(hb []byte, clear, set uint16) {
	o := w.img.Endian.order()
	for k := 0; k < statusCopies; k++ {
		v := o.Uint32(hb[4*k:])
		o.PutUint32(hb[4*k:], v&^uint32(clear)|uint32(set))
	}
}

func (w *hdrw) setNext(hb []byte, p ExtPtr) {
	o := w.img.Endian.order()
	o.PutUint16(hb[24:], p.Logical)
	o.PutUint16(hb[26:], p.Index)
	if p.IsNull() {
		w.flags(hb, 0, flagNoNext)
	} else {
		w.flags(hb, flagNoNext, 0)
	}
	w.img.seal(hb)
}

func (w *hdrw) markDeleted(c chainExt) {
	w.flags(w.head(c.ui, c.h.Index), condDelBit, 0)
}

// slot is a planned new extent.
type slot struct {
	ui, idx, off, n int
}

// allocatable reports a unit that may receive new extents.
func (img *Image) allocatable(u *Unit) (top int, ok bool) {
	if u.State != UnitData || u.Duplicate || len(u.Heads) == 0 || !u.Heads[len(u.Heads)-1].Last() {
		return 0, false
	}
	for hi := range u.Heads {
		h := &u.Heads[hi]
		if !h.Valid {
			return 0, false
		}
		top = max(top, h.TextOffset+h.TextSize)
	}
	top = alignUp(top, 1<<img.AlignPow2)
	end := u.Size - len(u.Heads)*HeadSize
	if top > end || !allFF(img.data[u.Offset+top:u.Offset+end]) {
		return 0, false
	}
	return top, true
}

// plan places n bytes in free gaps, logical units in order.
func (img *Image) plan(n int) (slots []slot, got int) {
	order := make([]int, 0, len(img.byLogi))
	for _, ui := range img.byLogi {
		order = append(order, ui)
	}
	sort.Slice(order, func(a, b int) bool { return img.Units[order[a]].Logical < img.Units[order[b]].Logical })
	maxExt, reserve := img.maxExt, img.reserve
	for _, ui := range order {
		u := &img.Units[ui]
		top, ok := img.allocatable(u)
		if !ok {
			continue
		}
		for nh := len(u.Heads); got < n; nh++ {
			k := min(u.Size-(nh+1+reserve)*HeadSize-top, maxExt, n-got)
			if k <= 0 || k < min(n-got, minExtentText) {
				break
			}
			slots = append(slots, slot{ui, nh, top, k})
			got += k
			top = alignUp(top+k, 1<<img.AlignPow2)
		}
	}
	return slots, got
}

// Free returns how many content bytes new extents could hold.
func (ed *Editor) Free() int { return ed.img.Free() }

// Free returns how many content bytes new extents could hold.
func (img *Image) Free() int {
	_, got := img.plan(math.MaxInt)
	return got
}

// writeSlots writes content into planned extents and chains them.
func (w *hdrw) writeSlots(slots []slot, content []byte) {
	o := w.img.Endian.order()
	for i, s := range slots {
		u := &w.img.Units[s.ui]
		w.mark(s.ui)
		copy(w.buf[u.Offset+s.off:], content[:s.n])
		content = content[s.n:]
		if s.idx == len(u.Heads) {
			w.flags(w.head(s.ui, s.idx-1), flagLast, 0)
		}
		hb := w.head(s.ui, s.idx)
		for k := range hb {
			hb[k] = 0xff
		}
		st := uint16(fileStatus)
		if i == len(slots)-1 || slots[i+1].ui != s.ui {
			st |= flagLast
		}
		for k := 0; k < statusCopies; k++ {
			o.PutUint32(hb[4*k:], uint32(st))
		}
		raw := uint32(s.off >> w.img.AlignPow2)
		hb[19] = byte(raw >> 16)
		o.PutUint16(hb[20:], uint16(raw))
		o.PutUint16(hb[22:], uint16(s.n))
		next := ExtPtr{nullLogical, nullLogical}
		if i+1 < len(slots) {
			next = slotPtr(w.img, slots[i+1])
		}
		w.setNext(hb, next)
	}
}

func slotPtr(img *Image, s slot) ExtPtr {
	return ExtPtr{img.Units[s.ui].Logical, uint16(s.idx)}
}

// Replace stores new content for a regular file, any size.
//
// Same size on an uncompressed file uses ReplaceSameSize.
// Otherwise the existing extents are refilled in chain order;
// a partly used last extent has its size field rewritten and its
// tail erased, unused extents are marked deleted and unlinked,
// and growth goes to new extents appended in free unit gaps
// (extent size and spare slots follow the image's own layout).
// A UCL-compressed file is recompressed in its framing; other
// compressed files are stored uncompressed. Directory entries are
// not changed, except programming `first` of a file that had none.
func (ed *Editor) Replace(path string, content []byte) (ReplaceInfo, error) {
	return ed.replace(path, content, true)
}

func (ed *Editor) replace(path string, content []byte, mayCompact bool) (ReplaceInfo, error) {
	img := ed.img
	e, ok := lookup(img, path)
	if !ok {
		return ReplaceInfo{}, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e.Kind != KindFile {
		return ReplaceInfo{}, fmt.Errorf("%w: %s is %s", ErrNotFile, path, e.Kind)
	}
	plain, packed := content, false
	if _, ok := ParseInflatorHeader(plain); ok {
		return ReplaceInfo{}, fmt.Errorf("%w: %s: content would read as compressed", ErrUnsupportedLayout, path)
	}
	if e.Compressed {
		raw, err := img.ReadFileRaw(e)
		if err != nil {
			return ReplaceInfo{}, fmt.Errorf("%s: %w", path, err)
		}
		hdr, _ := ParseInflatorHeader(raw)
		content, packed = deflate(plain, hdr)
		if !packed {
			content = plain
		}
	}
	info := ReplaceInfo{OldSize: e.Size, NewSize: len(content), Recompressed: packed}
	if !e.Compressed && len(content) == e.Size {
		old := ed.data
		if err := ed.ReplaceSameSize(path, content); err != nil {
			return ReplaceInfo{}, err
		}
		info.InPlace = true
		info.UnitsTouched = img.diffUnits(old, ed.data)
		return info, nil
	}
	if err := ed.checkFirst(); err != nil {
		return ReplaceInfo{}, err
	}
	chain, err := img.plainChain(e.First)
	if err != nil {
		return ReplaceInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := img.checkWritable(e); err != nil {
		return ReplaceInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	stored := 0
	for _, c := range chain {
		stored += c.h.TextSize
	}
	var slots []slot
	if need := len(content) - stored; need > 0 {
		var got int
		if slots, got = img.plan(need); got < need {
			free, rec := img.Free(), 0
			if mayCompact {
				rec = img.Reclaimable()
			}
			if need <= free+rec {
				return ed.compactThenReplace(path, plain)
			}
			return ReplaceInfo{}, fmt.Errorf("%w: %s needs %d more bytes, %d free, %d reclaimable", ErrNoSpace, path, need, free, rec)
		}
	}
	w := ed.writer()
	defer w.abort()
	rem := content
	last := -1
	for i, c := range chain {
		if len(rem) == 0 && i > 0 {
			w.markDeleted(c)
			info.FreedExtents++
			continue
		}
		u := &img.Units[c.ui]
		base := u.Offset + c.h.TextOffset
		w.mark(c.ui)
		n := min(c.h.TextSize, len(rem))
		copy(w.buf[base:], rem[:n])
		rem = rem[n:]
		if n < c.h.TextSize {
			for k := base + n; k < base+c.h.TextSize; k++ {
				w.buf[k] = 0xff
			}
			hb := w.head(c.ui, c.h.Index)
			img.Endian.order().PutUint16(hb[22:], uint16(n))
			img.seal(hb)
		}
		last = i
	}
	if len(slots) > 0 {
		w.writeSlots(slots, rem)
		info.NewExtents = len(slots)
		first := slotPtr(img, slots[0])
		if last >= 0 {
			w.setNext(w.head(chain[last].ui, chain[last].h.Index), first)
		} else if err := w.setFirst(e, first); err != nil {
			return ReplaceInfo{}, err
		}
	} else if last >= 0 && last < len(chain)-1 {
		w.setNext(w.head(chain[last].ui, chain[last].h.Index), ExtPtr{nullLogical, nullLogical})
	}
	units := w.changed()
	err = ed.commit(w, nil, map[string]bool{e.Path: true}, nil, func(ni *Image) error {
		ne, _ := lookup(ni, e.Path)
		got, err := ni.ReadFileRaw(ne)
		if err != nil || !bytes.Equal(got, content) {
			return fmt.Errorf("read-back mismatch")
		}
		if got, err = ni.ReadFile(ne); err != nil || !bytes.Equal(got, plain) {
			return fmt.Errorf("read-back mismatch after inflate")
		}
		return nil
	})
	if err != nil {
		return ReplaceInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	ed.batch.replaced(ed, e.Path, plain)
	info.UnitsTouched = units
	return info, nil
}

// compactThenReplace compacts, then replaces; all or nothing.
func (ed *Editor) compactThenReplace(path string, content []byte) (ReplaceInfo, error) {
	data, img, dirty := ed.data, ed.img, ed.dirty
	ci, err := ed.Compact()
	if err == nil {
		var info ReplaceInfo
		if info, err = ed.replace(path, content, false); err == nil {
			info.Compacted, info.Reclaimed = true, ci.Reclaimed
			info.UnitsTouched = img.diffUnits(data, ed.data)
			return info, nil
		}
	}
	ed.data, ed.img, ed.dirty = data, img, dirty
	return ReplaceInfo{}, err
}

// setFirst programs `first` of a dirent that had none.
func (w *hdrw) setFirst(e *Entry, p ExtPtr) error {
	ui, h, err := w.img.resolve(e.Current)
	if err != nil {
		return err
	}
	if !e.First.IsNull() || h.TextSize < direntFixed {
		return fmt.Errorf("%w: dirent of %s", ErrUnsupportedLayout, e.Path)
	}
	o := w.img.Endian.order()
	w.mark(ui)
	t := w.buf[w.img.Units[ui].Offset+h.TextOffset:]
	o.PutUint16(t[4:], p.Logical)
	o.PutUint16(t[6:], p.Index)
	return nil
}

// Delete removes a file, link, device or empty directory.
//
// The dirent and data extents are marked deleted in their status
// words only (ECC-neutral); sibling chains stay linked, as the
// flash driver leaves them.
func (ed *Editor) Delete(path string) error {
	_, err := ed.remove(path, false)
	return err
}

// DeleteTree removes an entry and everything below it.
func (ed *Editor) DeleteTree(path string) (int, error) {
	return ed.remove(path, true)
}

func (ed *Editor) remove(path string, tree bool) (int, error) {
	img := ed.img
	e, ok := lookup(img, path)
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e == &img.Root {
		return 0, fmt.Errorf("%w: cannot delete the root", ErrUnsupportedLayout)
	}
	if err := ed.checkFirst(); err != nil {
		return 0, err
	}
	gone := map[string]bool{e.Path: true}
	for i := range img.Entries {
		if p := img.Entries[i].Path; strings.HasPrefix(p, e.Path+"/") {
			if !tree {
				return 0, fmt.Errorf("%w: %s", ErrDirNotEmpty, path)
			}
			gone[p] = true
		}
	}
	w := ed.writer()
	defer w.abort()
	for i := range img.Entries {
		x := &img.Entries[i]
		if !gone[x.Path] {
			continue
		}
		ui, h, err := img.resolve(x.Current)
		if err != nil {
			return 0, err
		}
		w.markDeleted(chainExt{x.Current, ui, h})
		// Directory chains may hold placeholders.
		chain, err := img.anyChain(x.First)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", x.Path, err)
		}
		for _, c := range chain {
			if x.Kind != KindDir || c.h.Type() == ExtDir && c.h.TextSize == 0 {
				w.markDeleted(c)
			}
		}
	}
	if err := ed.commit(w, gone, nil, nil, nil); err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	ed.batch.removed(e.Path)
	return len(gone), nil
}

// commit re-parses w, checks it and compares the tree.
func (ed *Editor) commit(w *hdrw, gone, changed, added map[string]bool, extra func(*Image) error) error {
	return ed.finish(w, func(ni *Image) error {
		if err := sameTree(ed.img, ni, gone, changed, added); err != nil {
			return err
		}
		if extra != nil {
			return extra(ni)
		}
		return nil
	})
}

// sameTree compares trees, skipping gone, added and content of changed.
func sameTree(a, b *Image, gone, changed, added map[string]bool) error {
	byPath := map[string]*Entry{}
	for i := range b.Entries {
		byPath[b.Entries[i].Path] = &b.Entries[i]
	}
	ra, rb := a.Root, b.Root
	if changed[""] {
		rb.First = ra.First
	}
	if !sameEntry(&ra, &rb) {
		return fmt.Errorf("root changed")
	}
	for p := range added {
		if _, ok := byPath[p]; !ok {
			return fmt.Errorf("new entry %s missing", p)
		}
	}
	parent := func(img *Image, e *Entry) string {
		if e.Parent < 0 {
			return ""
		}
		return img.Entries[e.Parent].Path
	}
	n := 0
	for i := range a.Entries {
		x := &a.Entries[i]
		y, ok := byPath[x.Path]
		if gone[x.Path] {
			if ok {
				return fmt.Errorf("entry %s still present", x.Path)
			}
			continue
		}
		n++
		if !ok {
			return fmt.Errorf("entry %s lost", x.Path)
		}
		same := string(x.RawName) == string(y.RawName) && x.Kind == y.Kind && x.Mode == y.Mode &&
			x.UID == y.UID && x.GID == y.GID && x.Mtime == y.Mtime && x.Ctime == y.Ctime &&
			x.Moves == y.Moves && x.Dirent == y.Dirent && x.Current == y.Current &&
			parent(a, x) == parent(b, y)
		if !changed[x.Path] {
			same = same && x.Size == y.Size && x.First == y.First && x.Target == y.Target &&
				x.Compressed == y.Compressed && slices.Equal(x.Extents, y.Extents)
		}
		if !same {
			return fmt.Errorf("entry %s changed", x.Path)
		}
	}
	if n+len(added) != len(b.Entries) {
		return fmt.Errorf("unexpected entries")
	}
	return nil
}

// diffUnits lists physical units whose bytes differ.
func (img *Image) diffUnits(a, b []byte) []int {
	var out []int
	for ui := range img.Units {
		u := &img.Units[ui]
		if !bytes.Equal(a[u.Offset:u.Offset+u.Size], b[u.Offset:u.Offset+u.Size]) {
			out = append(out, ui)
		}
	}
	return out
}
