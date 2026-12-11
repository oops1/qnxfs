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

// moveModel re-roots from at to in the model.
func moveModel(m model, from, to string) {
	for p, v := range m {
		if p == from || strings.HasPrefix(p, from+"/") {
			delete(m, p)
			m[to+p[len(from):]] = v
		}
	}
}

func familyCases(t *testing.T) []addCase {
	var out []addCase
	for _, c := range addCases(t) {
		if !strings.HasSuffix(c.name, "ecc64") {
			out = append(out, c)
		}
	}
	return out
}

func TestMoveBasic(t *testing.T) {
	for _, c := range familyCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			start := ed.Bytes()
			mv := func(from, to string, rename bool) {
				t.Helper()
				var err error
				var info MoveInfo
				if rename {
					info, err = ed.Rename(from, to[strings.LastIndexByte("/"+to, '/'):])
				} else {
					info, err = ed.Move(from, to)
				}
				if err != nil {
					t.Fatalf("%s -> %s: %v", from, to, err)
				}
				if info.NewExtents != 1 || info.Compacted {
					t.Fatalf("info %+v", info)
				}
				moveModel(m, from, to)
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			mv("data.bin", "data2.bin", true)
			mv("scripts", "s2", true)
			mv("s2/pipe", "s2/fifo", true)
			if e, _ := lookup(ed.Image(), "s2/fifo"); e.Kind != KindFifo {
				t.Fatalf("fifo %+v", e)
			}
			if _, err := ed.AddSymlink("s2/ln", "run.sh", nil); err != nil {
				t.Fatal(err)
			}
			m["s2/ln"] = []byte("run.sh")
			mv("s2/ln", "s2/ln2", true)
			mv("s2/run.sh", "bin/run.sh", false)
			mv("bin/run.sh", "run.sh", false)
			if _, err := ed.Mkdir("fresh", nil); err != nil {
				t.Fatal(err)
			}
			m["fresh"] = nil
			mv("run.sh", "fresh/run.sh", false)
			mv("s2/lib", "bin/lib", false)
			mv("bin", "fresh/bin", false) // with compressed files
			onlyCleared(t, start, ed.Bytes())
			e, _ := lookup(ed.Image(), "fresh/bin/ucl")
			if !e.Compressed {
				t.Fatal("compressed file lost its framing")
			}
			compactOK(t, ed, m)
			if _, err := ed.Move("fresh/bin/lib/a.so", "a.so"); err != nil {
				t.Fatal(err)
			}
			moveModel(m, "fresh/bin/lib/a.so", "a.so")
			verify(t, ed, m)
		})
	}
}

func TestMoveErrors(t *testing.T) {
	c := familyCases(t)[0]
	ed, m := openCase(t, c)
	before := ed.Bytes()
	cases := []struct {
		from, to string
		want     error
	}{
		{"data.bin", "bin/tool", ErrExists},
		{"data.bin", "bin/a\x00", ErrBadName},
		{"data.bin", "bin/..", ErrBadName},
		{"data.bin", "", ErrBadName},
		{"data.bin", "empty/x", ErrNotDir},
		{"data.bin", "nope/x", ErrNotFound},
		{"nope", "x", ErrNotFound},
		{"scripts", "scripts/lib/scripts", ErrInvalidMove},
		{"scripts", "scripts/x", ErrInvalidMove},
		{"", "x", ErrInvalidMove},
	}
	for _, k := range cases {
		if _, err := ed.Move(k.from, k.to); !errors.Is(err, k.want) {
			t.Fatalf("%q -> %q: %v, want %v", k.from, k.to, err, k.want)
		}
	}
	if _, err := ed.Rename("data.bin", "a/b"); !errors.Is(err, ErrBadName) {
		t.Fatal(err)
	}
	if info, err := ed.Move("/data.bin/", "data.bin"); err != nil || info.NewExtents != 0 {
		t.Fatalf("no-op: %+v %v", info, err)
	}
	if _, err := ed.Rename("bin/tool", "tool"); err != nil || ed.Dirty() || !bytes.Equal(before, ed.Bytes()) {
		t.Fatalf("same-name rename changed the image: %v", err)
	}
	if _, err := ed.Move("data.bin", "bin//x"); !errors.Is(err, ErrBadName) {
		t.Fatal(err)
	}
	verify(t, ed, m)
}

