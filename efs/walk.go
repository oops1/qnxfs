package efs

import (
	"bytes"
	"errors"
	"strings"
)

const maxTarget = 4096

// classifyUnits decodes unit info and logical numbers.
func (img *Image) classifyUnits(pow2 uint16) {
	o := img.Endian.order()
	img.byLogi = make(map[uint16]int)
	for i := range img.Units {
		u := &img.Units[i]
		u.Logical = nullLogical
		if len(u.Heads) == 0 || u.Heads[0].Type() != ExtSys {
			if len(u.Heads) == 0 && allFF(img.data[u.Offset:u.Offset+unitInfoSize]) {
				u.State = UnitErased
			} else {
				u.State = UnitInvalid
			}
			continue
		}
		t := img.text(u, &u.Heads[0])
		e, p2, ok := readUnitInfo(t)
		if !ok || e != img.Endian || p2 != pow2 || u.Heads[0].TextOffset != 0 {
			u.State = UnitInvalid
			continue
		}
		u.InfoFlags = t[3]
		u.EraseCount = o.Uint32(t[8:])
		u.Boot = ExtPtr{o.Uint16(t[12:]), o.Uint16(t[14:])}
		u.State = UnitSpare
		if len(u.Heads) < 2 || u.Heads[1].Type() != ExtSys {
			continue
		}
		t = img.text(u, &u.Heads[1])
		if len(t) < 8 {
			continue
		}
		logi := o.Uint16(t[2:])
		u.Age = o.Uint32(t[4:])
		if len(t) >= 24 {
			copy(u.MD5[:], t[len(t)-16:])
		}
		if logi == 0 || logi == nullLogical {
			continue
		}
		u.State, u.Logical = UnitData, logi
		if j, dup := img.byLogi[logi]; dup {
			if img.Units[j].Age >= u.Age {
				u.Duplicate = true
				continue
			}
			img.Units[j].Duplicate = true
		}
		img.byLogi[logi] = i
	}
	if lu := img.Units[img.bootUnit].Logical; lu != nullLogical {
		img.Boot.Location.Logical = lu
	}
}

func allFF(b []byte) bool {
	for _, c := range b {
		if c != 0xff {
			return false
		}
	}
	return true
}

func (img *Image) resolve(p ExtPtr) (int, *Head, error) {
	if p.IsNull() {
		return 0, nil, ptrErr(p, ErrBadPointer)
	}
	ui, ok := img.byLogi[p.Logical]
	if !ok || int(p.Index) >= len(img.Units[ui].Heads) {
		return 0, nil, ptrErr(p, ErrBadPointer)
	}
	return ui, &img.Units[ui].Heads[p.Index], nil
}

func (img *Image) newGen() uint32 {
	img.gen++
	return img.gen
}

// latest follows supersede pointers to the newest extent.
func (img *Image) latest(p ExtPtr, gen uint32, strict bool) (ui int, h *Head, cur, next ExtPtr, err error) {
	for {
		ui, h, err = img.resolve(p)
		if err != nil {
			return
		}
		id := img.base[ui] + int(p.Index)
		if img.stamp[id] == gen || (strict && img.refd[id]) {
			return 0, nil, p, next, ptrErr(p, ErrLoop)
		}
		img.steps++
		if img.steps > img.maxStep {
			return 0, nil, p, next, ErrLimitsExceeded
		}
		img.stamp[id] = gen
		img.refd[id] = true
		if h.HasNext() {
			next = h.Next
		}
		cur = p
		if !h.Superseded() {
			return
		}
		p = h.Super
	}
}

func (img *Image) walkRoot() error {
	ui, h, cur, _, err := img.latest(img.Boot.Root, img.newGen(), true)
	if err != nil {
		return err
	}
	if h.Type() != ExtDir || !h.Live() {
		return ptrErr(cur, ErrBadBoot)
	}
	root, err := img.parseDirent(ui, h)
	if err != nil {
		return ptrErr(cur, err)
	}
	if root.Kind != KindDir {
		return ptrErr(cur, ErrBadBoot)
	}
	root.Dirent, root.Current, root.Parent = img.Boot.Root, cur, -1
	img.Mountpoint = strings.ToValidUTF8(string(root.RawName), "�")
	img.Root = root
	return img.walkDir(root.First, "", -1, 1)
}

func (img *Image) omit(parent string, p ExtPtr, err error) {
	img.Omitted = append(img.Omitted, Omitted{Parent: parent, Ptr: p, Err: err})
}

