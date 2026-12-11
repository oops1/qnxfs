package efs

import (
	"errors"
	"fmt"
)

// ErrInconsistent reports a failed consistency check.
var ErrInconsistent = errors.New("efs: image fails consistency check")

// Check verifies structural invariants strictly.
//
// Every header has a valid ECC and text inside its unit; LAST is
// set on the final header of each unit only; text ranges do not
// overlap; the free gap of each data unit is erased; nothing is
// omitted, bad or orphaned; no data extent belongs to two entries;
// no two live entries share a path or a `first` pointer.
func (img *Image) Check() error {
	fail := func(f string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInconsistent, fmt.Sprintf(f, a...))
	}
	if n := img.VerifyECC(); n != 0 {
		return fail("%d headers with bad ECC", n)
	}
	if len(img.Omitted) != 0 {
		return fail("%d omitted entries", len(img.Omitted))
	}
	for ui := range img.Units {
		u := &img.Units[ui]
		if len(u.Heads) == 0 {
			continue
		}
		hdrStart := u.Size - len(u.Heads)*HeadSize
		top := 0
		for hi := range u.Heads {
			h := &u.Heads[hi]
			if !h.Valid {
				return fail("unit %d header %d: text outside unit", ui, hi)
			}
			if h.Last() != (hi == len(u.Heads)-1) {
				return fail("unit %d header %d: misplaced LAST flag", ui, hi)
			}
			end := h.TextOffset + h.TextSize
			top = max(top, end)
			if h.TextSize == 0 {
				continue
			}
			for gi := range hi {
				g := &u.Heads[gi]
				if g.TextSize > 0 && h.TextOffset < g.TextOffset+g.TextSize && g.TextOffset < end {
					return fail("unit %d: text of headers %d and %d overlaps", ui, gi, hi)
				}
			}
		}
		if top > hdrStart {
			return fail("unit %d: text overruns headers", ui)
		}
		gs := alignUp(top, 1<<img.AlignPow2)
		if u.State == UnitData && gs < hdrStart && !allFF(img.data[u.Offset+gs:u.Offset+hdrStart]) {
			return fail("unit %d: free gap not erased", ui)
		}
	}
	st := img.Stats()
	if st.BadExtents != 0 || st.OrphanExtents != 0 {
		return fail("%d bad and %d orphan extents", st.BadExtents, st.OrphanExtents)
	}
	owner := map[ExtPtr]string{}
	paths := map[string]bool{}
	firsts := map[ExtPtr]string{}
	for i := range img.Entries {
		e := &img.Entries[i]
		if paths[e.Path] {
			return fail("duplicate entry /%s", e.Path)
		}
		paths[e.Path] = true
		if o, dup := firsts[e.First]; dup && !e.First.IsNull() {
			return fail("/%s and /%s share their first extent", o, e.Path)
		}
		firsts[e.First] = e.Path
		for _, x := range e.Extents {
			if o, dup := owner[x.Ptr]; dup {
				return fail("extent %s shared by /%s and /%s", x.Ptr, o, e.Path)
			}
			owner[x.Ptr] = e.Path
		}
	}
	return nil
}

func alignUp(n, a int) int { return (n + a - 1) &^ (a - 1) }
