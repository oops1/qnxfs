package efs

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"

	"sort"
	"strings"
	"testing"
)

type addCase struct {
	name  string
	noECC bool
	data  []byte
}

func addCases(t *testing.T) []addCase {
	var out []addCase
	for _, e := range []Endian{LittleEndian, BigEndian} {
		_, noecc := familyImage(t, e, true, false)
		_, packed := familyImage(t, e, true, true)
		_, ecc4 := familyImage(t, e, false, false)
		out = append(out,
			addCase{fmt.Sprintf("%v/ecc64", e), false, buildFixtureRoom(t, e, 6, 4).img},
			addCase{fmt.Sprintf("%v/noecc4", e), true, noecc},
			addCase{fmt.Sprintf("%v/noecc4packed", e), true, packed},
			addCase{fmt.Sprintf("%v/ecc4", e), false, ecc4},
		)
	}
	return out
}

func openCase(t *testing.T, c addCase) (*Editor, model) {
	t.Helper()
	ed, err := OpenEditor(c.data)
	if err != nil {
		t.Fatal(err)
	}
	return ed, modelOf(t, ed)
}

// conventionOK checks the ECC convention is kept.
func conventionOK(t *testing.T, ed *Editor, noECC bool) {
	t.Helper()
	if noECC {
		noECCOK(t, ed)
		return
	}
	if v, b, n := ed.Image().ECCStats(); b != 0 || n != 0 || v != ed.Image().nheads {
		t.Fatalf("ECC %d/%d/%d", v, b, n)
	}
}

func onlyCleared(t *testing.T, a, b []byte) {
	t.Helper()
	for i := range a {
		if b[i]&^a[i] != 0 {
			t.Fatalf("byte %#x: %#x -> %#x sets bits", i, a[i], b[i])
		}
	}
}

func TestAddBasic(t *testing.T) {
	for _, c := range addCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			step := func(info AddInfo, err error, p string, content []byte) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", p, err)
				}
				if info.NewExtents < 2 || len(info.UnitsTouched) == 0 || info.Compacted {
					t.Fatalf("%s: info %+v", p, info)
				}
				m[p] = content
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			before := ed.Bytes()
			info, err := ed.Mkdir("newdir", nil)
			step(info, err, "newdir", nil)
			script := []byte("#!/bin/sh\necho new\n")
			info, err = ed.AddFile("/newdir/run.sh", script, &NewAttrs{Mode: 0o755, UID: 7, GID: 8, Mtime: 100, Ctime: 200})
			step(info, err, "newdir/run.sh", script)
			big := pseudo(20000, 11)
			info, err = ed.AddFile("newdir/big.bin", big, nil)
			step(info, err, "newdir/big.bin", big)
			info, err = ed.AddFile("bin/extra", []byte("x"), nil)
			step(info, err, "bin/extra", []byte("x"))
			info, err = ed.AddFile("rootfile", []byte("top"), nil)
			step(info, err, "rootfile", []byte("top"))
			info, err = ed.AddFile("newdir/empty", nil, nil)
			step(info, err, "newdir/empty", []byte{})
			info, err = ed.AddSymlink("newdir/link", "../bin/extra", nil)
			step(info, err, "newdir/link", []byte("../bin/extra"))
			onlyCleared(t, before, ed.Bytes())

			img := ed.Image()
			run, _ := lookup(img, "newdir/run.sh")
			if run.Mode != 0o100755 || run.UID != 7 || run.GID != 8 || run.Mtime != 100 || run.Ctime != 200 || run.Moves != 0 {
				t.Fatalf("attrs %+v", run)
			}
			nd, _ := lookup(img, "newdir")
			big2, _ := lookup(img, "newdir/big.bin")
			// Defaults: sibling mode, parent owner and times.
			if big2.Mode != 0o100755 || big2.UID != nd.UID || big2.Mtime != nd.Mtime {
				t.Fatalf("defaults %+v vs dir %+v", big2, nd)
			}
			if l, _ := lookup(img, "newdir/link"); l.Kind != KindSymlink || l.Target != "../bin/extra" || l.Mode != 0o120777 {
				t.Fatalf("link %+v", l)
			}
			if e, _ := lookup(img, "newdir/empty"); len(e.Extents) != 0 || e.First.IsNull() {
				t.Fatalf("empty file %+v", e)
			}
			if img.Reclaimable() != 0 {
				t.Fatalf("reclaimable after adds: %d", img.Reclaimable())
			}
		})
	}
}

