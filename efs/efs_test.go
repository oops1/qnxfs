package efs

import (
	"bytes"
	"errors"
	"math/rand"
	"strings"
	"testing"
)

type fixture struct {
	img  []byte
	b    *builder
	want map[string][]byte // decompressed content
	raw  map[string][]byte // stored content
	kind map[string]Kind
	sup  [2]ExtPtr // superseded and replacing data extent
}

func pseudo(n int, seed int64) []byte {
	r := rand.New(rand.NewSource(seed))
	b := make([]byte, n)
	r.Read(b)
	return b
}

func textBlob(n int) []byte {
	var s strings.Builder
	for i := 0; s.Len() < n; i++ {
		s.WriteString("line of config text number ")
		s.WriteString(strings.Repeat("x", i%7))
		s.WriteByte('\n')
	}
	return []byte(s.String()[:n])
}

func buildFixture(t testing.TB, e Endian, align uint) *fixture {
	return buildFixtureRoom(t, e, align, 0)
}

// buildFixtureRoom appends extra empty data units.
func buildFixtureRoom(t testing.TB, e Endian, align uint, extra int) *fixture {
	logi := []uint16{1, 2, 3, nullLogical, 5, 4, 6, 7, 8, 9, 0}
	for i := 0; i < extra; i++ {
		logi = append(logi, uint16(10+i))
	}
	b := newBuilder(t, e, 12, align, logi)
	tool := pseudo(6000, 1)
	lzoPlain := textBlob(5000)
	uclPlain := textBlob(3333)
	lzoRaw := inflator(lzoPlain, CompressLZO, 1024, true)
	uclRaw := inflator(uclPlain, CompressUCL, 1000, false)
	supOld := pseudo(1800, 2)
	conf := []byte("key=value\n")

	supNode := &node{name: "sup.txt", mode: 0x81a4, content: supOld}
	confNode := &node{name: "conf.txt", mode: 0x81a4, content: conf}
	root := &node{name: "/mnt/test", mode: 0x41ed, kids: []*node{
		{name: "bin", mode: 0x41ed, kids: []*node{
			{name: "tool", mode: 0x81ed, content: tool},
			{name: "gone.txt", mode: 0x81a4, content: []byte("deleted data"), deleted: true},
			{name: "lzo.bin", mode: 0x81ed, content: lzoRaw},
			{name: "ucl.bin", mode: 0x81ed, content: uclRaw},
		}},
		{name: "etc", mode: 0x41ed, kids: []*node{
			{empty: true},
			confNode,
			{name: "link", mode: 0xa1ff, content: []byte("../bin/tool")},
			{name: "empty", mode: 0x81a4},
			supNode,
			{name: "emptydir", mode: 0x41ed},
		}},
		{name: "fifo", mode: 0x11b6},
	}}
	b.setRoot(b.build(root))

	// Supersede the second data extent of sup.txt.
	first := firstOf(b, supNode.ptr)
	second := b.head(first).next
	repl := pseudo(b.head(second).size, 3)
	np := b.add(ExtFile, repl)
	b.head(np).next = b.head(second).next
	b.head(second).supr = np
	supNew := append(append(append([]byte{}, supOld[:700]...), repl...), supOld[1400:]...)

	// Rename conf.txt by superseding its dirent.
	confFirst := firstOf(b, confNode.ptr)
	nd := b.add(ExtDir, b.dirent("conf2.txt", 0x81a4, confFirst))
	b.head(confNode.ptr).supr = nd

	f := &fixture{b: b, sup: [2]ExtPtr{second, np}}
	f.img = b.bytes()
	f.want = map[string][]byte{
		"bin/tool": tool, "bin/lzo.bin": lzoPlain, "bin/ucl.bin": uclPlain,
		"etc/conf2.txt": conf, "etc/link": []byte("../bin/tool"), "etc/empty": {},
		"etc/sup.txt": supNew, "fifo": {},
	}
	f.raw = map[string][]byte{"bin/lzo.bin": lzoRaw, "bin/ucl.bin": uclRaw}
	f.kind = map[string]Kind{
		"bin": KindDir, "etc": KindDir, "etc/emptydir": KindDir, "etc/link": KindSymlink,
		"fifo": KindFifo,
	}
	return f
}

