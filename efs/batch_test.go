package efs

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// emptyDirImage has directories whose `first` is erased.
func emptyDirImage(t *testing.T, e Endian, noECC bool, align uint) []byte {
	b := newBuilder(t, e, 13, align, []uint16{1, 2, 3, 4, nullLogical})
	b.noECC = noECC
	b.setRoot(b.build(&node{name: "/", mode: 0x41ed, kids: []*node{
		{name: "tmp", mode: 0x41ed},
		{name: "tmp2", mode: 0x41ed},
		{name: "d", mode: 0x41ed, kids: []*node{
			{name: "a", mode: 0x81a4, content: []byte("a")},
			{name: "b", mode: 0x81a4, content: pseudo(2000, 1)},
		}},
		{name: "f", mode: 0x81a4, content: pseudo(3000, 2)},
		{name: "g", mode: 0x81a4, content: []byte("g")},
	}}))
	return b.bytes()
}

func eachLayout(t *testing.T, fn func(t *testing.T, data []byte)) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, noECC := range []bool{false, true} {
			for _, align := range []uint{2, 6} {
				t.Run(fmt.Sprintf("%v/noecc=%v/align=%d", e, noECC, align), func(t *testing.T) {
					fn(t, emptyDirImage(t, e, noECC, align))
				})
			}
		}
	}
}

