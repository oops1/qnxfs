package ifs

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeELF returns n bytes starting with the ELF magic.
func fakeELF(r *xorshift, n int) []byte {
	b := fxRand(r, n)
	copy(b, "\x7fELF")
	return b
}

// checkAdded verifies one new entry and its attributes.
func checkAdded(t *testing.T, ed *Editor, p string, kind EntryKind, info AddInfo, a *NewAttrs) *Entry {
	t.Helper()
	e, ok := ed.Lookup(p)
	if !ok || e.Kind != kind {
		t.Fatalf("%s missing or wrong kind", p)
	}
	if e.Ino != info.Ino || e.Ino&^inoNumberMask != 0 {
		t.Fatalf("%s: ino %#x, info %#x", p, e.Ino, info.Ino)
	}
	if typeBits[kind] != e.Mode&SIfmt {
		t.Fatalf("%s: mode %o", p, e.Mode)
	}
	if a != nil && (a.Mode != 0 && e.Mode&permMask != a.Mode || a.UID != 0 && e.UID != a.UID ||
		a.GID != 0 && e.GID != a.GID || a.Mtime != 0 && e.Mtime != a.Mtime) {
		t.Fatalf("%s: attrs %o %d %d %d, want %+v", p, e.Mode, e.UID, e.GID, e.Mtime, *a)
	}
	if kind == KindFile && (e.Offset != info.Offset || e.Size != info.Size) {
		t.Fatalf("%s: extent %#x+%d, info %+v", p, e.Offset, e.Size, info)
	}
	return e
}

// inos returns all inode numbers, failing on duplicates.
func uniqueInos(t *testing.T, img *Image) {
	t.Helper()
	seen := map[uint32]string{}
	for _, e := range img.Entries {
		n := e.Ino & inoNumberMask
		if q, dup := seen[n]; dup {
			t.Fatalf("ino %d of %s and %s", n, q, e.Path)
		}
		seen[n] = e.Path
	}
}

func TestEditorAddBasic(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		r := newXorshift(5)
		at := &NewAttrs{Mode: 0o750, UID: 7, GID: 8, Mtime: 123456}
		info, err := ed.Mkdir("new", at)
		mustNil(t, err)
		checkAdded(t, ed, "new", KindDir, info, at)
		m.entries["new"] = mEntry{kind: KindDir}

		script := []byte("#!/bin/sh\necho hi\n")
		info, err = ed.AddFile("/new/run.sh/", script, nil)
		mustNil(t, err)
		e := checkAdded(t, ed, "new/run.sh", KindFile, info, nil)
		if e.UID != 7 || e.GID != 8 || e.Mtime != 123456 {
			t.Fatalf("attrs not inherited: %+v", e)
		}
		m.entries["new/run.sh"] = mEntry{kind: KindFile, content: script}

		elf := fakeELF(r, 9000)
		info, err = ed.AddFile("new/prog", elf, nil)
		mustNil(t, err)
		e = checkAdded(t, ed, "new/prog", KindFile, info, nil)
		if e.Offset%pageSize != c.fx.offsets["bin/sh"]%pageSize && e.Offset%pageSize != 0 {
			t.Fatalf("ELF phase %#x", e.Offset%pageSize)
		}
		m.entries["new/prog"] = mEntry{kind: KindFile, content: elf}

		info, err = ed.AddSymlink("new/l", "/bin/sh", nil)
		mustNil(t, err)
		e = checkAdded(t, ed, "new/l", KindSymlink, info, nil)
		if e.Mode&permMask != 0o777 {
			t.Fatalf("link mode %o", e.Mode)
		}
		m.entries["new/l"] = mEntry{kind: KindSymlink, target: "/bin/sh"}

		info, err = ed.AddFile("new/empty", nil, nil)
		mustNil(t, err)
		checkAdded(t, ed, "new/empty", KindFile, info, nil)
		m.entries["new/empty"] = mEntry{kind: KindFile, content: []byte{}}

		root := []byte("in the root")
		info, err = ed.AddFile("rootfile", root, nil)
		mustNil(t, err)
		checkAdded(t, ed, "rootfile", KindFile, info, nil)
		m.entries["rootfile"] = mEntry{kind: KindFile, content: root}

		// Implied directory without a dirent.
		_, err = ed.AddFile("data/more", root, nil)
		mustNil(t, err)
		m.entries["data/more"] = mEntry{kind: KindFile, content: root}

		uniqueInos(t, ed.Image())
		out := checkOutput(t, c.fx, ed, m, size0)
		img := c.fx.parse(t, out)
		if img.Header.BootIno != c.fx.parse(t, c.fx.data).Header.BootIno {
			t.Fatal("boot inodes changed")
		}
		ed2, err := NewEditor(img)
		mustNil(t, err)
		got, err := ed2.ReadFile("new/prog")
		mustNil(t, err)
		if !bytes.Equal(got, elf) {
			t.Fatal("reopened content")
		}
	})
}