func TestMoveChainPositions(t *testing.T) {
	for _, c := range familyCases(t) {
		ed, m := openCase(t, c)
		ed.Mkdir("d", nil)
		m["d"] = nil
		for _, n := range []string{"a", "b", "c"} {
			ed.AddFile("d/"+n, []byte(n), nil)
			m["d/"+n] = []byte(n)
		}
		for _, k := range [][2]string{{"d/a", "d/a1"}, {"d/b", "d/b1"}, {"d/c", "d/c1"}, {"d/a1", "d/a"}} {
			if _, err := ed.Move(k[0], k[1]); err != nil {
				t.Fatal(err)
			}
			moveModel(m, k[0], k[1])
			verify(t, ed, m)
		}
		compactOK(t, ed, m)
		if _, err := ed.Rename("d/b1", "b"); err != nil {
			t.Fatal(err)
		}
		moveModel(m, "d/b1", "d/b")
		verify(t, ed, m)
	}
}

func TestMoveThenEdit(t *testing.T) {
	for _, c := range familyCases(t) {
		ed, m := openCase(t, c)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		_, err := ed.Move("scripts", "bin/scripts")
		must(err)
		moveModel(m, "scripts", "bin/scripts")
		grown := pseudo(15000, 21)
		_, err = ed.Replace("bin/scripts/lib/a.so", grown)
		must(err)
		m["bin/scripts/lib/a.so"] = grown
		must(ed.Delete("bin/scripts/run.sh"))
		delete(m, "bin/scripts/run.sh")
		verify(t, ed, m)
		// File added in the moved dir, old siblings gone.
		_, err = ed.AddFile("bin/scripts/new", []byte("new"), nil)
		must(err)
		m["bin/scripts/new"] = []byte("new")
		for _, p := range []string{"data.bin", "empty"} {
			must(ed.Delete(p))
			delete(m, p)
		}
		compactOK(t, ed, m)
		_, err = ed.DeleteTree("bin/scripts")
		must(err)
		for p := range m {
			if strings.HasPrefix(p, "bin/scripts") {
				delete(m, p)
			}
		}
		compactOK(t, ed, m)
	}
}

func TestRenameBackAndForth(t *testing.T) {
	for _, c := range familyCases(t) {
		ed, m := openCase(t, c)
		free := ed.Free()
		for i := 0; i < 50; i++ {
			from, to := "bin/tool", "bin/tool2"
			if i%2 == 1 {
				from, to = to, from
			}
			if _, err := ed.Rename(from, to[4:]); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			moveModel(m, from, to)
		}
		verify(t, ed, m)
		compactOK(t, ed, m)
		// Each rename leaves its deleted dirent as a chain link.
		res := free - ed.Free()
		if res < 0 || res > 50*HeadSize+4*(1<<ed.img.AlignPow2)+2*HeadSize*len(ed.img.Units) {
			t.Fatalf("%s: residue %d", c.name, res)
		}
		t.Logf("%s: residue %d bytes after 50 renames", c.name, res)
	}
}

func TestMoveSpace(t *testing.T) {
	for _, c := range familyCases(t) {
		ed, m := openCase(t, c)
		for i := 0; ; i++ {
			p := fmt.Sprintf("fill%d", i)
			content := pseudo(3000, int64(i))
			if _, err := ed.AddFile(p, content, nil); err != nil {
				if !errors.Is(err, ErrNoSpace) {
					t.Fatal(err)
				}
				break
			}
			m[p] = content
		}
		// Squeeze out the last slots.
		for i := 0; ; i++ {
			p := fmt.Sprintf("s%d", i)
			if _, err := ed.AddFile(p, nil, nil); err != nil {
				break
			}
			m[p] = []byte{}
		}
		before := ed.Bytes()
		if _, err := ed.Rename("bin/tool", "renamed-tool-with-a-long-name"); !errors.Is(err, ErrNoSpace) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !bytes.Equal(before, ed.Bytes()) {
			t.Fatal("failed move changed the image")
		}
		if err := ed.Delete("fill0"); err != nil {
			t.Fatal(err)
		}
		delete(m, "fill0")
		info, err := ed.Rename("bin/tool", "renamed-tool-with-a-long-name")
		if err != nil || !info.Compacted {
			t.Fatalf("%+v %v", info, err)
		}
		moveModel(m, "bin/tool", "bin/renamed-tool-with-a-long-name")
		verify(t, ed, m)
	}
}

