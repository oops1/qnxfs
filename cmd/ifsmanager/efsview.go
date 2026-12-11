package main

import (
	"fmt"
	"strings"

	"github.com/oops1/qnxfs/efs"
)

// efsStatus — строка состояния флеш-образа.
func (a *App) efsStatus() string {
	d := a.doc
	img, st := d.EFS(), d.efsStats
	name := d.Name
	if d.Path == "" {
		name = T("st.demo")
	}
	parts := []string{name, "EFS"}
	if d.Dirty() {
		parts = append(parts, T("st.modified"))
	}
	if d.Editable() {
		parts = append(parts, Tf("st.efsFree", HumanSize(d.efsFree)))
		if d.efsReclaim > 0 {
			parts = append(parts, Tf("st.efsReclaim", HumanSize(d.efsReclaim)))
		}
	} else {
		parts = append(parts, T("st.readOnly"))
	}
	parts = append(parts, eccText(d), checkText(d.efsCheck), Tf("st.entries", len(img.Entries)))
	if mp := img.Mountpoint; mp != "" {
		parts = append(parts, Tf("st.mount", mp))
	}
	parts = append(parts, img.Endian.String()+"-endian",
		Tf("st.units", HumanSize(img.UnitSize), len(img.Units), st.SpareUnits))
	return strings.Join(parts, "  ·  ")
}

func eccText(d *Document) string {
	switch {
	case d.efsBadECC > 0:
		return Tf("st.eccBad", d.efsBadECC)
	case d.efsECCValid == 0 && d.efsNoECC > 0:
		return T("st.eccNone")
	}
	return T("st.eccOK")
}

func checkText(err error) string {
	if err == nil {
		return T("st.checkOK")
	}
	return T("st.checkBad")
}

