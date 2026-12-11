package efs

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
)

// CompactInfo describes a Compact.
type CompactInfo struct {
	Units        []int // physical units rewritten
	Reclaimed    int   // bytes added to free gaps
	HeadersFreed int   // trailing header slots erased
	FreeBefore   int
	FreeAfter    int
}

// compactable reports a unit that may be repacked.
func (img *Image) compactable(u *Unit) bool {
	if u.State != UnitData || u.Duplicate || len(u.Heads) == 0 || !u.Heads[len(u.Heads)-1].Last() {
		return false
	}
	for hi := range u.Heads {
		h := &u.Heads[hi]
		bad := h.Cond() != CondAlloc && h.Cond() != CondDeleted
		if !h.Valid || bad || !h.Written() || h.Split() {
			return false
		}
	}
	return true
}

// compactUnit repacks one unit into buf; reports a change.
//
// Current live headers keep index and text, moved down in text
// order. Stale headers (deleted or superseded) still on a walked
// chain keep their pointers but lose their text. Other stale
// headers lose text and pointers; trailing ones are erased.
func (img *Image) compactUnit(ui int, buf []byte) (changed bool, freed int) {
	u := &img.Units[ui]
	if !img.compactable(u) {
		return false, 0
	}
	o := img.Endian.order()
	n := len(u.Heads)
	link := make([]bool, n)
	last := -1
	keepText := func(h *Head) bool { return h.Live() && !h.Superseded() }
	for hi := range u.Heads {
		h := &u.Heads[hi]
		if keepText(h) || img.refd[img.base[ui]+hi] {
			link[hi] = true
			last = hi
		}
	}
	order := make([]int, 0, last+1)
	for hi := 0; hi <= last; hi++ {
		order = append(order, hi)
	}
	sort.SliceStable(order, func(a, b int) bool {
		return u.Heads[order[a]].TextOffset < u.Heads[order[b]].TextOffset
	})
	old := img.data[u.Offset : u.Offset+u.Size]
	nu := bytes.Repeat([]byte{0xff}, u.Size)
	newOff := make([]int, n)
	cur := 0
	a := 1 << img.AlignPow2
	for _, hi := range order {
		h := &u.Heads[hi]
		newOff[hi] = alignUp(cur, a)
		if keepText(h) {
			copy(nu[newOff[hi]:], old[h.TextOffset:h.TextOffset+h.TextSize])
			cur = newOff[hi] + h.TextSize
		}
	}
	w := &hdrw{img: img}
	for hi := 0; hi <= last; hi++ {
		h := &u.Heads[hi]
		off := u.Size - HeadSize*(hi+1)
		hb := nu[off : off+HeadSize]
		copy(hb, old[off:off+HeadSize])
		if !keepText(h) {
			o.PutUint16(hb[22:], 0)
			if !link[hi] {
				for k := 24; k < HeadSize; k++ {
					hb[k] = 0xff
				}
				w.flags(hb, condDelBit, flagNoNext|flagNoSuper)
				hb[13], hb[14] = 0xff, 0xff
			}
		}
		raw := uint32(newOff[hi] >> img.AlignPow2)
		hb[19] = byte(raw >> 16)
		o.PutUint16(hb[20:], uint16(raw))
		if hi == last {
			w.flags(hb, 0, flagLast)
		} else {
			w.flags(hb, flagLast, 0)
		}
		if img.HasECC {
			hb[12] = HeaderECC(hb)[0] // pointer ECC kept
		}
	}
	if bytes.Equal(nu, old) {
		return false, 0
	}
	copy(buf[u.Offset:], nu)
	return true, n - 1 - last
}

// compacted returns a repacked copy of the image data.
func (img *Image) compacted() (buf []byte, units []int, freed int) {
	buf = slices.Clone(img.data)
	for ui := range img.Units {
		if ch, f := img.compactUnit(ui, buf); ch {
			units = append(units, ui)
			freed += f
		}
	}
	return buf, units, freed
}