func TestAddErrors(t *testing.T) {
	c := addCases(t)[1]
	ed, m := openCase(t, c)
	long := strings.Repeat("n", maxNameLen)
	for _, p := range []string{"", "/", ".", "bin/..", "bin/a\x00b", "bin/" + long + "x"} {
		if _, err := ed.AddFile(p, nil, nil); !errors.Is(err, ErrBadName) {
			t.Fatalf("%q: %v", p, err)
		}
	}
	if _, err := ed.AddFile("bin/"+long, []byte("ok"), nil); err != nil {
		t.Fatal(err)
	}
	m["bin/"+long] = []byte("ok")
	if _, err := ed.AddFile("bin/tool", nil, nil); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	if _, err := ed.Mkdir("bin", nil); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	if _, err := ed.AddFile("data.bin/x", nil, nil); !errors.Is(err, ErrNotDir) {
		t.Fatal(err)
	}
	if _, err := ed.AddFile("nope/x", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := ed.AddSymlink("bin/l", "", nil); !errors.Is(err, ErrBadName) {
		t.Fatal(err)
	}
	if _, err := ed.AddFile("bin/z", inflator([]byte("q"), CompressUCL, 1024, true), nil); !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatal(err)
	}
	if _, err := ed.MkdirAll("data.bin/x/y", nil); !errors.Is(err, ErrNotDir) {
		t.Fatal(err)
	}
	verify(t, ed, m)
}

func TestMkdirAll(t *testing.T) {
	for _, c := range addCases(t)[:2] {
		ed, m := openCase(t, c)
		n, err := ed.MkdirAll("/bin/a/b/c/", nil)
		if err != nil || n != 3 {
			t.Fatalf("%d %v", n, err)
		}
		for _, p := range []string{"bin/a", "bin/a/b", "bin/a/b/c"} {
			m[p] = nil
		}
		if n, err = ed.MkdirAll("bin/a/b", nil); err != nil || n != 0 {
			t.Fatalf("again: %d %v", n, err)
		}
		if _, err := ed.AddFile("bin/a/b/c/f", []byte("deep"), nil); err != nil {
			t.Fatal(err)
		}
		m["bin/a/b/c/f"] = []byte("deep")
		verify(t, ed, m)
		if n, err := ed.DeleteTree("bin/a"); err != nil || n != 4 {
			t.Fatalf("tree %d %v", n, err)
		}
		for _, p := range []string{"bin/a", "bin/a/b", "bin/a/b/c", "bin/a/b/c/f"} {
			delete(m, p)
		}
		compactOK(t, ed, m)
	}
}

// TestAddLinkCases covers every way a child gets linked.
func TestAddLinkCases(t *testing.T) {
	for _, c := range addCases(t) {
		if strings.HasSuffix(c.name, "ecc64") {
			continue // other tree; see TestAddErasedFirst
		}
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			add := func(p string, content []byte) {
				t.Helper()
				if _, err := ed.AddFile(p, content, nil); err != nil {
					t.Fatalf("%s: %v", p, err)
				}
				m[p] = content
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			del := func(p string) {
				t.Helper()
				if err := ed.Delete(p); err != nil {
					t.Fatalf("%s: %v", p, err)
				}
				delete(m, p)
			}
			// Same name after delete; the deleted tail stays a link.
			del("scripts/run.sh")
			add("scripts/run.sh", []byte("again"))
			// Directory whose children are all deleted.
			for _, p := range []string{"scripts/lib/a.so", "scripts/lib/b.so"} {
				del(p)
			}
			add("scripts/lib/c.so", pseudo(1500, 12))
			// Children turned into stubs by compaction.
			del("scripts/lib/c.so")
			compactOK(t, ed, m)
			add("scripts/lib/d.so", pseudo(2500, 13))
			// In-session directory, then edits of new entries.
			if _, err := ed.Mkdir("fresh", nil); err != nil {
				t.Fatal(err)
			}
			m["fresh"] = nil
			add("fresh/a", pseudo(3000, 14))
			add("fresh/b", []byte("b"))
			if _, err := ed.Replace("fresh/a", pseudo(9000, 15)); err != nil {
				t.Fatal(err)
			}
			m["fresh/a"] = pseudo(9000, 15)
			del("fresh/b")
			verify(t, ed, m)
			if _, err := ed.DeleteTree("fresh"); err != nil {
				t.Fatal(err)
			}
			delete(m, "fresh")
			delete(m, "fresh/a")
			compactOK(t, ed, m)
			add("fresh", []byte("now a file"))
		})
	}
}