func TestParseSynthetic(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, align := range []uint{2, 6} {
			t.Run(e.String()+"/"+string(rune('0'+align)), func(t *testing.T) {
				f := buildFixture(t, e, align)
				data := append(append([]byte{}, f.img...), bytes.Repeat([]byte{0xff}, 100)...)
				if !Detect(data) {
					t.Fatal("Detect false")
				}
				img, err := Parse(data)
				if err != nil {
					t.Fatal(err)
				}
				checkFixture(t, f, img)
				if img.Trailing != 100 || img.Endian != e || img.AlignPow2 != align || img.UnitSize != 4096 {
					t.Errorf("geometry: %+v", img)
				}
			})
		}
	}
}

func checkFixture(t *testing.T, f *fixture, img *Image) {
	t.Helper()
	if img.Mountpoint != "/mnt/test" || img.Root.Kind != KindDir {
		t.Errorf("root %q %v", img.Mountpoint, img.Root.Kind)
	}
	if len(img.Omitted) != 0 {
		t.Errorf("omitted: %+v", img.Omitted)
	}
	wantOrder := []string{"bin", "bin/tool", "bin/lzo.bin", "bin/ucl.bin", "etc", "etc/conf2.txt",
		"etc/link", "etc/empty", "etc/sup.txt", "etc/emptydir", "fifo"}
	var got []string
	for i, e := range img.Entries {
		got = append(got, e.Path)
		if e.Parent >= i || (e.Parent >= 0 && !strings.HasPrefix(e.Path, img.Entries[e.Parent].Path+"/")) {
			t.Errorf("%s: bad parent %d", e.Path, e.Parent)
		}
	}
	if strings.Join(got, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("entries:\n got %v\nwant %v", got, wantOrder)
	}
	for i := range img.Entries {
		e := &img.Entries[i]
		if k, ok := f.kind[e.Path]; ok && e.Kind != k {
			t.Errorf("%s kind %v want %v", e.Path, e.Kind, k)
		}
		if e.UID != 1000 || e.GID != 100 || e.Mtime != 1700000000 || e.Ctime != 1600000000 {
			t.Errorf("%s stat %+v", e.Path, e)
		}
		want, ok := f.want[e.Path]
		if !ok {
			if _, err := img.ReadFile(e); e.Kind == KindDir && !errors.Is(err, ErrNotFile) {
				t.Errorf("%s: dir read err %v", e.Path, err)
			}
			continue
		}
		c, err := img.ReadFile(e)
		if err != nil || !bytes.Equal(c, want) {
			t.Errorf("%s: content mismatch (%d vs %d) err %v", e.Path, len(c), len(want), err)
		}
		if e.UncompressedSize != len(want) {
			t.Errorf("%s: UncompressedSize %d", e.Path, e.UncompressedSize)
		}
		raw, err := img.ReadFileRaw(e)
		if err != nil || len(raw) != e.Size {
			t.Errorf("%s: raw size %d/%d err %v", e.Path, len(raw), e.Size, err)
		}
		if r, ok := f.raw[e.Path]; ok {
			if !e.Compressed || !bytes.Equal(raw, r) {
				t.Errorf("%s: raw mismatch, compressed=%v", e.Path, e.Compressed)
			}
		} else if e.Compressed {
			t.Errorf("%s: unexpectedly compressed", e.Path)
		}
	}
	if l := img.Entries[6]; l.Target != "../bin/tool" {
		t.Errorf("symlink target %q", l.Target)
	}
	if tool := img.Entries[1]; len(tool.Extents) < 8 {
		t.Errorf("tool has %d extents", len(tool.Extents))
	} else {
		units := map[uint16]bool{}
		for _, x := range tool.Extents {
			units[x.Ptr.Logical] = true
		}
		if len(units) < 2 {
			t.Errorf("tool not spread over units")
		}
	}
	if sup := img.Entries[8]; sup.Extents[1].Ptr != f.sup[1] {
		t.Errorf("sup extent %v want %v", sup.Extents[1].Ptr, f.sup[1])
	}
	s := img.Stats()
	if s.SpareUnits != 1 || s.ErasedUnits != 1 || s.DataUnits != 9 || s.Units != 11 {
		t.Errorf("unit stats %+v", s)
	}
	if s.DeletedExtents != 2 || s.SupersededExtents != 2 || s.OrphanExtents != 0 || s.BadExtents != 0 {
		t.Errorf("extent stats %+v", s)
	}
	if s.Dirs != 3 || s.Files != 6 || s.Symlinks != 1 || s.Others != 1 || s.Compressed != 2 {
		t.Errorf("entry stats %+v", s)
	}
	if s.FreeBytes <= 0 || s.ReclaimableBytes <= 0 || s.UsedBytes <= 0 || s.ErasedBytes != 4096 {
		t.Errorf("byte stats %+v", s)
	}
	if img.Boot.Location != (ExtPtr{1, 2}) || img.Boot.UnitTotal != 11 {
		t.Errorf("boot %+v", img.Boot)
	}
}

