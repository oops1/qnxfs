package efs

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// confinedTo fails if out differs from in outside ex.
func confinedTo(t *testing.T, in, out []byte, ex []ExtentRef) int {
	t.Helper()
	if len(in) != len(out) {
		t.Fatalf("size %d -> %d", len(in), len(out))
	}
	n := 0
	for i := range in {
		if in[i] == out[i] {
			continue
		}
		n++
		ok := false
		for _, x := range ex {
			if i >= x.Offset && i < x.Offset+x.Size {
				ok = true
				break
			}
		}
		if !ok {
			t.Fatalf("byte %#x changed outside the file's extents", i)
		}
	}
	return n
}

func flipped(b []byte) []byte {
	c := bytes.Clone(b)
	for i := range c {
		c[i] = ^c[i]
	}
	return c
}

func TestReplaceSameSize(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, align := range []uint{2, 6} {
			t.Run(e.String()+"/"+string(rune('0'+align)), func(t *testing.T) {
				f := buildFixture(t, e, align)
				input := append(bytes.Clone(f.img), bytes.Repeat([]byte{0xff}, 77)...)
				orig := bytes.Clone(input)
				ed, err := OpenEditor(input)
				if err != nil {
					t.Fatal(err)
				}
				if ed.Dirty() || !bytes.Equal(ed.Bytes(), orig) {
					t.Fatal("fresh editor differs from input")
				}
				before := ed.Image()

				// Multi-extent file across units.
				tool, _ := ed.Lookup("/bin/tool")
				toolEx := tool.Extents
				newTool := flipped(f.want["bin/tool"])
				if err := ed.ReplaceSameSize("/bin/tool", newTool); err != nil {
					t.Fatal(err)
				}
				out1 := ed.Bytes()
				if n := confinedTo(t, orig, out1, toolEx); n == 0 {
					t.Fatal("nothing changed")
				}
				if got, _ := ed.ReadFile("bin/tool"); !bytes.Equal(got, newTool) {
					t.Fatal("tool read-back")
				}
				if !ed.Dirty() || ed.Image() == before {
					t.Fatal("not dirty or view not refreshed")
				}
				if err := sameLayout(before, ed.Image()); err != nil {
					t.Fatal(err)
				}
				if ed.Image().Trailing != 77 {
					t.Fatal("trailing bytes lost")
				}

				// Single extent, second edit on top of the first.
				conf, _ := ed.Lookup("etc/conf2.txt")
				if len(conf.Extents) != 1 {
					t.Fatalf("conf extents %d", len(conf.Extents))
				}
				if err := ed.ReplaceSameSize("etc/conf2.txt", []byte("key=VALUE\n")); err != nil {
					t.Fatal(err)
				}
				confinedTo(t, out1, ed.Bytes(), conf.Extents)
				if got, _ := ed.ReadFile("etc/conf2.txt"); string(got) != "key=VALUE\n" {
					t.Fatalf("conf %q", got)
				}
				if got, _ := ed.ReadFile("bin/tool"); !bytes.Equal(got, newTool) {
					t.Fatal("tool lost after second edit")
				}

				// Superseded data: only the current extents change.
				out2 := ed.Bytes()
				sup, _ := ed.Lookup("etc/sup.txt")
				old := f.b.text(f.sup[0])
				oldCopy := bytes.Clone(old)
				newSup := flipped(f.want["etc/sup.txt"])
				if err := ed.ReplaceSameSize("etc/sup.txt", newSup); err != nil {
					t.Fatal(err)
				}
				out3 := ed.Bytes()
				confinedTo(t, out2, out3, sup.Extents)
				if !bytes.Contains(out3, oldCopy) {
					t.Fatal("superseded text modified")
				}
				if got, _ := ed.ReadFile("etc/sup.txt"); !bytes.Equal(got, newSup) {
					t.Fatal("sup read-back")
				}

				// Other files untouched.
				for _, p := range []string{"bin/lzo.bin", "bin/ucl.bin", "etc/link"} {
					if got, _ := ed.ReadFile(p); !bytes.Equal(got, f.want[p]) {
						t.Errorf("%s changed", p)
					}
				}
				if !bytes.Equal(input, orig) {
					t.Fatal("input slice modified")
				}
				if len(out3) != len(orig) {
					t.Fatal("size changed")
				}
			})
		}
	}
}