func TestCheckSharedFirst(t *testing.T) {
	b := newBuilder(t, LittleEndian, 12, 2, []uint16{1, 2, nullLogical})
	stub := b.add(ExtFile, nil)
	b.setRoot(b.build(&node{name: "/", mode: 0x41ed, kids: []*node{
		{name: "a", mode: 0x81a4, pre: stub},
		{name: "b", mode: 0x81a4, pre: stub},
	}}))
	img, err := Parse(b.bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(img.Check(), ErrInconsistent) {
		t.Fatal("shared first accepted")
	}
}

func TestMoveRandom(t *testing.T) {
	for ci, c := range addCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ed, m := openCase(t, c)
			rng := rand.New(rand.NewSource(int64(ci) + 100))
			names := []string{"a", "b", "c", "d"}
			counts := map[string]int{}
			for op := 0; op < 320; op++ {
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
				dir := dirs[rng.Intn(len(dirs))]
				p := strings.TrimPrefix(dir+"/"+names[rng.Intn(len(names))], "/")
				var err error
				kind := rng.Intn(12)
				what := ""
				switch {
				case kind < 2:
					what = "add"
					content := pseudo(rng.Intn(3000), rng.Int63())
					if _, err = ed.AddFile(p, content, nil); err == nil {
						m[p] = content
					}
				case kind < 3:
					what = "mkdir"
					if _, err = ed.Mkdir(p, nil); err == nil {
						m[p] = nil
					}
				case kind < 4 && len(all) > 0:
					what = "replace"
					f := all[rng.Intn(len(all))]
					content := pseudo(rng.Intn(5000), rng.Int63())
					if e, _ := lookup(ed.Image(), f); e.Kind != KindFile {
						continue
					}
					if _, err = ed.Replace(f, content); err == nil {
						m[f] = content
					} else if errors.Is(err, ErrUnsupportedLayout) {
						err = nil
					}
				case kind < 5 && len(all) > 0:
					what = "delete"
					v := all[rng.Intn(len(all))]
					if _, err = ed.DeleteTree(v); err == nil {
						for q := range m {
							if q == v || strings.HasPrefix(q, v+"/") {
								delete(m, q)
							}
						}
					}
				case kind < 10 && len(all) > 0:
					what = "move"
					v := all[rng.Intn(len(all))]
					if kind < 7 {
						d := ""
						if i := strings.LastIndexByte(v, '/'); i >= 0 {
							d = v[:i]
						}
						p = strings.TrimPrefix(d+"/"+names[rng.Intn(len(names))]+"r", "/")
					}
					_, exists := m[p]
					own := p == v || strings.HasPrefix(p, v+"/")
					_, err = ed.Move(v, p)
					switch {
					case p == v:
						if err != nil {
							t.Fatalf("no-op: %v", err)
						}
					case own:
						if !errors.Is(err, ErrInvalidMove) {
							t.Fatalf("op %d: %s into itself %s: %v", op, v, p, err)
						}
						err = nil
					case exists:
						if !errors.Is(err, ErrExists) {
							t.Fatalf("op %d: %s exists: %v", op, p, err)
						}
						err = nil
					case err == nil:
						moveModel(m, v, p)
					}
				default:
					what = "compact"
					_, err = ed.Compact()
				}
				switch {
				case err == nil:
					counts[what]++
				case errors.Is(err, ErrNoSpace), errors.Is(err, ErrExists) && (what == "add" || what == "mkdir"):
					counts["refused"]++
				default:
					t.Fatalf("op %d %s %s: %v", op, what, p, err)
				}
				verify(t, ed, m)
				conventionOK(t, ed, c.noECC)
			}
			if counts["move"] < 60 {
				t.Fatalf("weak run %v", counts)
			}
			t.Logf("%v", counts)
		})
	}
}