// Reclaimable returns bytes Compact would add to Free.
func (img *Image) Reclaimable() int {
	if img.Check() != nil {
		return 0
	}
	buf, units, _ := img.compacted()
	if len(units) == 0 {
		return 0
	}
	ni, err := Parse(buf)
	if err != nil {
		return 0
	}
	ni.maxExt, ni.reserve = img.maxExt, img.reserve
	return max(0, ni.Free()-img.Free())
}

// Reclaimable returns bytes Compact would add to Free.
func (ed *Editor) Reclaimable() int { return ed.img.Reclaimable() }

// Compact repacks units holding deleted or stale text.
//
// Logical numbers, unit headers and every live header index stay;
// live text moves down within its unit. The result must mount as
// if the driver had reclaimed each unit in place.
func (ed *Editor) Compact() (CompactInfo, error) {
	img := ed.img
	if err := img.Check(); err != nil {
		return CompactInfo{}, fmt.Errorf("before compaction: %w", err)
	}
	buf, units, freed := img.compacted()
	if len(units) == 0 {
		return CompactInfo{}, nil
	}
	info := CompactInfo{Units: units, HeadersFreed: freed, FreeBefore: img.Free()}
	gap := func(m *Image, ui int) int {
		u := &m.Units[ui]
		top := 0
		for hi := range u.Heads {
			top = max(top, u.Heads[hi].TextOffset+u.Heads[hi].TextSize)
		}
		return u.Size - len(u.Heads)*HeadSize - alignUp(top, 1<<m.AlignPow2)
	}
	before := map[string][]byte{}
	for i := range img.Entries {
		e := &img.Entries[i]
		raw, err := img.ReadFileRaw(e)
		if e.Kind != KindDir && err != nil {
			return CompactInfo{}, err
		}
		before[e.Path] = raw
	}
	err := ed.commitCompact(buf, before)
	if err != nil {
		return CompactInfo{}, err
	}
	for _, ui := range units {
		info.Reclaimed += gap(ed.img, ui) - gap(img, ui)
	}
	info.FreeAfter = ed.img.Free()
	ed.batch.compact()
	return info, nil
}

// commitCompact checks that only text offsets moved.
func (ed *Editor) commitCompact(buf []byte, before map[string][]byte) error {
	a := ed.img
	b, err := Parse(buf)
	if err != nil {
		return fmt.Errorf("re-parse failed, compaction discarded: %w", err)
	}
	if err := b.Check(); err != nil {
		return fmt.Errorf("%w, compaction discarded", err)
	}
	if len(a.Entries) != len(b.Entries) || !sameEntry(&a.Root, &b.Root) {
		return fmt.Errorf("entry list changed, compaction discarded")
	}
	for i := range a.Entries {
		x, y := &a.Entries[i], &b.Entries[i]
		ok := x.Path == y.Path && x.Kind == y.Kind && x.Mode == y.Mode && x.UID == y.UID &&
			x.GID == y.GID && x.Mtime == y.Mtime && x.Ctime == y.Ctime && x.Moves == y.Moves &&
			x.Size == y.Size && x.First == y.First && x.Dirent == y.Dirent && x.Current == y.Current &&
			x.Parent == y.Parent && x.Target == y.Target && x.Compressed == y.Compressed &&
			string(x.RawName) == string(y.RawName) && len(x.Extents) == len(y.Extents)
		for k := 0; ok && k < len(x.Extents); k++ {
			ok = x.Extents[k].Ptr == y.Extents[k].Ptr && x.Extents[k].Size == y.Extents[k].Size
		}
		if ok {
			raw, err := b.ReadFileRaw(y)
			ok = (err == nil || y.Kind == KindDir) && bytes.Equal(raw, before[x.Path])
		}
		if !ok {
			return fmt.Errorf("entry %s changed, compaction discarded", x.Path)
		}
	}
	ed.adopt(buf, b)
	return nil
}
