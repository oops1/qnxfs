package efs

// Stats summarises space and extent usage.
type Stats struct {
	Units, DataUnits, SpareUnits, ErasedUnits, InvalidUnits int

	Extents           int // all programmed headers
	SysExtents        int
	LiveExtents       int // allocated, written, not superseded
	DeletedExtents    int
	SupersededExtents int
	BadExtents        int // bad, unwritten or out of bounds
	OrphanExtents     int // live dir/file extents not reached

	Dirs, Files, Symlinks, Others, Compressed int

	UsedBytes        int // live text and headers
	FreeBytes        int // gap between text and headers
	ReclaimableBytes int // stale text and headers
	ErasedBytes      int // bytes in erased units
	StoredBytes      int // sum of entry sizes
}

// Stats computes usage counters.
func (img *Image) Stats() Stats {
	var s Stats
	s.Units = len(img.Units)
	alignMask := 1<<img.AlignPow2 - 1
	for ui := range img.Units {
		u := &img.Units[ui]
		switch u.State {
		case UnitData:
			s.DataUnits++
		case UnitSpare:
			s.SpareUnits++
		case UnitErased:
			s.ErasedUnits++
			s.ErasedBytes += u.Size
			continue
		default:
			s.InvalidUnits++
		}
		top := 0
		for hi := range u.Heads {
			h := &u.Heads[hi]
			s.Extents++
			cost := HeadSize
			if h.Valid {
				cost += (h.TextSize + alignMask) &^ alignMask
				if end := h.TextOffset + h.TextSize; end > top {
					top = end
				}
			}
			switch {
			case !h.Valid || h.Cond() == CondBad || !h.Written() && h.Cond() == CondAlloc:
				s.BadExtents++
				s.ReclaimableBytes += cost
			case h.Cond() == CondDeleted:
				s.DeletedExtents++
				s.ReclaimableBytes += cost
			case h.Superseded():
				s.SupersededExtents++
				s.ReclaimableBytes += cost
			default:
				s.LiveExtents++
				s.UsedBytes += cost
				if h.Type() == ExtSys {
					s.SysExtents++
				} else if img.refd != nil && !img.refd[img.base[ui]+hi] && u.State == UnitData && !u.Duplicate {
					s.OrphanExtents++
				}
			}
		}
		top = (top + alignMask) &^ alignMask
		if gap := u.Size - len(u.Heads)*HeadSize - top; gap > 0 && u.State == UnitData {
			s.FreeBytes += gap
		}
	}
	for i := range img.Entries {
		e := &img.Entries[i]
		switch e.Kind {
		case KindDir:
			s.Dirs++
		case KindFile:
			s.Files++
		case KindSymlink:
			s.Symlinks++
		default:
			s.Others++
		}
		if e.Compressed {
			s.Compressed++
		}
		s.StoredBytes += e.Size
	}
	return s
}