func TestEditorAddErrors(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		before := bytes.Clone(ed.fs)
		cases := []struct {
			err error
			fn  func() error
		}{
			{ErrExists, func() error { _, err := ed.AddFile("bin/sh", nil, nil); return err }},
			{ErrExists, func() error { _, err := ed.Mkdir("bin", nil); return err }},
			{ErrExists, func() error { _, err := ed.Mkdir("data", nil); return err }},
			{ErrNotFound, func() error { _, err := ed.AddFile("nope/x", nil, nil); return err }},
			{ErrNotDir, func() error { _, err := ed.AddFile("bin/sh/x", nil, nil); return err }},
			{ErrNotDir, func() error { _, err := ed.Mkdir("bin/link/x", nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("", nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("bin/..", nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("bin/.", nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("bin//x", nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("bin/a\x00b", nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddFile("bin/"+strings.Repeat("x", 70000), nil, nil); return err }},
			{ErrBadName, func() error { _, err := ed.AddSymlink("bin/l2", "", nil); return err }},
			{ErrNotDir, func() error { _, err := ed.MkdirAll("bin/sh/a/b", nil); return err }},
			{ErrBadName, func() error { return ed.Rename("bin/sh", "a/b") }},
			{ErrExists, func() error { return ed.Rename("bin/sh", "big") }},
			{ErrNotFound, func() error { return ed.Move("nope", "x") }},
			{ErrInvalidMove, func() error { return ed.Move("opt", "opt/sub/opt") }},
			{ErrInvalidMove, func() error { return ed.Move("", "x") }},
			{ErrNotFound, func() error { return ed.Move("bin/sh", "nope/sh") }},
		}
		for i, k := range cases {
			if err := k.fn(); !errors.Is(err, k.err) {
				t.Fatalf("case %d: %v, want %v", i, err, k.err)
			}
			if !bytes.Equal(ed.fs, before) || ed.Dirty() {
				t.Fatalf("case %d changed the editor", i)
			}
		}
		// MkdirAll failing halfway is undone.
		_, err := ed.MkdirAll("q/w/e\x00", nil)
		wantIs(t, err, ErrBadName)
		if _, ok := ed.Lookup("q"); ok || ed.Dirty() {
			t.Fatal("MkdirAll not atomic")
		}
		checkOutput(t, c.fx, ed, m, size0)
	})
}

// TestEditorAddTableGrowth forces in-place growth and relocation.
func TestEditorAddTableGrowth(t *testing.T) {
	for _, slack := range []int{0, 256} {
		for _, c := range matrix(func(o *fxOpts) { o.dirSlack = slack }) {
			t.Run(fmt.Sprint(slack, "/", c.name), func(t *testing.T) {
				ed := c.fx.editor(t)
				m := newModel(c.fx, c.ent)
				size0 := ed.Image().Header.ImageSize
				dir0 := ed.Image().Header.DirOffset
				room := ed.tableRoomEnd() - ed.chainEndOf()
				name := "x"
				if slack == 0 {
					name = strings.Repeat("x", room)
				}
				info, err := ed.Mkdir(name, nil)
				mustNil(t, err)
				mustNil(t, ed.Rename(name, "x"))
				m.entries["x"] = mEntry{kind: KindDir}
				if info.Relocated != (slack == 0) {
					t.Fatalf("relocated %v with slack %d", info.Relocated, slack)
				}
				h := ed.Image().Header
				if slack > 0 && (h.DirOffset != dir0 || info.DirentGrowth > slack) {
					t.Fatalf("in place: dir %#x growth %d", h.DirOffset, info.DirentGrowth)
				}
				if slack == 0 && (h.DirOffset < size0-4 || info.DirentGrowth < h.HdrDirSize-h.DirOffset) {
					t.Fatalf("relocated: dir %#x growth %d", h.DirOffset, info.DirentGrowth)
				}
				// Later adds reuse the room, then relocate again.
				moved := 0
				for i := 0; i < 400; i++ {
					p := fmt.Sprintf("x/f%03d", i)
					info, err := ed.AddFile(p, []byte(p), nil)
					mustNil(t, err)
					m.entries[p] = mEntry{kind: KindFile, content: []byte(p)}
					if info.Relocated {
						moved++
					}
				}
				if moved == 0 || moved > 8 {
					t.Fatalf("%d relocations in 400 adds", moved)
				}
				checkOutput(t, c.fx, ed, m, size0)
			})
		}
	}
}

func TestEditorAddManyDeleteAdd(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		r := newXorshift(11)
		_, err := ed.MkdirAll("many/a", nil)
		mustNil(t, err)
		m.entries["many"] = mEntry{kind: KindDir}
		m.entries["many/a"] = mEntry{kind: KindDir}
		for i := 0; i < 200; i++ {
			p := fmt.Sprintf("many/a/n%d", i)
			b := fxRand(r, r.below(300))
			_, err := ed.AddFile(p, b, nil)
			mustNil(t, err)
			m.entries[p] = mEntry{kind: KindFile, content: b}
		}
		checkOutput(t, c.fx, ed, m, size0)
		for i := 0; i < 200; i += 3 {
			p := fmt.Sprintf("many/a/n%d", i)
			mustNil(t, ed.Delete(p))
			m.drop(p)
		}
		dir := ed.Image().Header.DirOffset
		for i := 0; i < 60; i++ {
			p := fmt.Sprintf("many/b%d", i)
			info, err := ed.AddSymlink(p, "a", nil)
			mustNil(t, err)
			if info.Relocated {
				t.Fatal("freed table room not reused")
			}
			m.entries[p] = mEntry{kind: KindSymlink, target: "a"}
		}
		if ed.Image().Header.DirOffset != dir {
			t.Fatal("table moved")
		}
		uniqueInos(t, ed.Image())
		checkOutput(t, c.fx, ed, m, size0)
	})
}

func TestEditorAddReplaceDelete(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		r := newXorshift(3)
		_, err := ed.AddFile("etc/conf", []byte("a=1"), nil)
		mustNil(t, err)
		_, err = ed.AddFile("etc/next", []byte("next"), nil)
		mustNil(t, err)
		m.entries["etc/next"] = mEntry{kind: KindFile, content: []byte("next")}
		m.offsets["etc/next"] = ed.lookup("etc/next").Offset
		for _, n := range []int{2, 5000, 0, 70} {
			b := fxRand(r, n)
			_, err := ed.Replace("etc/conf", b)
			mustNil(t, err)
			m.entries["etc/conf"] = mEntry{kind: KindFile, content: b}
			checkOutput(t, c.fx, ed, m, size0)
		}
		mustNil(t, ed.Delete("etc/conf"))
		m.drop("etc/conf")
		_, err = ed.DeleteTree("etc")
		mustNil(t, err)
		m.drop("etc")
		m.drop("etc/next")
		checkOutput(t, c.fx, ed, m, size0)
	})
}

