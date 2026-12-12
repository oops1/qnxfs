package ifs

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// batchOps is a fixed edit script; m may be nil.
func batchOps(t *testing.T, ed *Editor, m *model) {
	t.Helper()
	r := newXorshift(42)
	set := func(p string, x mEntry) {
		if m != nil {
			m.entries[p] = x
		}
	}
	_, err := ed.Mkdir("bx", nil)
	mustNil(t, err)
	set("bx", mEntry{kind: KindDir})
	for i := 0; i < 30; i++ {
		p := fmt.Sprintf("bx/f%02d", i)
		b := fxRand(r, r.below(2000))
		_, err := ed.AddFile(p, b, nil)
		mustNil(t, err)
		set(p, mEntry{kind: KindFile, content: b})
	}
	elf := fakeELF(r, 6000)
	_, err = ed.AddFile("bx/prog", elf, nil)
	mustNil(t, err)
	set("bx/prog", mEntry{kind: KindFile, content: elf})
	_, err = ed.AddSymlink("bx/l", "/bin/sh", nil)
	mustNil(t, err)
	set("bx/l", mEntry{kind: KindSymlink, target: "/bin/sh"})
	n, err := ed.MkdirAll("deep/a/b", nil)
	if err != nil || n != 3 {
		t.Fatalf("MkdirAll %d %v", n, err)
	}
	for _, p := range []string{"deep", "deep/a", "deep/a/b"} {
		set(p, mEntry{kind: KindDir})
	}
	b := fxRand(r, 7000)
	_, err = ed.Replace("bin/big", b)
	mustNil(t, err)
	set("bin/big", mEntry{kind: KindFile, content: b})
	_, err = ed.Replace("bx/f03", []byte("short"))
	mustNil(t, err)
	set("bx/f03", mEntry{kind: KindFile, content: []byte("short")})
	mustNil(t, ed.Delete("bx/f04"))
	_, err = ed.DeleteTree("opt/sub")
	mustNil(t, err)
	mustNil(t, ed.Rename("bx/f05", strings.Repeat("r", 300)))
	mustNil(t, ed.Move("bx", "deep/a/b/bx"))
	if m == nil {
		return
	}
	delete(m.offsets, "bin/big")
	m.drop("bx/f04")
	m.drop("opt/sub")
	m.drop("opt/sub/b")
	m.drop("opt/sub/l")
	m.entries["bx/"+strings.Repeat("r", 300)] = m.entries["bx/f05"]
	m.drop("bx/f05")
	for _, p := range m.paths() {
		if p == "bx" || strings.HasPrefix(p, "bx/") {
			m.entries["deep/a/b/"+p] = m.entries[p]
			m.drop(p)
		}
	}
}

func TestBatchEqualsSequential(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, one *Editor, m *model, size0 int) {
		batchOps(t, one, nil)
		ed := c.fx.editor(t)
		err := ed.Batch(func() error {
			batchOps(t, ed, m)
			// Views reflect earlier operations.
			if _, ok := ed.Lookup("deep/a/b/bx/prog"); !ok {
				return errors.New("view stale")
			}
			return nil
		})
		mustNil(t, err)
		a, err := one.Bytes()
		mustNil(t, err)
		b := checkOutput(t, c.fx, ed, m, size0)
		if !bytes.Equal(a, b) {
			t.Fatal("batch output differs from one by one")
		}
	})
}

func TestBatchRollback(t *testing.T) {
	for _, c := range matrix(nil) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			_, err := ed.AddFile("pre", []byte("before the batch"), nil)
			mustNil(t, err)
			before, err := ed.Bytes()
			mustNil(t, err)
			view := ed.Image()
			mark, _ := ed.Mark()
			boom := errors.New("boom")
			err = ed.Batch(func() error {
				batchOps(t, ed, nil)
				if !c.fx.opts.bare {
					mustNil(t, ed.SetMark(0x30000005))
				}
				return boom
			})
			if !errors.Is(err, boom) {
				t.Fatalf("got %v", err)
			}
			if ed.Image() != view || !ed.Dirty() {
				t.Fatal("view or dirty not restored")
			}
			if m, _ := ed.Mark(); m != mark {
				t.Fatal("mark not restored")
			}
			after, err := ed.Bytes()
			mustNil(t, err)
			if !bytes.Equal(before, after) {
				t.Fatal("bytes not restored")
			}
			// A clean editor stays clean.
			fresh := c.fx.editor(t)
			if fresh.Batch(func() error { batchOps(t, fresh, nil); return boom }) == nil || fresh.Dirty() {
				t.Fatal("clean editor dirty after rollback")
			}
			out, err := fresh.Bytes()
			mustNil(t, err)
			if !bytes.Equal(out, c.fx.data) {
				t.Fatal("clean editor bytes changed")
			}
		})
	}
}