func TestDetect(t *testing.T) {
	if Detect(nil) || Detect([]byte("hello world, not a flash image")) {
		t.Fatal("false positive")
	}
	f := buildFixture(t, LittleEndian, 2)
	if !Detect(f.img[:4096]) {
		t.Fatal("first unit not detected")
	}
}

func TestParseErrors(t *testing.T) {
	f := buildFixture(t, LittleEndian, 2)
	if _, err := Parse([]byte("junk")); !errors.Is(err, ErrNotEFS) {
		t.Errorf("junk: %v", err)
	}
	if _, err := Parse(f.img[:4000]); !errors.Is(err, ErrTruncated) {
		t.Errorf("short: %v", err)
	}
	bad := bytes.ReplaceAll(append([]byte{}, f.img...), []byte(Signature), []byte("QSSL_XXX"))
	if _, err := Parse(bad); !errors.Is(err, ErrNoBoot) {
		t.Errorf("no sig: %v", err)
	}
	// Root lives in logical unit 3.
	if _, err := Parse(f.img[:2*4096]); !errors.Is(err, ErrBadPointer) {
		t.Errorf("truncated: %v", err)
	}
}

// mutate rebuilds the fixture after edit.
func mutate(t *testing.T, edit func(b *builder, root ExtPtr)) []byte {
	f := buildFixture(t, LittleEndian, 2)
	edit(f.b, f.b.rootPtr)
	return f.b.bytes()
}

func firstOf(b *builder, p ExtPtr) ExtPtr {
	o := b.o()
	t := b.text(p)
	return ExtPtr{o.Uint16(t[4:]), o.Uint16(t[6:])}
}

func TestLoops(t *testing.T) {
	// Sibling chain pointing back to its start.
	data := mutate(t, func(b *builder, root ExtPtr) {
		bin := firstOf(b, root)
		tool := firstOf(b, bin)
		p := tool
		for !b.head(p).next.IsNull() {
			p = b.head(p).next
		}
		b.head(p).next = tool
	})
	if _, err := Parse(data); !errors.Is(err, ErrLoop) {
		t.Errorf("sibling loop: %v", err)
	}
	// Directory containing its own ancestor.
	data = mutate(t, func(b *builder, root ExtPtr) {
		bin := firstOf(b, root)
		emptyDirParent := b.head(bin).next // etc
		p := firstOf(b, emptyDirParent)
		for !b.head(p).next.IsNull() {
			p = b.head(p).next
		}
		b.head(p).next = bin
	})
	if _, err := Parse(data); !errors.Is(err, ErrLoop) {
		t.Errorf("ancestor loop: %v", err)
	}
	// File data chain loop omits the file.
	data = mutate(t, func(b *builder, root ExtPtr) {
		tool := firstOf(b, firstOf(b, root))
		d := firstOf(b, tool)
		b.head(b.head(d).next).next = d
	})
	img, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Omitted) != 1 || !errors.Is(img.Omitted[0].Err, ErrLoop) {
		t.Errorf("data loop: %+v", img.Omitted)
	}
	// Supersede cycle.
	data = mutate(t, func(b *builder, root ExtPtr) {
		tool := firstOf(b, firstOf(b, root))
		d := firstOf(b, tool)
		b.head(d).supr = d
	})
	if img, err := Parse(data); err != nil || len(img.Omitted) != 1 || !errors.Is(img.Omitted[0].Err, ErrLoop) {
		t.Errorf("supersede loop: %v", err)
	}
	// Dangling pointer.
	data = mutate(t, func(b *builder, root ExtPtr) {
		tool := firstOf(b, firstOf(b, root))
		d := firstOf(b, tool)
		b.head(d).next = ExtPtr{200, 1}
	})
	if img, err := Parse(data); err != nil || len(img.Omitted) != 1 || !errors.Is(img.Omitted[0].Err, ErrBadPointer) {
		t.Errorf("dangling: %v", err)
	}
}