func TestEditorMove(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		ino := ed.lookup("opt/sub/b").Ino
		mustNil(t, ed.Rename("opt/sub", "deep"))
		mustNil(t, ed.Move("opt", "bin/opt2"))
		mustNil(t, ed.Move("bin/opt2/deep/b", "b-moved"))
		mustNil(t, ed.Move("data", "dat"))
		mustNil(t, ed.Rename("bin/link", "link"))
		ren := map[string]string{
			"opt": "bin/opt2", "opt/a": "bin/opt2/a", "opt/sub": "bin/opt2/deep",
			"opt/sub/b": "b-moved", "opt/sub/l": "bin/opt2/deep/l", "data/last": "dat/last",
		}
		for from, to := range ren {
			m.entries[to] = m.entries[from]
			if off, ok := m.offsets[from]; ok {
				m.offsets[to] = off
			}
			m.drop(from)
		}
		if e := ed.lookup("b-moved"); e == nil || e.Ino != ino {
			t.Fatal("inode changed by move")
		}
		if _, ok := ed.Lookup("optional"); !ok {
			t.Fatal("sibling with common prefix moved")
		}
		mustNil(t, ed.Move("b-moved", "b-moved"))
		checkOutput(t, c.fx, ed, m, size0)
	})
}

// TestEditorAddBounded hits ErrNoSpace in a multi-image container.
func TestEditorAddBounded(t *testing.T) {
	requireCodec(t, tcLzo)
	a := buildFx(eLE, standardEntries(), fxOpts{comp: tcLzo, validStartup: true}).data
	b := buildFx(eBE, standardEntries(), fxOpts{comp: tcNone, validStartup: true}).data
	data, offs := container([]byte{9, 9, 9, 9, 9, 9, 9, 9}, 0x8000, a, b)
	orig := bytes.Clone(data)
	ed, err := OpenEditorAt(data, offs[0])
	mustNil(t, err)
	_, err = ed.AddFile("small", []byte("fits"), nil)
	mustNil(t, err)
	out, err := ed.Bytes()
	mustNil(t, err)
	if len(out) != len(data) || !bytes.Equal(out[offs[1]:], data[offs[1]:]) {
		t.Fatal("second image shifted")
	}
	r := newXorshift(1)
	_, err = ed.AddFile("huge", fxRand(r, 0x10000), nil)
	mustNil(t, err)
	if s, bounded := ed.Slack(); !bounded || s >= 0 {
		t.Fatalf("slack %d %v", s, bounded)
	}
	_, err = ed.Bytes()
	wantIs(t, err, ErrNoSpace)
	if !bytes.Equal(data, orig) {
		t.Fatal("input modified")
	}
}