func TestAddErasedFirst(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		ed, m := openCase(t, addCase{data: buildFixtureRoom(t, e, 6, 2).img})
		d, _ := lookup(ed.Image(), "etc/emptydir")
		if !d.First.IsNull() {
			t.Fatal("fixture dir has a first")
		}
		before := ed.Bytes()
		if _, err := ed.AddFile("etc/emptydir/f", []byte("in empty"), nil); err != nil {
			t.Fatal(err)
		}
		m["etc/emptydir/f"] = []byte("in empty")
		onlyCleared(t, before, ed.Bytes())
		verify(t, ed, m)
		if _, err := ed.AddFile("etc/emptydir/g", []byte("second"), nil); err != nil {
			t.Fatal(err)
		}
		m["etc/emptydir/g"] = []byte("second")
		verify(t, ed, m)
	}
}

func TestAddUnlinkableTail(t *testing.T) {
	c := addCases(t)[1]
	_, data := familyImage(t, LittleEndian, true, false)
	img, _ := Parse(data)
	lp, err := img.linkPointOf(&img.Root)
	if err != nil || lp.first {
		t.Fatal(lp, err)
	}
	ui, h, _ := img.resolve(lp.tail)
	u := &img.Units[ui]
	data[u.Offset+h.Offset+24] = 0x00 // garbage in an unused next
	ed, err := OpenEditor(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ed.AddFile("x", []byte("x"), nil); !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatalf("%s: %v", c.name, err)
	}
}

func TestAddSpace(t *testing.T) {
	for _, c := range addCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			// Fill the image.
			for i := 0; ; i++ {
				p := fmt.Sprintf("fill%d", i)
				content := pseudo(5000, int64(i))
				_, err := ed.AddFile(p, content, nil)
				if errors.Is(err, ErrNoSpace) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				m[p] = content
			}
			verify(t, ed, m)
			before := ed.Bytes()
			if _, err := ed.AddFile("huge", pseudo(ed.Free()+10000, 1), nil); !errors.Is(err, ErrNoSpace) {
				t.Fatal(err)
			}
			if !bytes.Equal(before, ed.Bytes()) {
				t.Fatal("failed add changed the image")
			}
			// Space that comes back only by compaction.
			for _, p := range []string{"fill0", "fill1", "fill2"} {
				if err := ed.Delete(p); err != nil {
					t.Fatal(err)
				}
				delete(m, p)
			}
			content := pseudo(ed.Free()+6000, 2)
			info, err := ed.AddFile("after", content, nil)
			if err != nil || !info.Compacted {
				t.Fatalf("%+v %v", info, err)
			}
			m["after"] = content
			verify(t, ed, m)
			conventionOK(t, ed, c.noECC)
		})
	}
}

func TestAddCompress(t *testing.T) {
	c := addCases(t)[1]
	ed, m := openCase(t, c)
	text := textBlob(20000)
	info, err := ed.AddFile("bin/packed", text, &NewAttrs{Compress: true})
	if err != nil || !info.Recompressed {
		t.Fatalf("%+v %v", info, err)
	}
	e, _ := lookup(ed.Image(), "bin/packed")
	raw, _ := ed.Image().ReadFileRaw(e)
	if !e.Compressed || !bytes.Equal(raw, inflator(text, CompressUCL, addBlockSize, true)) {
		t.Fatal("not in inflator framing")
	}
	m["bin/packed"] = text
	noise := pseudo(5000, 3)
	if info, err = ed.AddFile("bin/noise", noise, &NewAttrs{Compress: true}); err != nil || info.Recompressed {
		t.Fatalf("%+v %v", info, err)
	}
	m["bin/noise"] = noise
	verify(t, ed, m)
}

