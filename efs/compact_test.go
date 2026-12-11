package efs

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
)

// compactOK compacts and checks the info against the image.
func compactOK(t *testing.T, ed *Editor, m model) CompactInfo {
	t.Helper()
	before := ed.Bytes()
	rec, free := ed.Reclaimable(), ed.Free()
	info, err := ed.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if ed.Free() != free+rec {
		t.Fatalf("free %d -> %d, reclaimable was %d", free, ed.Free(), rec)
	}
	after := ed.Bytes()
	img := ed.Image()
	for ui := range img.Units {
		u := &img.Units[ui]
		same := bytes.Equal(before[u.Offset:u.Offset+u.Size], after[u.Offset:u.Offset+u.Size])
		if same == slices.Contains(info.Units, ui) {
			t.Fatalf("unit %d: changed=%v, listed=%v", ui, !same, !same)
		}
	}
	if len(info.Units) > 0 && (info.FreeBefore != free || info.FreeAfter != ed.Free() || info.Reclaimed <= 0) {
		t.Fatalf("info %+v", info)
	}
	verify(t, ed, m)
	if ed.Reclaimable() != 0 {
		t.Fatalf("reclaimable after compact %d", ed.Reclaimable())
	}
	again, err := ed.Compact()
	if err != nil || len(again.Units) != 0 || !bytes.Equal(ed.Bytes(), after) {
		t.Fatalf("second compact: %+v %v", again, err)
	}
	return info
}

func TestCompactSiblings(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, a := range []uint{2, 6} {
			t.Run(fmt.Sprintf("%v/%d", e, a), func(t *testing.T) {
				for _, victims := range [][]string{
					{"bin/tool"},    // first child
					{"bin/lzo.bin"}, // middle
					{"bin/ucl.bin"}, // last
					{"bin/tool", "bin/ucl.bin", "etc/emptydir", "fifo"},
				} {
					ed, m := openRoomy(t, e, a, 2)
					for _, v := range victims {
						if err := ed.Delete(v); err != nil {
							t.Fatal(err)
						}
						delete(m, v)
					}
					if info := compactOK(t, ed, m); len(info.Units) == 0 {
						t.Fatalf("%v: nothing compacted", victims)
					}
				}
			})
		}
	}
}

func TestCompactTrees(t *testing.T) {
	ed, m := openRoomy(t, LittleEndian, 6, 2)
	if _, err := ed.DeleteTree("bin"); err != nil {
		t.Fatal(err)
	}
	for p := range m {
		if p == "bin" || strings.HasPrefix(p, "bin/") {
			delete(m, p)
		}
	}
	info := compactOK(t, ed, m)
	if info.HeadersFreed == 0 {
		t.Fatalf("no trailing headers freed: %+v", info)
	}
	// Middle slots: deleted, no text, no pointers unless linked.
	img := ed.Image()
	slots := 0
	for _, ui := range info.Units {
		for _, h := range img.Units[ui].Heads {
			if h.Cond() == CondDeleted {
				slots++
				if h.TextSize != 0 || !img.refd[img.base[ui]+h.Index] && (h.HasNext() || !h.Next.IsNull()) {
					t.Fatalf("unit %d slot %d: %+v", ui, h.Index, h)
				}
			}
		}
	}
	if _, err := ed.DeleteTree("etc"); err != nil {
		t.Fatal(err)
	}
	for p := range m {
		if p == "etc" || strings.HasPrefix(p, "etc/") {
			delete(m, p)
		}
	}
	compactOK(t, ed, m)
}

func TestCompactShrinkAndGrow(t *testing.T) {
	ed, m := openRoomy(t, BigEndian, 2, 0)
	c := pseudo(700, 1)
	if _, err := ed.Replace("bin/tool", c); err != nil {
		t.Fatal(err)
	}
	m["bin/tool"] = c
	if ed.Reclaimable() <= 0 {
		t.Fatalf("reclaimable %d", ed.Reclaimable())
	}
	compactOK(t, ed, m)
	big := pseudo(len(m["etc/conf2.txt"])+ed.Free(), 2)
	info, err := ed.Replace("etc/conf2.txt", big)
	if err != nil || info.Compacted {
		t.Fatalf("grow into regained space: %+v %v", info, err)
	}
	m["etc/conf2.txt"] = big
	verify(t, ed, m)
}

