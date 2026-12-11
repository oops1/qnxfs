package efs

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Editing errors, usable with errors.Is. ErrNotFile is shared.
var (
	ErrNotFound          = errors.New("efs: no such entry")
	ErrSizeMismatch      = errors.New("efs: content size differs from stored size")
	ErrCompressed        = errors.New("efs: compressed file cannot be replaced")
	ErrUnsupportedLayout = errors.New("efs: unsupported extent layout")
	ErrNoSpace           = errors.New("efs: not enough free space")
	ErrDirNotEmpty       = errors.New("efs: directory not empty")
)

// Editor edits a private copy of an image.
//
// ReplaceSameSize changes only text bytes of existing extents.
// Replace, Delete and DeleteTree also program extent headers;
// see their docs. Unit headers and their MD5 are never touched.
type Editor struct {
	data  []byte
	img   *Image
	dirty bool
	batch *batchState // set inside Batch
}

// OpenEditor parses a private copy of data.
func OpenEditor(data []byte) (*Editor, error) {
	buf := slices.Clone(data)
	img, err := Parse(buf)
	if err != nil {
		return nil, err
	}
	return &Editor{data: buf, img: img}, nil
}

// Image returns the current parsed view; do not modify.
func (ed *Editor) Image() *Image { return ed.img }

// Lookup finds an entry by slash-separated path.
func (ed *Editor) Lookup(path string) (*Entry, bool) {
	return lookup(ed.img, path)
}

func lookup(img *Image, path string) (*Entry, bool) {
	p := strings.Trim(path, "/")
	if p == "" {
		return &img.Root, true
	}
	for i := range img.Entries {
		if img.Entries[i].Path == p {
			return &img.Entries[i], true
		}
	}
	return nil, false
}

// ReadFile returns a copy of the decompressed content.
func (ed *Editor) ReadFile(path string) ([]byte, error) {
	e, ok := ed.Lookup(path)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	return ed.img.ReadFile(e)
}

// ReplaceSameSize overwrites a regular file's stored bytes.
// len(content) must equal the entry's stored Size.
//
// The content is written across the file's current data extents
// in chain order; no header, directory entry or stat changes.
// Inflator-compressed files are refused with ErrCompressed:
// recompressing to an exact stored size is not attempted.
// Shared, overlapping or XIP extents yield ErrUnsupportedLayout.
// The per-unit MD5 in the unit header is left alone: on real
// images it matched no unit, text-area or extent byte range and
// is equal per logical unit across images with different content.
// The header ECC field does not depend on the text either.
// Untested on hardware.
// The edit is all-or-nothing.
func (ed *Editor) ReplaceSameSize(path string, content []byte) error {
	img := ed.img
	e, ok := lookup(img, path)
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if e.Kind != KindFile {
		return fmt.Errorf("%w: %s is %s", ErrNotFile, path, e.Kind)
	}
	if e.Compressed {
		return fmt.Errorf("%w: %s", ErrCompressed, path)
	}
	if len(content) != e.Size {
		return fmt.Errorf("%w: %s stores %d bytes, content has %d", ErrSizeMismatch, path, e.Size, len(content))
	}
	if e.Size == 0 {
		return nil
	}
	if err := img.checkWritable(e); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if ed.batch != nil {
		// Text only: the parsed view stays valid.
		pos := 0
		for _, x := range e.Extents {
			pos += copy(ed.data[x.Offset:x.Offset+x.Size], content[pos:])
		}
		ed.dirty = true
		ed.batch.replaced(ed, e.Path, content)
		return nil
	}
	buf := slices.Clone(ed.data)
	pos := 0
	for _, x := range e.Extents {
		pos += copy(buf[x.Offset:x.Offset+x.Size], content[pos:])
	}
	nimg, err := Parse(buf)
	if err != nil {
		return fmt.Errorf("%s: re-parse failed, edit discarded: %w", path, err)
	}
	if err := sameLayout(img, nimg); err != nil {
		return fmt.Errorf("%s: %w, edit discarded", path, err)
	}
	ne, _ := lookup(nimg, path)
	if got, err := nimg.ReadFileRaw(ne); err != nil || string(got) != string(content) {
		return fmt.Errorf("%s: read-back mismatch, edit discarded", path)
	}
	ed.adopt(buf, nimg)
	return nil
}