func TestLimits(t *testing.T) {
	f := buildFixture(t, LittleEndian, 2)
	if _, err := ParseWithLimits(f.img, Limits{MaxEntries: 3}); !errors.Is(err, ErrLimitsExceeded) {
		t.Errorf("entries: %v", err)
	}
	if _, err := ParseWithLimits(f.img, Limits{MaxDepth: 1}); !errors.Is(err, ErrTooDeep) {
		t.Errorf("depth: %v", err)
	}
	img, err := ParseWithLimits(f.img, Limits{MaxFileSize: 5000})
	if err != nil || len(img.Omitted) != 1 || !errors.Is(img.Omitted[0].Err, ErrFileTooLarge) {
		t.Errorf("file size: %v %+v", err, img)
	}
	img, err = ParseWithLimits(f.img, Limits{MaxDecompressed: 4000})
	if err != nil {
		t.Fatal(err)
	}
	for i := range img.Entries {
		e := &img.Entries[i]
		_, err := img.ReadFile(e)
		if e.Path == "bin/lzo.bin" && !errors.Is(err, ErrFileTooLarge) {
			t.Errorf("decompressed limit: %v", err)
		}
		if e.Path == "bin/ucl.bin" && err != nil {
			t.Errorf("ucl under limit: %v", err)
		}
	}
}

func TestInflateErrors(t *testing.T) {
	good := inflator(textBlob(3000), CompressLZO, 1024, true)
	if out, err := Inflate(good, 1<<20); err != nil || len(out) != 3000 {
		t.Fatalf("good: %v", err)
	}
	if _, err := Inflate(good[:40], 1<<20); !errors.Is(err, ErrBadInflator) {
		t.Errorf("truncated: %v", err)
	}
	c := append([]byte{}, good...)
	c[14] = 9
	if _, err := Inflate(c, 1<<20); !errors.Is(err, ErrUnknownCompress) {
		t.Errorf("type: %v", err)
	}
	c = append([]byte{}, good...)
	for i := 30; i < 60; i++ {
		c[i] ^= 0x5a
	}
	if _, err := Inflate(c, 1<<20); err == nil {
		t.Errorf("corrupt block accepted")
	}
	if _, err := Inflate([]byte("plain"), 10); !errors.Is(err, ErrBadInflator) {
		t.Errorf("plain: %v", err)
	}
}

func TestUnwrittenAndBadExtents(t *testing.T) {
	data := mutate(t, func(b *builder, root ExtPtr) {
		tool := firstOf(b, firstOf(b, root))
		b.head(firstOf(b, tool)).unwritten = true
	})
	img, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Stats(); s.BadExtents != 1 || img.Entries[1].Size != 6000-700 {
		t.Errorf("unwritten: %+v size %d", s, img.Entries[1].Size)
	}
}

func TestMutationNoPanic(t *testing.T) {
	seeds := [][]byte{buildFixture(t, LittleEndian, 2).img, buildFixture(t, BigEndian, 6).img}
	r := rand.New(rand.NewSource(42))
	for i := 0; i < 3000; i++ {
		base := seeds[i%2]
		d := append([]byte{}, base...)
		switch r.Intn(4) {
		case 0:
			d = d[:r.Intn(len(d))]
		case 1:
			// Hit header areas, where pointers live.
			for k := r.Intn(8) + 1; k > 0; k-- {
				u := r.Intn(len(d) / 4096)
				d[u*4096+4096-1-r.Intn(256)] = byte(r.Intn(256))
			}
		default:
			for k := r.Intn(16) + 1; k > 0; k-- {
				d[r.Intn(len(d))] = byte(r.Intn(256))
			}
		}
		exercise(d)
	}
}

func exercise(d []byte) {
	img, err := ParseWithLimits(d, Limits{MaxDecompressed: 1 << 20, MaxFileSize: 1 << 20})
	if err != nil {
		return
	}
	img.Stats()
	for i := range img.Entries {
		img.ReadFile(&img.Entries[i])
	}
}