func TestCheckDuplicateName(t *testing.T) {
	b := newBuilder(t, LittleEndian, 12, 2, []uint16{1, 2, nullLogical})
	b.setRoot(b.build(&node{name: "/", mode: 0x41ed, kids: []*node{
		{name: "a", mode: 0x81a4, content: []byte("1")},
		{name: "a", mode: 0x81a4, content: []byte("2")},
	}}))
	img, err := Parse(b.bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(img.Check(), ErrInconsistent) {
		t.Fatal("duplicate names accepted")
	}
}

func TestAddRandom(t *testing.T) {
	for ci, c := range addCases(t) {
		if ci%2 == 1 && testing.Short() {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			rng := rand.New(rand.NewSource(int64(ci) + 1))
			names := []string{"a", "b", "c", "d", "e"}
			counts := map[string]int{}
			for op := 0; op < 320; op++ {
				var dirs, files []string
				dirs = append(dirs, "")
				for p, v := range m {
					if v == nil {
						dirs = append(dirs, p)
					} else {
						files = append(files, p)
					}
				}
				sort.Strings(dirs)
				sort.Strings(files)
				dir := dirs[rng.Intn(len(dirs))]
				p := strings.TrimPrefix(dir+"/"+names[rng.Intn(len(names))], "/")
				_, exists := m[p]
				var err error
				kind := rng.Intn(10)
				switch {
				case kind < 3:
					content := pseudo(rng.Intn(4000), rng.Int63())
					if kind == 0 {
						content = content[:rng.Intn(3)]
					}
					_, err = ed.AddFile(p, content, nil)
					if err == nil {
						m[p] = content
					}
				case kind < 5:
					_, err = ed.Mkdir(p, nil)
					if err == nil {
						m[p] = nil
					}
				case kind < 6 && len(files) > 0:
					f := files[rng.Intn(len(files))]
					if e, _ := lookup(ed.Image(), f); e.Kind != KindFile {
						continue
					}
					content := pseudo(rng.Intn(6000), rng.Int63())
					if _, err = ed.Replace(f, content); err == nil {
						m[f] = content
					} else if errors.Is(err, ErrUnsupportedLayout) {
						err = nil // superseded fixture extents
					}
					exists = false
				case kind < 8 && len(dirs)+len(files) > 1:
					all := append(dirs[1:], files...)
					victim := all[rng.Intn(len(all))]
					n := 0
					n, err = ed.DeleteTree(victim)
					if err == nil {
						for q := range m {
							if q == victim || strings.HasPrefix(q, victim+"/") {
								delete(m, q)
								n--
							}
						}
						if n != 0 {
							t.Fatalf("delete count off by %d", n)
						}
					}
					exists = false
				case kind < 9:
					_, err = ed.AddSymlink(p, "target/"+p, nil)
					if err == nil {
						m[p] = []byte("target/" + p)
					}
				default:
					_, err = ed.Compact()
					exists = false
				}
				switch {
				case exists && !errors.Is(err, ErrExists):
					t.Fatalf("op %d: %s exists, got %v", op, p, err)
				case errors.Is(err, ErrExists) && !exists:
					t.Fatalf("op %d: %s: spurious %v", op, p, err)
				case errors.Is(err, ErrNoSpace):
					counts["nospace"]++
				case err != nil && !errors.Is(err, ErrExists):
					t.Fatalf("op %d (%d) %s: %v", op, kind, p, err)
				case err == nil:
					counts["ok"]++
				}
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			if counts["ok"] < 150 {
				t.Fatalf("weak run %v", counts)
			}
			t.Logf("%v, %d entries", counts, len(m))
		})
	}
}