// checkWritable validates e's extents for an in-place write.
func (img *Image) checkWritable(e *Entry) error {
	type span struct{ lo, hi int }
	sum := 0
	own := map[*Head]bool{}
	var spans []span
	for _, x := range e.Extents {
		ui, h, err := img.resolve(x.Ptr)
		if err != nil {
			return err
		}
		u := &img.Units[ui]
		switch {
		case h.Type() == ExtXIP:
			return fmt.Errorf("%w: XIP extent %s", ErrUnsupportedLayout, x.Ptr)
		case h.Type() != ExtFile || !h.Live() || h.Superseded():
			return ptrErr(x.Ptr, ErrBadExtent)
		case x.Size != h.TextSize || x.Offset != u.Offset+h.TextOffset:
			return fmt.Errorf("%w: extent %s does not match its header", ErrUnsupportedLayout, x.Ptr)
		case h.TextOffset+h.TextSize > u.Size-len(u.Heads)*HeadSize || x.Offset+x.Size > len(img.data):
			return fmt.Errorf("%w: extent %s outside text area", ErrUnsupportedLayout, x.Ptr)
		}
		if own[h] {
			return fmt.Errorf("%w: extent %s repeats", ErrUnsupportedLayout, x.Ptr)
		}
		own[h] = true
		sum += x.Size
		spans = append(spans, span{x.Offset, x.Offset + x.Size})
	}
	if sum != e.Size {
		return fmt.Errorf("%w: extents hold %d of %d bytes", ErrUnsupportedLayout, sum, e.Size)
	}
	for i, a := range spans {
		for _, b := range spans[:i] {
			if a.lo < b.hi && b.lo < a.hi {
				return fmt.Errorf("%w: file extents overlap", ErrUnsupportedLayout)
			}
		}
	}
	// Any other programmed text, stale or live, must stay intact.
	for ui := range img.Units {
		u := &img.Units[ui]
		for hi := range u.Heads {
			h := &u.Heads[hi]
			if own[h] || !h.Valid || h.TextSize == 0 {
				continue
			}
			lo := u.Offset + h.TextOffset
			hi2 := lo + h.TextSize
			for _, s := range spans {
				if s.lo < hi2 && lo < s.hi {
					return fmt.Errorf("%w: text shared with extent %d:%d of unit %d", ErrUnsupportedLayout, u.Logical, hi, ui)
				}
			}
		}
	}
	return nil
}

// sameLayout compares everything but file content.
func sameLayout(a, b *Image) error {
	if len(a.Entries) != len(b.Entries) || len(a.Omitted) != len(b.Omitted) {
		return errors.New("entry list changed")
	}
	if !sameEntry(&a.Root, &b.Root) {
		return errors.New("root changed")
	}
	for i := range a.Entries {
		x, y := &a.Entries[i], &b.Entries[i]
		if !sameEntry(x, y) || x.Target != y.Target {
			return fmt.Errorf("entry %s changed", x.Path)
		}
	}
	return nil
}

func sameEntry(x, y *Entry) bool {
	return x.Path == y.Path && string(x.RawName) == string(y.RawName) && x.Kind == y.Kind &&
		x.Mode == y.Mode && x.UID == y.UID && x.GID == y.GID && x.Mtime == y.Mtime &&
		x.Ctime == y.Ctime && x.Moves == y.Moves && x.Size == y.Size &&
		x.Dirent == y.Dirent && x.Current == y.Current && x.First == y.First &&
		x.Parent == y.Parent && slices.Equal(x.Extents, y.Extents)
}

// adopt commits an edit, keeping the layout conventions.
func (ed *Editor) adopt(buf []byte, ni *Image) {
	ni.maxExt, ni.reserve = ed.img.maxExt, ed.img.reserve
	ed.data, ed.img, ed.dirty = buf, ni, true
}

// Dirty reports whether any content was replaced.
func (ed *Editor) Dirty() bool { return ed.dirty }

// Bytes returns a copy of the whole image, trailing bytes included.
func (ed *Editor) Bytes() []byte { return slices.Clone(ed.data) }