func TestMoveIntoEmptyDir(t *testing.T) {
	eachLayout(t, func(t *testing.T, data []byte) {
		ed, m := openCase(t, addCase{data: data})
		mv := func(from, to string) {
			t.Helper()
			if _, err := ed.Move(from, to); err != nil {
				t.Fatalf("%s -> %s: %v", from, to, err)
			}
			moveModel(m, from, to)
			verify(t, ed, m)
		}
		before := ed.Bytes()
		mv("f", "tmp/f") // erased first
		mv("tmp/f", "tmp/f2")
		onlyCleared(t, before, ed.Bytes())
		for _, p := range []string{"d/a", "d/b"} {
			if err := ed.Delete(p); err != nil {
				t.Fatal(err)
			}
			delete(m, p)
		}
		mv("tmp/f2", "d/f") // emptied by deletes
		if _, err := ed.Mkdir("new", nil); err != nil {
			t.Fatal(err)
		}
		m["new"] = nil
		mv("d/f", "new/f") // created in session
		err := ed.Batch(func() error {
			if _, err := ed.Mkdir("n2", nil); err != nil {
				return err
			}
			if _, err := ed.Move("new/f", "n2/f"); err != nil {
				return err
			}
			if _, err := ed.Move("g", "tmp2/g"); err != nil {
				return err
			}
			_, err := ed.Move("d", "tmp2/d")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		m["n2"] = nil
		moveModel(m, "new/f", "n2/f")
		moveModel(m, "g", "tmp2/g")
		moveModel(m, "d", "tmp2/d")
		verify(t, ed, m)
		compactOK(t, ed, m)
	})
}

// batchOps is a fixed mixed sequence used by several tests.
func batchOps(ed *Editor) error {
	steps := []func() error{
		func() error { _, err := ed.Mkdir("x", nil); return err },
		func() error { _, err := ed.AddFile("x/a", pseudo(5000, 3), nil); return err },
		func() error { _, err := ed.AddFile("x/b", []byte("b"), nil); return err },
		func() error { _, err := ed.AddSymlink("x/l", "a", nil); return err },
		func() error { _, err := ed.Replace("x/a", pseudo(9000, 4)); return err },
		func() error { return ed.ReplaceSameSize("x/b", []byte("B")) },
		func() error { _, err := ed.Move("x/b", "tmp/b"); return err },
		func() error { _, err := ed.Rename("tmp/b", "c"); return err },
		func() error { return ed.Delete("g") },
		func() error { _, err := ed.DeleteTree("d"); return err },
		func() error { _, err := ed.MkdirAll("y/z", nil); return err },
		func() error { _, err := ed.AddFile("y/z/e", nil, nil); return err },
		func() error { _, err := ed.Replace("f", []byte("short")); return err },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			return fmt.Errorf("step %d: %w", i, err)
		}
	}
	return nil
}

func TestBatchEqualsSequential(t *testing.T) {
	eachLayout(t, func(t *testing.T, data []byte) {
		seq, _ := OpenEditor(data)
		if err := batchOps(seq); err != nil {
			t.Fatal(err)
		}
		bat, _ := OpenEditor(data)
		if err := bat.Batch(func() error { return batchOps(bat) }); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(seq.Bytes(), bat.Bytes()) || !bat.Dirty() {
			t.Fatal("batch differs from single operations")
		}
		if err := bat.Image().Check(); err != nil {
			t.Fatal(err)
		}
		// Compaction inside a batch.
		c, _ := OpenEditor(data)
		err := c.Batch(func() error {
			if err := batchOps(c); err != nil {
				return err
			}
			_, err := c.Compact()
			return err
		})
		if err != nil || c.Reclaimable() != 0 {
			t.Fatal(err)
		}
		verify(t, c, modelOf(t, seq))
	})
}

func TestBatchRollback(t *testing.T) {
	data := emptyDirImage(t, LittleEndian, true, 2)
	for _, dirtyStart := range []bool{false, true} {
		ed, _ := OpenEditor(data)
		if dirtyStart {
			ed.AddFile("pre", []byte("pre"), nil)
		}
		before, dirty, img := ed.Bytes(), ed.Dirty(), ed.Image()
		boom := errors.New("boom")
		err := ed.Batch(func() error {
			if err := batchOps(ed); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) || !bytes.Equal(ed.Bytes(), before) || ed.Dirty() != dirty || ed.Image() != img {
			t.Fatalf("rollback on fn error: %v", err)
		}
		// Fault in the final verification.
		batchVerifyHook = func(*Image) error { return errors.New("injected") }
		err = ed.Batch(func() error { return batchOps(ed) })
		batchVerifyHook = nil
		if err == nil || !strings.Contains(err.Error(), "injected") || !bytes.Equal(ed.Bytes(), before) || ed.Dirty() != dirty {
			t.Fatalf("rollback on verification: %v", err)
		}
		// Views from before the batch stay intact.
		if !bytes.Equal(img.data, before) {
			t.Fatal("old view modified")
		}
	}
}

func TestBatchFailedOperation(t *testing.T) {
	data := emptyDirImage(t, BigEndian, false, 6)
	ed, m := openCase(t, addCase{data: data})
	err := ed.Batch(func() error {
		if _, err := ed.AddFile("f", nil, nil); !errors.Is(err, ErrExists) {
			return fmt.Errorf("want ErrExists, got %v", err)
		}
		if _, err := ed.AddFile("tmp/huge", pseudo(1<<20, 1), nil); !errors.Is(err, ErrNoSpace) {
			return fmt.Errorf("want ErrNoSpace, got %v", err)
		}
		if _, err := ed.AddFile("tmp/ok", []byte("ok"), nil); err != nil {
			return err
		}
		if e, ok := ed.Lookup("tmp/ok"); !ok || e.Size != 2 {
			return errors.New("view not refreshed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m["tmp/ok"] = []byte("ok")
	verify(t, ed, m)
}

func TestBatchNested(t *testing.T) {
	data := emptyDirImage(t, LittleEndian, false, 2)
	ed, m := openCase(t, addCase{data: data})
	inner := errors.New("inner")
	err := ed.Batch(func() error {
		ed.AddFile("o1", []byte("1"), nil)
		if err := ed.Batch(func() error {
			ed.AddFile("i1", []byte("2"), nil)
			return inner
		}); !errors.Is(err, inner) {
			return fmt.Errorf("inner error lost: %v", err)
		}
		// Flattened: the inner add stays unless the outer fails.
		if _, ok := ed.Lookup("i1"); !ok {
			return errors.New("inner add undone")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m["o1"], m["i1"] = []byte("1"), []byte("2")
	verify(t, ed, m)
	before := ed.Bytes()
	err = ed.Batch(func() error {
		return ed.Batch(func() error {
			ed.AddFile("i2", []byte("3"), nil)
			return inner
		})
	})
	if !errors.Is(err, inner) || !bytes.Equal(before, ed.Bytes()) {
		t.Fatal("outer rollback of a nested failure")
	}
}

// sameView compares an incremental view with a full parse.
func sameView(t *testing.T, ed *Editor) {
	t.Helper()
	full, err := Parse(ed.data)
	if err != nil {
		t.Fatal(err)
	}
	inc := ed.img
	if !reflect.DeepEqual(inc.Units, full.Units) || !reflect.DeepEqual(inc.Entries, full.Entries) ||
		!reflect.DeepEqual(inc.Root, full.Root) || inc.HasECC != full.HasECC || !reflect.DeepEqual(inc.refd, full.refd) {
		t.Fatal("incremental view differs from a full parse")
	}
}

func TestBatchRandom(t *testing.T) {
	for ci, c := range addCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			rng := rand.New(rand.NewSource(int64(ci) + 500))
			names := []string{"a", "b", "c", "d"}
			ops, batches := 0, 0
			step := func() error {
				var dirs, all []string
				dirs = append(dirs, "")
				for p, v := range m {
					all = append(all, p)
					if v == nil {
						dirs = append(dirs, p)
					}
				}
				sort.Strings(dirs)
				sort.Strings(all)
				p := strings.TrimPrefix(dirs[rng.Intn(len(dirs))]+"/"+names[rng.Intn(len(names))], "/")
				_, exists := m[p]
				var err error
				switch k := rng.Intn(10); {
				case k < 3:
					content := pseudo(rng.Intn(2500), rng.Int63())
					if _, err = ed.AddFile(p, content, nil); err == nil {
						m[p] = content
					}
				case k < 4:
					if _, err = ed.Mkdir(p, nil); err == nil {
						m[p] = nil
					}
				case k < 5 && len(all) > 0:
					f := all[rng.Intn(len(all))]
					if e, _ := ed.Lookup(f); e.Kind != KindFile {
						return nil
					}
					exists = false
					content := pseudo(rng.Intn(4000), rng.Int63())
					if _, err = ed.Replace(f, content); err == nil {
						m[f] = content
					} else if errors.Is(err, ErrUnsupportedLayout) {
						err = nil
					}
				case k < 6 && len(all) > 0:
					exists = false
					v := all[rng.Intn(len(all))]
					if _, err = ed.DeleteTree(v); err == nil {
						for q := range m {
							if under(q, v) {
								delete(m, q)
							}
						}
					}
				case k < 9 && len(all) > 0:
					v := all[rng.Intn(len(all))]
					if under(p, v) || p == v {
						return nil
					}
					if _, err = ed.Move(v, p); err == nil {
						moveModel(m, v, p)
					}
				default:
					exists = false
					if rng.Intn(4) == 0 {
						_, err = ed.Compact()
					}
				}
				switch {
				case err == nil:
					ops++
				case errors.Is(err, ErrExists) && exists, errors.Is(err, ErrNoSpace):
				default:
					return fmt.Errorf("%s: %w", p, err)
				}
				sameView(t, ed)
				return nil
			}
			for total := 0; total < 320; {
				n := 1 + rng.Intn(25)
				total += n
				snapshot := map[string][]byte{}
				for k, v := range m {
					snapshot[k] = v
				}
				fail := rng.Intn(6) == 0
				before := ed.Bytes()
				err := ed.Batch(func() error {
					for i := 0; i < n; i++ {
						if err := step(); err != nil {
							t.Fatal(err)
						}
					}
					if fail {
						return errors.New("abandon")
					}
					return nil
				})
				if fail {
					if err == nil || !bytes.Equal(before, ed.Bytes()) {
						t.Fatal("abandoned batch kept changes")
					}
					m = snapshot
				} else if err != nil {
					t.Fatal(err)
				}
				batches++
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			if ops < 150 {
				t.Fatalf("weak run: %d ops", ops)
			}
			t.Logf("%d ops in %d batches", ops, batches)
		})
	}
}