// TestEditorAddKeepsMarkAndTrailer covers startup extras.
func TestEditorAddKeepsMarkAndTrailer(t *testing.T) {
	for _, e := range encs {
		for _, comp := range []testCompress{tcLzo, tcUcl} {
			requireCodec(t, comp)
			fx := markedFx(t, e, comp)
			setWord(fx, MarkOldOffset, 0x3000001a)
			ed := fx.editor(t)
			_, err := ed.AddFile("bin/added", []byte("x"), nil)
			mustNil(t, err)
			_, err = ed.Mkdir("t", nil)
			mustNil(t, err)
			out, err := ed.Bytes()
			mustNil(t, err)
			img := fx.parse(t, out)
			if m, _ := img.Startup.Mark(); m != 0x3000001a {
				t.Fatalf("%v: mark %v", comp, m)
			}
			if sc, ok := img.StartupChecksum(); !ok || !sc.Valid() {
				t.Fatalf("%v: startup checksum", comp)
			}
			if c, ok := img.StoredChecksum(); !ok || !c.Valid() {
				t.Fatalf("%v: trailer checksum %+v %v", comp, c, ok)
			}
		}
	}
}

// TestEditorAddRandom runs add/mkdir/replace/delete/move vs a model.
func TestEditorAddRandom(t *testing.T) {
	for _, c := range matrix(func(o *fxOpts) {
		o.prefix, o.suffix = []byte("PFX"), padded(1<<20, "SFX")
	}) {
		t.Run(c.name, func(t *testing.T) {
			r := newXorshift(uint64(len(c.name))*104729 + 3)
			ed := c.fx.editor(t)
			m := newModel(c.fx, c.ent)
			size0 := ed.Image().Header.ImageSize
			steps := 300
			if testing.Short() {
				steps = 60
			}
			for step := 1; step <= steps; step++ {
				randomAddStep(t, ed, m, r, step)
				if step%25 == 0 {
					out := checkOutput(t, c.fx, ed, m, size0)
					next, err := NewEditor(c.fx.parse(t, out))
					mustNil(t, err)
					ed = next
				}
			}
			uniqueInos(t, ed.Image())
			checkOutput(t, c.fx, ed, m, size0)
		})
	}
}