func (img *Image) walkDir(first ExtPtr, prefix string, parent, depth int) error {
	if depth > img.limits.MaxDepth {
		return ErrTooDeep
	}
	gen := img.newGen()
	for p := first; !p.IsNull(); {
		ui, h, cur, next, err := img.latest(p, gen, true)
		if err != nil {
			if errors.Is(err, ErrBadPointer) {
				img.omit(prefix, p, err)
				return nil
			}
			return err
		}
		if h.Type() != ExtDir {
			img.omit(prefix, p, ptrErr(cur, ErrBadDirent))
			p = next
			continue
		}
		// Empty text is a placeholder seen in real images.
		if !h.Live() || h.TextSize == 0 {
			p = next
			continue
		}
		e, err := img.parseDirent(ui, h)
		if err == nil && !validName(e.RawName) {
			err = ErrBadDirent
		}
		if err != nil {
			img.omit(prefix, p, ptrErr(cur, err))
			p = next
			continue
		}
		e.Dirent, e.Current, e.Parent = p, cur, parent
		e.Path = strings.ToValidUTF8(string(e.RawName), "�")
		if prefix != "" {
			e.Path = prefix + "/" + e.Path
		}
		if e.Kind != KindDir && !e.First.IsNull() {
			if err := img.collect(&e); err != nil {
				if errors.Is(err, ErrLimitsExceeded) {
					return err
				}
				img.omit(prefix, p, err)
				p = next
				continue
			}
		}
		if len(img.Entries) >= img.limits.MaxEntries {
			return ErrLimitsExceeded
		}
		idx := len(img.Entries)
		img.Entries = append(img.Entries, e)
		if e.Kind == KindDir {
			if err := img.walkDir(e.First, e.Path, idx, depth+1); err != nil {
				return err
			}
		}
		p = next
	}
	return nil
}

func validName(n []byte) bool {
	s := string(n)
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\x00")
}

func align4(n int) int { return (n + 3) &^ 3 }

func (img *Image) parseDirent(ui int, h *Head) (Entry, error) {
	o := img.Endian.order()
	t := img.text(&img.Units[ui], h)
	if len(t) < direntFixed {
		return Entry{}, ErrBadDirent
	}
	ss := int(o.Uint16(t))
	nameLen := int(t[3])
	statOff := ss + align4(nameLen)
	if ss < direntFixed || statOff+statSize > len(t) || int(o.Uint16(t[statOff:])) < statSize {
		return Entry{}, ErrBadDirent
	}
	name := t[ss : ss+nameLen]
	if i := bytes.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	st := t[statOff:]
	e := Entry{
		RawName: append([]byte(nil), name...),
		Moves:   t[2],
		First:   ExtPtr{o.Uint16(t[4:]), o.Uint16(t[6:])},
		Mode:    uint32(o.Uint16(st[2:])),
		UID:     o.Uint32(st[4:]),
		GID:     o.Uint32(st[8:]),
		Mtime:   o.Uint32(st[12:]),
		Ctime:   o.Uint32(st[16:]),
	}
	e.Kind = kindOf(e.Mode)
	return e, nil
}

// collect resolves the data extents of a non-directory entry.
func (img *Image) collect(e *Entry) error {
	gen := img.newGen()
	for p := e.First; !p.IsNull(); {
		ui, h, cur, next, err := img.latest(p, gen, false)
		if err != nil {
			return err
		}
		// mkefs gives fifos an empty dir-type extent.
		t := h.Type()
		empty := t == ExtDir && h.TextSize == 0
		if (t != ExtFile && t != ExtXIP && !empty) || !h.Valid {
			return ptrErr(cur, ErrBadExtent)
		}
		if h.Live() && h.TextSize > 0 {
			u := &img.Units[ui]
			e.Extents = append(e.Extents, ExtentRef{Ptr: cur, Offset: u.Offset + h.TextOffset, Size: h.TextSize})
			e.Size += h.TextSize
			if e.Size > img.limits.MaxFileSize {
				return ptrErr(cur, ErrFileTooLarge)
			}
		}
		p = next
	}
	e.UncompressedSize = e.Size
	var head [inflatorHeaderSize]byte
	n := img.copyExtents(head[:], e.Extents)
	if hdr, ok := ParseInflatorHeader(head[:n]); ok {
		e.Compressed = true
		e.UncompressedSize = int(hdr.Size)
	}
	if e.Kind == KindSymlink {
		if e.Size > maxTarget {
			return ErrBadExtent
		}
		b := make([]byte, e.Size)
		img.copyExtents(b, e.Extents)
		e.Target = strings.ToValidUTF8(string(b), "�")
	}
	return nil
}

func (img *Image) copyExtents(dst []byte, ex []ExtentRef) int {
	n := 0
	for _, x := range ex {
		if n == len(dst) {
			break
		}
		n += copy(dst[n:], img.data[x.Offset:x.Offset+x.Size])
	}
	return n
}