func TestReplaceAutoCompact(t *testing.T) {
	ed, m := openRoomy(t, LittleEndian, 2, 0)
	if err := ed.Delete("bin/tool"); err != nil {
		t.Fatal(err)
	}
	delete(m, "bin/tool")
	free, rec := ed.Free(), ed.Reclaimable()
	conf := m["etc/conf2.txt"]
	before := ed.Bytes()
	_, err := ed.Replace("etc/conf2.txt", make([]byte, len(conf)+free+rec+1))
	if !errors.Is(err, ErrNoSpace) || !strings.Contains(err.Error(), fmt.Sprintf("%d reclaimable", rec)) {
		t.Fatalf("too big: %v", err)
	}
	if !bytes.Equal(ed.Bytes(), before) {
		t.Fatal("refusal changed bytes")
	}
	c := pseudo(len(conf)+free+rec/2, 3)
	info, err := ed.Replace("etc/conf2.txt", c)
	if err != nil || !info.Compacted || info.Reclaimed <= 0 {
		t.Fatalf("auto compact: %+v %v", info, err)
	}
	m["etc/conf2.txt"] = c
	verify(t, ed, m)
}

func TestCompactRandom(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, a := range []uint{2, 6} {
			t.Run(fmt.Sprintf("%v/%d", e, a), func(t *testing.T) {
				ed, m := openRoomy(t, e, a, 4)
				r := rand.New(rand.NewSource(int64(a)*7 + int64(e)))
				compacted, replaced := 0, 0
				for step := 0; step < 220; step++ {
					var files, all []string
					for p, c := range m {
						all = append(all, p)
						if en, _ := ed.Lookup(p); en.Kind == KindFile && c != nil {
							files = append(files, p)
						}
					}
					sort.Strings(files)
					sort.Strings(all)
					op := r.Intn(20)
					switch {
					case op < 13 && len(files) > 0:
						p := files[r.Intn(len(files))]
						c := pseudo(r.Intn(7000), int64(step))
						info, err := ed.Replace(p, c)
						switch {
						case err == nil:
							m[p] = c
							replaced++
							if info.Compacted {
								compacted++
							}
						case errors.Is(err, ErrNoSpace), errors.Is(err, ErrUnsupportedLayout):
						default:
							t.Fatalf("step %d replace %s: %v", step, p, err)
						}
					case op < 15 && len(all) > 3:
						p := all[r.Intn(len(all))]
						if _, err := ed.DeleteTree(p); err != nil {
							t.Fatalf("step %d delete %s: %v", step, p, err)
						}
						for q := range m {
							if q == p || strings.HasPrefix(q, p+"/") {
								delete(m, q)
							}
						}
					default:
						compactOK(t, ed, m)
						compacted++
					}
					verify(t, ed, m)
				}
				t.Logf("compactions %d, replaces %d", compacted, replaced)
				if compacted == 0 || replaced < 20 {
					t.Fatalf("weak run: %d compactions, %d replaces", compacted, replaced)
				}
			})
		}
	}
}

func TestCompactSlots(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		b := newBuilder(t, e, 12, 2, []uint16{1, 2, nullLogical})
		nodes := []*node{
			{name: "a", mode: 0x81a4, content: pseudo(300, 1)},
			{name: "b", mode: 0x81a4, content: pseudo(300, 2)},
			{name: "c", mode: 0x81a4, content: pseudo(300, 3)},
		}
		b.setRoot(b.build(&node{name: "/", mode: 0x41ed, kids: nodes}))
		ed, err := OpenEditor(b.bytes())
		if err != nil {
			t.Fatal(err)
		}
		m := modelOf(t, ed)
		bData, cData := firstOf(b, nodes[1].ptr), firstOf(b, nodes[2].ptr)
		for _, p := range []string{"b", "c"} {
			if err := ed.Delete(p); err != nil {
				t.Fatal(err)
			}
			delete(m, p)
		}
		compactOK(t, ed, m)
		img := ed.Image()
		u := &img.Units[img.byLogi[1]]
		head := func(p ExtPtr) *Head { return &u.Heads[p.Index] }
		// Middle data slot: deleted, no text, no pointers.
		if h := head(bData); h.Cond() != CondDeleted || h.TextSize != 0 || !h.Next.IsNull() || h.HasNext() {
			t.Fatalf("%v: middle slot %+v", e, h)
		}
		// Unlinked dirent of b keeps its next to c.
		if h := head(nodes[1].ptr); h.TextSize != 0 || h.Next != nodes[2].ptr || !h.HasNext() {
			t.Fatalf("%v: link slot %+v", e, h)
		}
		if h := head(cData); h.TextSize != 0 {
			t.Fatalf("%v: c data %+v", e, h)
		}
		if l := &u.Heads[len(u.Heads)-1]; !l.Last() {
			t.Fatal("LAST lost")
		}
	}
}