// modelDir reports whether p is a directory in the model.
func modelDir(m *model, p string) (isDir, exists bool) {
	if p == "" {
		return true, true
	}
	if e, ok := m.entries[p]; ok {
		return e.kind == KindDir, true
	}
	return len(m.children(p)) > 0, len(m.children(p)) > 0
}

func randomAddStep(t *testing.T, ed *Editor, m *model, r *xorshift, step int) {
	t.Helper()
	paths := m.paths()
	var dirs []string
	for _, p := range paths {
		if d, _ := modelDir(m, p); d {
			dirs = append(dirs, p)
		}
	}
	dir := dirs[r.below(len(dirs))]
	name := joinPath(dir, fmt.Sprintf("r%d", step))
	p := paths[r.below(len(paths))]
	switch op := r.below(10); {
	case op < 3:
		b := fxRand(r, r.below(3000))
		if r.below(4) == 0 {
			b = fakeELF(r, 64+r.below(5000))
		}
		_, err := ed.AddFile(name, b, nil)
		mustNil(t, err)
		m.entries[name] = mEntry{kind: KindFile, content: b}
	case op == 3:
		_, err := ed.Mkdir(name, nil)
		mustNil(t, err)
		m.entries[name] = mEntry{kind: KindDir}
	case op == 4:
		_, err := ed.AddSymlink(name, "/"+p, nil)
		mustNil(t, err)
		m.entries[name] = mEntry{kind: KindSymlink, target: "/" + p}
	case op == 5:
		want := m.entries[p]
		b := fxRand(r, r.below(4000))
		_, err := ed.Replace(p, b)
		if want.kind != KindFile {
			wantIs(t, err, ErrNotFile)
			break
		}
		mustNil(t, err)
		m.entries[p] = mEntry{kind: KindFile, content: b}
		delete(m.offsets, p)
	case op == 6:
		err := ed.Delete(p)
		if p == "" || len(m.children(p)) > 0 {
			if err == nil {
				t.Fatalf("deleted %q", p)
			}
			break
		}
		mustNil(t, err)
		m.drop(p)
	case op == 7:
		_, err := ed.AddFile(p, nil, nil)
		if p != "" {
			wantIs(t, err, ErrExists)
		}
	default:
		if p == "" {
			wantIs(t, ed.Move(p, name), ErrInvalidMove)
			break
		}
		if dir == p || isChild(p, dir) {
			wantIs(t, ed.Move(p, name), ErrInvalidMove)
			break
		}
		mustNil(t, ed.Move(p, name))
		moved := append([]string{p}, m.children(p)...)
		for _, q := range moved {
			to := name + q[len(p):]
			m.entries[to] = m.entries[q]
			if off, ok := m.offsets[q]; ok {
				m.offsets[to] = off
			}
			m.drop(q)
		}
	}
	checkImage(t, ed.Image(), m)
}