// efsProperties — «Свойства образа» для EFS.
func (a *App) efsProperties() {
	d := a.doc
	img, st := d.EFS(), d.efsStats
	var rows []any
	sec := func(s string) { rows = append(rows, &propRow{Name: s, Sec: true}) }
	add := func(k string, v any) { rows = append(rows, &propRow{Name: k, Value: fmt.Sprint(v)}) }
	bytesH := func(n int) string { return Tf("bytes", FormatSize(n)) + " (" + HumanSize(n) + ")" }

	sec(T("sec.file"))
	path := d.Path
	if path == "" {
		path = T("p.builtinDemo")
	}
	add(T("p.path"), path)
	add(T("p.format"), T("p.formatEFS"))
	add(T("p.fileSize"), Tf("bytes", FormatSize(len(d.container))))
	add(T("p.entries"), len(img.Entries))
	add(T("p.efsOmitted"), len(img.Omitted))
	add(T("p.trailing"), Tf("bytes", FormatSize(img.Trailing)))

	sec(T("sec.efsCheck"))
	add(T("p.heads"), d.efsHeads)
	add(T("p.eccMode"), T(map[bool]string{true: "p.eccYes", false: "p.eccNo"}[d.efs.HasECC]))
	add(T("p.ecc"), Tf("p.eccCounts", d.efsECCValid, d.efsBadECC, d.efsNoECC))
	if d.efsCheck == nil {
		add(T("p.check"), T("p.checkOK"))
	} else {
		add(T("p.check"), d.efsCheck.Error())
	}
	if d.Editable() {
		add(T("p.editFree"), bytesH(d.efsFree))
		add(T("p.reclaim"), bytesH(d.efsReclaim))
		add(T("p.editMode"), T("p.editYes"))
	} else {
		add(T("p.editMode"), Tf("p.editNo", d.eedErr))
	}

	sec(T("sec.efsBoot"))
	b := img.Boot
	add(T("p.revision"), fmt.Sprintf("%d.%d", b.RevMajor, b.RevMinor))
	add(T("p.endian"), img.Endian.String()+"-endian")
	add(T("p.unitSize"), bytesH(img.UnitSize))
	add(T("p.unitTotal"), Tf("p.unitTotalLine", b.UnitTotal, len(img.Units)))
	add(T("p.unitSpare"), b.UnitSpare)
	add(T("p.unitIndex"), b.UnitIndex)
	add(T("p.align"), Tf("p.alignLine", 1<<img.AlignPow2, img.AlignPow2))
	add(T("p.root"), b.Root)
	add(T("p.mount"), img.Mountpoint)

	sec(T("sec.efsUnits"))
	add(T("p.unitsData"), st.DataUnits)
	add(T("p.unitsSpare"), st.SpareUnits)
	add(T("p.unitsErased"), st.ErasedUnits)
	add(T("p.unitsInvalid"), st.InvalidUnits)
	lo, hi, minE, maxE, dup, seen := 0, 0, uint32(0), uint32(0), 0, false
	for i := range img.Units {
		u := &img.Units[i]
		if u.State != efs.UnitData && u.State != efs.UnitSpare {
			continue
		}
		if !seen || u.EraseCount < minE {
			minE = u.EraseCount
		}
		if !seen || u.EraseCount > maxE {
			maxE = u.EraseCount
		}
		seen = true
		if u.Duplicate {
			dup++
		}
		if u.State == efs.UnitData {
			l := int(u.Logical)
			if lo == 0 || l < lo {
				lo = l
			}
			hi = max(hi, l)
		}
	}
	if seen {
		add(T("p.eraseCount"), Tf("p.minMax", minE, maxE))
	}
	if hi > 0 {
		add(T("p.logical"), Tf("p.logicalLine", lo, hi))
	}
	if dup > 0 {
		add(T("p.duplicates"), dup)
	}

	sec(T("sec.efsSpace"))
	add(T("p.used"), bytesH(st.UsedBytes))
	add(T("p.free"), bytesH(st.FreeBytes))
	add(T("p.reclaimable"), bytesH(st.ReclaimableBytes))
	add(T("p.erasedBytes"), bytesH(st.ErasedBytes))
	add(T("p.storedBytes"), bytesH(st.StoredBytes))
	add(T("p.extents"), Tf("p.extentsLine", st.Extents, st.LiveExtents, st.SysExtents))
	add(T("p.deleted"), st.DeletedExtents)
	add(T("p.superseded"), st.SupersededExtents)
	add(T("p.badExtents"), st.BadExtents)
	add(T("p.orphans"), st.OrphanExtents)
	add(T("p.kinds"), Tf("p.kindsLine", st.Dirs, st.Files, st.Symlinks, st.Others))
	add(T("p.compressedN"), st.Compressed)

	if len(img.Omitted) > 0 {
		sec(Tf("sec.efsOmitted", len(img.Omitted)))
		for i, o := range img.Omitted {
			if i == 20 {
				add("…", Tf("p.more", len(img.Omitted)-i))
				break
			}
			add(DisplayPath(o.Parent)+" · "+o.Ptr.String(), o.Err)
		}
	}
	a.showProps(Tf("props.title", d.Name), rows)
}

// efsEntryRows — строки хранения записи EFS.
func (a *App) efsEntryRows(x *efs.Entry, add func(string, any)) {
	if x.Kind == efs.KindFile {
		add(T("p.stored"), Tf("bytes", FormatSize(x.Size)))
		add(T("p.unpacked"), Tf("bytes", FormatSize(x.UncompressedSize)))
		if h, ok := a.doc.InflatorInfo(x); ok {
			kind := Tf("p.compUnknown", h.Type)
			switch h.Type {
			case efs.CompressLZO:
				kind = "LZO"
			case efs.CompressUCL:
				kind = "UCL NRV2B"
			}
			add(T("p.compKind"), Tf("p.compLine", kind, FormatSize(int(h.BlockSize))))
		} else {
			add(T("p.compKind"), T("p.notCompressed"))
		}
	}
	if x.Kind == efs.KindFile {
		add(T("p.compressed"), yesNo(x.Compressed))
	}
	add(T("p.extentN"), len(x.Extents))
	add(T("p.firstExtent"), x.First)
	if len(x.Extents) > 0 {
		f := x.Extents[0]
		add(T("p.firstAt"), Tf("p.firstAtLine", FormatHex(f.Offset), FormatSize(f.Size)))
	}
	add(T("p.dirent"), x.Current)
	if x.Moves > 0 {
		add(T("p.moves"), x.Moves)
	}
}