func TestBatchVerifyFailure(t *testing.T) {
	fx := buildFx(eLE, standardEntries(), fxOpts{comp: tcNone, validStartup: true})
	ed := fx.editor(t)
	fault := errors.New("injected")
	batchVerifyHook = func(*Image) error { return fault }
	defer func() { batchVerifyHook = nil }()
	err := ed.Batch(func() error {
		_, err := ed.AddFile("x", []byte("x"), nil)
		return err
	})
	wantIs(t, err, fault)
	if ed.Dirty() {
		t.Fatal("dirty after failed verification")
	}
	if _, ok := ed.Lookup("x"); ok {
		t.Fatal("entry kept")
	}
	batchVerifyHook = nil
	// Corrupted batch state is caught by the real check.
	err = ed.Batch(func() error {
		_, err := ed.AddFile("y", []byte("y"), nil)
		ed.batch.want[len(ed.batch.want)-1].sum[0] ^= 1
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "verification") {
		t.Fatalf("got %v", err)
	}
	out, err := ed.Bytes()
	mustNil(t, err)
	if !bytes.Equal(out, fx.data) {
		t.Fatal("bytes changed")
	}
}

func TestBatchFailedOpInside(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		err := ed.Batch(func() error {
			_, err := ed.AddFile("a1", []byte("one"), nil)
			mustNil(t, err)
			m.entries["a1"] = mEntry{kind: KindFile, content: []byte("one")}
			_, err = ed.AddFile("a1", []byte("dup"), nil)
			wantIs(t, err, ErrExists)
			_, err = ed.MkdirAll("q/w/e\x00", nil)
			wantIs(t, err, ErrBadName)
			if _, ok := ed.Lookup("q"); ok {
				t.Fatal("MkdirAll not undone")
			}
			wantIs(t, ed.Move("opt", "opt/x"), ErrInvalidMove)
			_, err = ed.Replace("bin", nil)
			wantIs(t, err, ErrNotFile)
			// Nested batch only runs fn.
			return ed.Batch(func() error {
				_, err := ed.Mkdir("q", nil)
				m.entries["q"] = mEntry{kind: KindDir}
				return err
			})
		})
		mustNil(t, err)
		checkOutput(t, c.fx, ed, m, size0)
	})
}

func TestBatchRelocationAndMark(t *testing.T) {
	for _, c := range matrix(nil) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			m := newModel(c.fx, c.ent)
			size0 := ed.Image().Header.ImageSize
			dir0 := ed.Image().Header.DirOffset
			err := ed.Batch(func() error {
				for i := 0; i < 40; i++ {
					p := fmt.Sprintf("%s%d", strings.Repeat("n", 200), i)
					if _, err := ed.Mkdir(p, nil); err != nil {
						return err
					}
					m.entries[p] = mEntry{kind: KindDir}
				}
				if !c.fx.opts.bare {
					return ed.SetMark(0x10000007)
				}
				return nil
			})
			mustNil(t, err)
			if ed.Image().Header.DirOffset == dir0 {
				t.Fatal("table not relocated")
			}
			if mk, _ := ed.Mark(); !c.fx.opts.bare && mk != 0x10000007 {
				t.Fatalf("mark %v", mk)
			}
			checkOutput(t, c.fx, ed, m, size0)
		})
	}
}