func TestReplaceSameSizeRefusals(t *testing.T) {
	f := buildFixture(t, LittleEndian, 2)
	ed, err := OpenEditor(f.img)
	if err != nil {
		t.Fatal(err)
	}
	tool := f.want["bin/tool"]
	cases := []struct {
		path    string
		content []byte
		want    error
	}{
		{"bin/tool", tool[:len(tool)-1], ErrSizeMismatch},
		{"bin/tool", append(bytes.Clone(tool), 0), ErrSizeMismatch},
		{"bin", nil, ErrNotFile},
		{"etc/emptydir", nil, ErrNotFile},
		{"etc/link", []byte("../bin/xxxx"), ErrNotFile},
		{"fifo", nil, ErrNotFile},
		{"nope", nil, ErrNotFound},
		{"bin/lzo.bin", make([]byte, len(f.raw["bin/lzo.bin"])), ErrCompressed},
	}
	for _, c := range cases {
		if err := ed.ReplaceSameSize(c.path, c.content); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.path, err, c.want)
		}
	}
	err = ed.ReplaceSameSize("bin/tool", tool[:10])
	if err == nil || !strings.Contains(err.Error(), "6000") || !strings.Contains(err.Error(), "10") {
		t.Errorf("mismatch message %v", err)
	}
	if _, err := ed.ReadFile("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ReadFile missing: %v", err)
	}
	if err := ed.ReplaceSameSize("etc/empty", nil); err != nil {
		t.Errorf("empty: %v", err)
	}
	if err := ed.ReplaceSameSize("etc/empty", []byte{1}); !errors.Is(err, ErrSizeMismatch) {
		t.Errorf("empty with data: %v", err)
	}
	if ed.Dirty() || !bytes.Equal(ed.Bytes(), f.img) {
		t.Fatal("refusals changed the image")
	}
}

func TestReplaceUnsupportedLayout(t *testing.T) {
	ptrOf := func(f *fixture, path string) ExtPtr {
		img, err := Parse(f.img)
		if err != nil {
			t.Fatal(err)
		}
		e, ok := lookup(img, path)
		if !ok {
			t.Fatalf("%s missing", path)
		}
		return e.Extents[0].Ptr
	}
	check := func(name string, data []byte, path string, n int) {
		ed, err := OpenEditor(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := ed.ReplaceSameSize(path, make([]byte, n)); !errors.Is(err, ErrUnsupportedLayout) {
			t.Errorf("%s: %v", name, err)
		}
		if ed.Dirty() || !bytes.Equal(ed.Bytes(), data) {
			t.Errorf("%s: image changed", name)
		}
	}

	// conf2.txt text overlaps another extent in its unit.
	f := buildFixture(t, LittleEndian, 2)
	p := ptrOf(f, "etc/conf2.txt")
	u := f.b.byLogi[p.Logical]
	other := -1
	for i, h := range u.heads {
		if i != int(p.Index) && h.typ != ExtSys && h.size >= 10 {
			other = i
			break
		}
	}
	if other < 0 {
		t.Fatal("no neighbour extent")
	}
	f.b.head(p).off = u.heads[other].off
	check("overlap", f.b.bytes(), "etc/conf2.txt", 10)

	// XIP data extent.
	f = buildFixture(t, BigEndian, 6)
	f.b.head(ptrOf(f, "bin/tool")).typ = ExtXIP
	check("xip", f.b.bytes(), "bin/tool", 6000)
}