func TestEditorMoveMore(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		mv := func(from, to string) {
			t.Helper()
			mustNil(t, ed.Move(from, to))
			for _, q := range append([]string{from}, m.children(from)...) {
				if _, ok := m.entries[q]; !ok {
					continue
				}
				dst := to + q[len(from):]
				m.entries[dst] = m.entries[q]
				if off, ok := m.offsets[q]; ok {
					m.offsets[dst] = off
				}
				m.drop(q)
			}
		}
		// No-op leaves the editor clean.
		mustNil(t, ed.Move("bin/sh", "/bin/sh/"))
		if ed.Dirty() {
			t.Fatal("no-op move made the editor dirty")
		}
		mv("dev/console", "console")
		mv("dev/fifo", "etc/fifo")
		before := map[string]Entry{}
		for _, e := range ed.Image().Entries {
			before[e.Path] = e
		}
		// Long names force table growth or relocation.
		long := strings.Repeat("L", 2000)
		dir0 := ed.Image().Header.DirOffset
		mv("bin", long)
		if ed.Image().Header.DirOffset == dir0 && ed.Image().Header.HdrDirSize < ed.chainEndOf() {
			t.Fatal("table not grown")
		}
		for _, e := range ed.Image().Entries {
			if strings.HasPrefix(e.Path, long) {
				b := before["bin"+e.Path[len(long):]]
				if e.Ino != b.Ino || e.Mode != b.Mode || e.UID != b.UID || e.Mtime != b.Mtime || e.Offset != b.Offset || e.Size != b.Size {
					t.Fatalf("%s: attributes changed", e.Path)
				}
			}
		}
		checkOutput(t, c.fx, ed, m, size0)
		mv(long, "b")
		_, err := ed.Replace("b/small", []byte("after rename"))
		mustNil(t, err)
		m.entries["b/small"] = mEntry{kind: KindFile, content: []byte("after rename")}
		delete(m.offsets, "b/small")
		mustNil(t, ed.Delete("b/big"))
		m.drop("b/big")
		mustNil(t, ed.Rename("b/link", "link2"))
		m.entries["b/link2"] = m.entries["b/link"]
		m.drop("b/link")
		checkOutput(t, c.fx, ed, m, size0)
	})
}

func TestEditorMoveDuplicates(t *testing.T) {
	ent := append(standardEntries(), fxEntry{path: "opt/a", kind: KindFile, content: []byte("second")})
	fx := buildFx(eLE, ent, fxOpts{comp: tcNone, validStartup: true})
	ed := fx.editor(t)
	first := ed.lookup("opt/a").DirentOffset
	ino := ed.lookup("opt/a").Ino
	mustNil(t, ed.Rename("opt/a", "x"))
	if e := ed.lookup("opt/x"); e == nil || e.Ino != ino {
		t.Fatal("first duplicate not moved")
	}
	got, err := ed.ReadFile("opt/a")
	mustNil(t, err)
	if string(got) != "second" || ed.lookup("opt/a").DirentOffset == first {
		t.Fatal("second duplicate changed")
	}
	wantIs(t, ed.Rename("opt/a", "x"), ErrExists)
	_, err = ed.AddFile("opt/a", nil, nil)
	wantIs(t, err, ErrExists)
}

func TestEditorMoveBounded(t *testing.T) {
	requireCodec(t, tcLzo)
	a := buildFx(eBE, standardEntries(), fxOpts{validStartup: true}).data
	b := buildFx(eLE, standardEntries(), fxOpts{comp: tcLzo, validStartup: true}).data
	data, offs := container([]byte{1, 2, 3, 4, 5, 6, 7, 8}, 0x8000, a, b)
	orig := bytes.Clone(data)
	ed, err := OpenEditorAt(data, offs[0])
	mustNil(t, err)
	name := "opt"
	for i := 0; ; i++ {
		if s, _ := ed.Slack(); s < 0 {
			break
		}
		if i > 100 {
			t.Fatal("never ran out of room")
		}
		next := fmt.Sprintf("%s-%s", name, strings.Repeat("n", 4000))[:min(60000, len(name)+4000)]
		mustNil(t, ed.Rename(name, next))
		name = next
	}
	_, err = ed.Bytes()
	wantIs(t, err, ErrNoSpace)
	if !bytes.Equal(data, orig) {
		t.Fatal("input modified")
	}
}