func TestBatchBoundedNoSpace(t *testing.T) {
	requireCodec(t, tcUcl)
	a := buildFx(eBE, standardEntries(), fxOpts{comp: tcUcl, validStartup: true}).data
	b := buildFx(eLE, standardEntries(), fxOpts{comp: tcNone, validStartup: true}).data
	data, offs := container([]byte{7, 7, 7, 7, 7, 7, 7, 7}, 0x8000, a, b)
	orig := bytes.Clone(data)
	ed, err := OpenEditorAt(data, offs[0])
	mustNil(t, err)
	r := newXorshift(9)
	err = ed.Batch(func() error {
		for i := 0; i < 10; i++ {
			if _, err := ed.AddFile(fmt.Sprintf("big%d", i), fxRand(r, 8000), nil); err != nil {
				return err
			}
		}
		return nil
	})
	wantIs(t, err, ErrNoSpace)
	if !strings.Contains(err.Error(), "available") || ed.Dirty() {
		t.Fatalf("%v dirty=%v", err, ed.Dirty())
	}
	out, err := ed.Bytes()
	mustNil(t, err)
	if !bytes.Equal(out, orig) || !bytes.Equal(data, orig) {
		t.Fatal("bytes changed")
	}
	// A fitting batch passes.
	mustNil(t, ed.Batch(func() error { _, err := ed.AddFile("small", []byte("s"), nil); return err }))
	out, err = ed.Bytes()
	mustNil(t, err)
	if len(out) != len(data) || !bytes.Equal(out[offs[1]:], data[offs[1]:]) {
		t.Fatal("second image changed")
	}
}

// TestEditorOldViewKept checks that a view outlives later edits.
func TestEditorOldViewKept(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		v := ed.Image()
		snap := bytes.Clone(v.Filesystem)
		_, err := ed.AddFile("v1", []byte("v1"), nil)
		mustNil(t, err)
		_, err = ed.Replace("bin/small", []byte("changed"))
		mustNil(t, err)
		mustNil(t, ed.Rename("bin", "bin2"))
		if !bytes.Equal(v.Filesystem, snap) {
			t.Fatal("old view modified")
		}
	})
}

// TestBatchRandom runs random operations in batches of random length.
func TestBatchRandom(t *testing.T) {
	for _, c := range matrix(func(o *fxOpts) {
		o.prefix, o.suffix = []byte("PFX"), padded(1<<20, "SFX")
	}) {
		t.Run(c.name, func(t *testing.T) {
			r := newXorshift(uint64(len(c.name))*7907 + 11)
			ed := c.fx.editor(t)
			ed.AllowBootEdits(true)
			m := newModel(c.fx, c.ent)
			size0 := ed.Image().Header.ImageSize
			steps := 320
			if testing.Short() {
				steps = 80
			}
			for step := 1; step <= steps; {
				n := 1 + r.below(30)
				saved := m.clone()
				abort := r.below(8) == 0
				err := ed.Batch(func() error {
					for k := 0; k < n && step <= steps; k++ {
						randomAddStep(t, ed, m, r, step)
						compareReparse(t, ed)
						step++
					}
					if abort {
						return errors.New("abort")
					}
					return nil
				})
				if abort {
					if err == nil {
						t.Fatal("abort ignored")
					}
					m = saved
				} else {
					mustNil(t, err)
				}
				checkImage(t, ed.Image(), m)
			}
			uniqueInos(t, ed.Image())
			checkOutput(t, c.fx, ed, m, size0)
		})
	}
}

func (m *model) clone() *model {
	c := &model{entries: map[string]mEntry{}, offsets: map[string]int{}}
	for k, v := range m.entries {
		c.entries[k] = v
	}
	for k, v := range m.offsets {
		c.offsets[k] = v
	}
	return c
}

// compareReparse checks the view against a fresh parse.
func compareReparse(t *testing.T, ed *Editor) {
	t.Helper()
	parts, err := filesystemParts(bytes.Clone(ed.buf), ed.hdr, ed.limits)
	mustNil(t, err)
	v := ed.Image()
	if len(parts.entries) != len(v.Entries) || parts.header.ImageSize != len(ed.fs) {
		t.Fatal("view and reparse differ")
	}
	for i := range v.Entries {
		a, b := v.Entries[i], parts.entries[i]
		if a.Path != b.Path || a.Ino != b.Ino || a.Offset != b.Offset || a.Size != b.Size || a.Mode != b.Mode {
			t.Fatalf("entry %d differs", i)
		}
	}
	fs := ed.fs
	if ed.endian.order().Uint32(fs[len(fs)-4:]) != ChecksumRegion(fs[:len(fs)-4], ed.endian) || -ed.sum != ChecksumRegion(fs[:len(fs)-4], ed.endian) {
		t.Fatal("running checksum wrong")
	}
}
