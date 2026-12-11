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

// model is the expected tree: path -> content, nil for dirs.
type model map[string][]byte

func modelOf(t *testing.T, ed *Editor) model {
	t.Helper()
	m := model{}
	img := ed.Image()
	for i := range img.Entries {
		e := &img.Entries[i]
		switch e.Kind {
		case KindDir:
			m[e.Path] = nil
		default:
			c, err := img.ReadFile(e)
			if err != nil {
				t.Fatalf("%s: %v", e.Path, err)
			}
			m[e.Path] = c
		}
	}
	return m
}

func verify(t *testing.T, ed *Editor, want model) {
	t.Helper()
	img, err := Parse(ed.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if err := img.Check(); err != nil {
		t.Fatal(err)
	}
	got := modelOf(t, ed)
	if len(got) != len(want) {
		t.Fatalf("entries %d, want %d", len(got), len(want))
	}
	for p, c := range want {
		g, ok := got[p]
		if !ok || !bytes.Equal(g, c) {
			t.Fatalf("%s: got %d bytes (present %v), want %d", p, len(g), ok, len(c))
		}
	}
	st := img.Stats()
	sum := 0
	for i := range img.Entries {
		sum += img.Entries[i].Size
	}
	if st.StoredBytes != sum {
		t.Fatalf("stats stored %d vs %d", st.StoredBytes, sum)
	}
}

func openRoomy(t *testing.T, e Endian, align uint, extra int) (*Editor, model) {
	t.Helper()
	f := buildFixtureRoom(t, e, align, extra)
	ed, err := OpenEditor(f.img)
	if err != nil {
		t.Fatal(err)
	}
	return ed, modelOf(t, ed)
}

func TestDelete(t *testing.T) {
	ed, m := openRoomy(t, LittleEndian, 2, 0)
	for _, p := range []string{"bin/tool", "etc/link", "fifo", "etc/emptydir", "etc/empty"} {
		if err := ed.Delete(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		delete(m, p)
		verify(t, ed, m)
	}
	if err := ed.Delete("bin"); !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("non-empty dir: %v", err)
	}
	if err := ed.Delete("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := ed.Delete("/"); err == nil {
		t.Fatal("root deleted")
	}
	n, err := ed.DeleteTree("bin")
	if err != nil || n != 3 {
		t.Fatalf("tree: %d %v", n, err)
	}
	for p := range m {
		if p == "bin" || strings.HasPrefix(p, "bin/") {
			delete(m, p)
		}
	}
	verify(t, ed, m)
	n, err = ed.DeleteTree("etc")
	if err != nil || n != 3 {
		t.Fatalf("etc tree: %d %v", n, err)
	}
	if len(ed.Image().Entries) != 0 {
		t.Fatalf("left %d entries", len(ed.Image().Entries))
	}
	if st := ed.Image().Stats(); st.OrphanExtents != 0 || st.LiveExtents != st.SysExtents+1 {
		t.Fatalf("stats after full delete %+v", st)
	}
}

func TestReplaceSizes(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, align := range []uint{2, 6} {
			t.Run(fmt.Sprintf("%v/%d", e, align), func(t *testing.T) {
				ed, m := openRoomy(t, e, align, 6)
				orig := ed.Bytes()
				steps := []struct {
					path string
					n    int
				}{
					{"bin/tool", 2500},   // smaller, partial extent
					{"bin/tool", 2800},   // larger: refills, then a new extent
					{"etc/conf2.txt", 0}, // empty
					{"etc/conf2.txt", 9000},
					{"etc/empty", 33},
					{"bin/tool", 1400}, // exact extent boundary
					{"bin/lzo.bin", 100},
				}
				for i, s := range steps {
					c := pseudo(s.n, int64(100+i))
					info, err := ed.Replace(s.path, c)
					if err != nil {
						t.Fatalf("%s %d: %v", s.path, s.n, err)
					}
					if info.NewSize != s.n || info.InPlace {
						t.Fatalf("info %+v", info)
					}
					m[s.path] = c
					verify(t, ed, m)
				}
				if e, _ := ed.Lookup("bin/lzo.bin"); e.Compressed {
					t.Fatal("still compressed")
				}
				// Same size goes in place.
				c := pseudo(1400, 9)
				info, err := ed.Replace("bin/tool", c)
				if err != nil || !info.InPlace || len(info.UnitsTouched) != 1 {
					t.Fatalf("same size: %+v %v", info, err)
				}
				m["bin/tool"] = c
				verify(t, ed, m)
				if len(ed.Bytes()) != len(orig) {
					t.Fatal("image size changed")
				}
			})
		}
	}
}

