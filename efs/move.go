package efs

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidMove reports moving the root or a directory into itself.
var ErrInvalidMove = errors.New("efs: invalid move")

// MoveInfo describes a Rename or Move.
type MoveInfo struct {
	NewExtents   int
	UnitsTouched []int // physical unit indices
	Compacted    bool  // image compacted first
}

// Rename gives an entry a new name in the same directory.
func (ed *Editor) Rename(path, newName string) (MoveInfo, error) {
	if strings.Contains(newName, "/") {
		return MoveInfo{}, fmt.Errorf("%w: %q", ErrBadName, newName)
	}
	dir := ""
	if p := strings.Trim(path, "/"); strings.Contains(p, "/") {
		dir = p[:strings.LastIndexByte(p, '/')]
	}
	return ed.Move(path, dir+"/"+newName)
}

// Move gives an entry a new path; the new parent must exist.
//
// A new dirent with the new name, the old stat and the old `first`
// pointer is linked at the end of the new parent's chain, then the
// old dirent is marked deleted. Data and children are not copied;
// only bits are cleared.
func (ed *Editor) Move(path, newPath string) (MoveInfo, error) {
	return ed.move(path, newPath, true)
}

func (ed *Editor) move(path, newPath string, mayCompact bool) (MoveInfo, error) {
	img := ed.img
	e, ok := lookup(img, path)
	if !ok {
		return MoveInfo{}, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e == &img.Root {
		return MoveInfo{}, fmt.Errorf("%w: cannot move the root", ErrInvalidMove)
	}
	dir, name, err := splitPath(newPath)
	if err != nil {
		return MoveInfo{}, err
	}
	full := strings.TrimPrefix(dir+"/"+name, "/")
	if full == e.Path {
		return MoveInfo{}, nil
	}
	if dir == e.Path || strings.HasPrefix(dir, e.Path+"/") {
		return MoveInfo{}, fmt.Errorf("%w: /%s into its own subtree", ErrInvalidMove, e.Path)
	}
	parent, ok := lookup(img, dir)
	if !ok {
		return MoveInfo{}, fmt.Errorf("%w: /%s", ErrNotFound, dir)
	}
	if parent.Kind != KindDir {
		return MoveInfo{}, fmt.Errorf("%w: /%s", ErrNotDir, dir)
	}
	if _, ok := lookup(img, full); ok {
		return MoveInfo{}, fmt.Errorf("%w: /%s", ErrExists, full)
	}
	if err := img.Check(); err != nil {
		return MoveInfo{}, fmt.Errorf("before edit: %w", err)
	}
	oui, oh, err := img.resolve(e.Current)
	if err != nil {
		return MoveInfo{}, err
	}
	// Keep moves, first and the stat bytes as stored.
	old := img.text(&img.Units[oui], oh)
	o := img.Endian.order()
	statRaw := old[int(o.Uint16(old))+align4(int(old[3])):]
	text := make([]byte, direntFixed+align4(len(name)+1), direntFixed+align4(len(name)+1)+len(statRaw))
	copy(text[:direntFixed], old[:direntFixed])
	text[3] = byte(len(name) + 1)
	o.PutUint16(text, direntFixed)
	copy(text[direntFixed:], name)
	text = append(text, statRaw...)
	items := []item{{len(text), false}}
	lp, err := img.linkPointOf(parent)
	if err != nil {
		return MoveInfo{}, err
	}
	plan, ok := img.planItems(items)
	if !ok {
		if mayCompact && img.fitsCompacted(items) {
			return ed.compactThenMove(path, newPath)
		}
		rec := 0
		if mayCompact {
			rec = img.Reclaimable()
		}
		return MoveInfo{}, fmt.Errorf("%w: moving /%s needs a dirent of %d bytes, %d free, %d reclaimable",
			ErrNoSpace, e.Path, len(text), img.Free(), rec)
	}
	dirent := slotPtr(img, plan[0][0])
	w := &hdrw{img, slices.Clone(ed.data)}
	w.writeNew([]newExt{{s: plan[0][0], typ: ExtDir, text: text, next: noPtr}})
	if lp.first {
		ui, h, _ := img.resolve(parent.Current)
		t := w.buf[img.Units[ui].Offset+h.TextOffset:]
		o.PutUint16(t[4:], dirent.Logical)
		o.PutUint16(t[6:], dirent.Index)
	} else {
		ui, h, _ := img.resolve(lp.tail)
		w.setNext(w.head(ui, h.Index), dirent)
	}
	w.markDeleted(chainExt{e.Current, oui, oh})
	before := ed.data
	ni, err := Parse(w.buf)
	if err != nil {
		return MoveInfo{}, fmt.Errorf("re-parse failed, edit discarded: %w", err)
	}
	if err := ni.Check(); err != nil {
		return MoveInfo{}, fmt.Errorf("%w, edit discarded", err)
	}
	for i := range w.buf {
		if w.buf[i]&^before[i] != 0 {
			return MoveInfo{}, fmt.Errorf("byte %#x: bits set, edit discarded", i)
		}
	}
	if err := sameMoved(img, ni, e.Path, full, dirent); err != nil {
		return MoveInfo{}, fmt.Errorf("%w, edit discarded", err)
	}
	ed.adopt(w.buf, ni)
	return MoveInfo{NewExtents: 1, UnitsTouched: img.diffUnits(before, ed.data)}, nil
}

// sameMoved checks b is a with subtree from re-rooted at to.
func sameMoved(a, b *Image, from, to string, dirent ExtPtr) error {
	moved := func(p string) string {
		if p == from {
			return to
		}
		if strings.HasPrefix(p, from+"/") {
			return to + p[len(from):]
		}
		return p
	}
	byPath := map[string]*Entry{}
	for i := range b.Entries {
		byPath[b.Entries[i].Path] = &b.Entries[i]
	}
	if len(a.Entries) != len(b.Entries) || !sameEntry(&a.Root, &b.Root) {
		return fmt.Errorf("entry set changed")
	}
	parent := func(img *Image, e *Entry) string {
		if e.Parent < 0 {
			return ""
		}
		return img.Entries[e.Parent].Path
	}
	for i := range a.Entries {
		x := &a.Entries[i]
		y, ok := byPath[moved(x.Path)]
		if !ok {
			return fmt.Errorf("entry /%s lost", x.Path)
		}
		wantParent := moved(parent(a, x))
		if x.Path == from {
			wantParent = to[:max(0, strings.LastIndexByte(to, '/'))]
		}
		same := x.Kind == y.Kind && x.Mode == y.Mode && x.UID == y.UID && x.GID == y.GID &&
			x.Mtime == y.Mtime && x.Ctime == y.Ctime && x.Moves == y.Moves && x.Size == y.Size &&
			x.First == y.First && x.Target == y.Target && x.Compressed == y.Compressed &&
			slices.Equal(x.Extents, y.Extents) && wantParent == parent(b, y)
		if x.Path == from {
			same = same && y.Dirent == dirent && y.Current == dirent && string(y.RawName) == to[strings.LastIndexByte("/"+to, '/'):]
		} else {
			same = same && x.Dirent == y.Dirent && x.Current == y.Current && bytes.Equal(x.RawName, y.RawName)
		}
		if !same {
			return fmt.Errorf("entry /%s changed", x.Path)
		}
		if x.Kind != KindDir {
			ra, err1 := a.ReadFileRaw(x)
			rb, err2 := b.ReadFileRaw(y)
			if err1 != nil || err2 != nil || !bytes.Equal(ra, rb) {
				return fmt.Errorf("content of /%s changed", x.Path)
			}
		}
	}
	return nil
}

// compactThenMove compacts, then moves; all or nothing.
func (ed *Editor) compactThenMove(path, newPath string) (MoveInfo, error) {
	old, img, dirty := ed.data, ed.img, ed.dirty
	_, err := ed.Compact()
	if err == nil {
		var info MoveInfo
		if info, err = ed.move(path, newPath, false); err == nil {
			info.Compacted = true
			info.UnitsTouched = img.diffUnits(old, ed.data)
			return info, nil
		}
	}
	ed.data, ed.img, ed.dirty = old, img, dirty
	return MoveInfo{}, err
}