func TestReplaceSpace(t *testing.T) {
	ed, m := openRoomy(t, LittleEndian, 6, 2)
	free := ed.Free()
	if free < 4096 {
		t.Fatalf("free %d", free)
	}
	before := ed.Bytes()
	conf, _ := ed.Lookup("etc/conf2.txt")
	_, err := ed.Replace("etc/conf2.txt", make([]byte, conf.Size+free+1))
	if !errors.Is(err, ErrNoSpace) || !strings.Contains(err.Error(), fmt.Sprint(free)) {
		t.Fatalf("no space: %v", err)
	}
	if !bytes.Equal(ed.Bytes(), before) {
		t.Fatal("refused edit changed bytes")
	}
	c := pseudo(conf.Size+free, 5)
	info, err := ed.Replace("etc/conf2.txt", c)
	if err != nil {
		t.Fatalf("exact fit: %v", err)
	}
	if ed.Free() != 0 || info.NewExtents < 2 {
		t.Fatalf("after fit: free %d info %+v", ed.Free(), info)
	}
	m["etc/conf2.txt"] = c
	verify(t, ed, m)
	if _, err := ed.Replace("etc/link", nil); !errors.Is(err, ErrNotFile) {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := ed.Replace("etc/sup.txt", nil); !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatalf("superseded chain: %v", err)
	}
	// Replace then delete gives the space back as reclaimable only.
	if err := ed.Delete("etc/conf2.txt"); err != nil {
		t.Fatal(err)
	}
	delete(m, "etc/conf2.txt")
	verify(t, ed, m)
}

func TestReplaceTouchesLittle(t *testing.T) {
	ed, _ := openRoomy(t, LittleEndian, 2, 2)
	before := ed.Bytes()
	conf, _ := ed.Lookup("etc/conf2.txt")
	info, err := ed.Replace("etc/conf2.txt", []byte("a longer configuration line\n"))
	if err != nil {
		t.Fatal(err)
	}
	if info.NewExtents != 1 || len(info.UnitsTouched) > 2 {
		t.Fatalf("info %+v", info)
	}
	// Old extent text: rewritten; its header: next programmed only.
	img := ed.Image()
	x := conf.Extents[0]
	ui := img.byLogi[x.Ptr.Logical]
	u := &img.Units[ui]
	h := &u.Heads[x.Ptr.Index]
	hb := before[u.Offset+h.Offset:][:HeadSize]
	nb := ed.Bytes()[u.Offset+h.Offset:][:HeadSize]
	for i := range hb {
		if hb[i]&nb[i] != nb[i] {
			t.Fatalf("header byte %d: %#x -> %#x sets bits", i, hb[i], nb[i])
		}
	}
}

func TestEditRandom(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, align := range []uint{2, 6} {
			t.Run(fmt.Sprintf("%v/%d", e, align), func(t *testing.T) {
				ed, m := openRoomy(t, e, align, 8)
				r := rand.New(rand.NewSource(int64(align) + int64(e)*10))
				for step := 0; step < 60; step++ {
					var files, all []string
					for p, c := range m {
						all = append(all, p)
						if en, _ := ed.Lookup(p); en.Kind == KindFile && c != nil {
							files = append(files, p)
						}
					}
					sort.Strings(files)
					sort.Strings(all)
					if len(all) == 0 {
						break
					}
					switch op := r.Intn(10); {
					case op < 7 && len(files) > 0:
						p := files[r.Intn(len(files))]
						n := r.Intn(9000)
						if r.Intn(4) == 0 {
							n = len(m[p])
						}
						c := pseudo(n, int64(step))
						_, err := ed.Replace(p, c)
						switch {
						case err == nil:
							m[p] = c
						case errors.Is(err, ErrNoSpace), errors.Is(err, ErrUnsupportedLayout):
						default:
							t.Fatalf("step %d replace %s: %v", step, p, err)
						}
					default:
						p := all[r.Intn(len(all))]
						n, err := ed.DeleteTree(p)
						if err != nil {
							t.Fatalf("step %d delete %s: %v", step, p, err)
						}
						k := 0
						for q := range m {
							if q == p || strings.HasPrefix(q, p+"/") {
								delete(m, q)
								k++
							}
						}
						if k != n {
							t.Fatalf("deleted %d, model %d", n, k)
						}
					}
					verify(t, ed, m)
				}
			})
		}
	}
}
