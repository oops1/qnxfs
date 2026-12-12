package ifs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"testing"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

const fxRamSize = 0x1000

// mEntry is the expected state of one entry.
type mEntry struct {
	kind    EntryKind
	content []byte
	target  string
}

// model tracks expected entries and untouched file offsets.
type model struct {
	entries map[string]mEntry
	offsets map[string]int
}

func newModel(fx *fxImage, entries []fxEntry) *model {
	m := &model{entries: map[string]mEntry{}, offsets: map[string]int{}}
	byPath := map[string][]byte{}
	for _, en := range entries {
		byPath[en.path] = en.content
	}
	for _, en := range entries {
		c := en.content
		if en.share != "" {
			c = byPath[en.share]
		}
		m.entries[en.path] = mEntry{kind: en.kind, content: c, target: en.target}
		if en.kind == KindFile {
			m.offsets[en.path] = fx.offsets[en.path]
		}
	}
	return m
}

func (m *model) children(p string) []string {
	var out []string
	for q := range m.entries {
		if isChild(p, q) {
			out = append(out, q)
		}
	}
	return out
}

func (m *model) drop(p string) {
	delete(m.entries, p)
	delete(m.offsets, p)
}

func (m *model) paths() []string {
	var out []string
	for p := range m.entries {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// checkImage compares a parsed image with the model.
func checkImage(t *testing.T, img *Image, m *model) {
	t.Helper()
	if len(img.Entries) != len(m.entries) {
		t.Fatalf("%d entries, model has %d", len(img.Entries), len(m.entries))
	}
	for i := range img.Entries {
		e := &img.Entries[i]
		want, ok := m.entries[e.Path]
		if !ok || want.kind != e.Kind {
			t.Fatalf("unexpected entry %q kind %v", e.Path, e.Kind)
		}
		switch e.Kind {
		case KindFile:
			got, ok := img.FileBytes(e)
			if !ok || !bytes.Equal(got, want.content) {
				t.Fatalf("%s: content mismatch (%d vs %d bytes)", e.Path, len(got), len(want.content))
			}
			if off, ok := m.offsets[e.Path]; ok && off != e.Offset {
				t.Fatalf("%s: untouched file moved %#x -> %#x", e.Path, off, e.Offset)
			}
		case KindSymlink:
			if e.Target != want.target {
				t.Fatalf("%s: target %q", e.Path, e.Target)
			}
		}
	}
}

// checkOutput re-parses Bytes and verifies container invariants.
func checkOutput(t *testing.T, fx *fxImage, ed *Editor, m *model, origImageSize int) []byte {
	t.Helper()
	checkImage(t, ed.Image(), m)
	out, err := ed.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	img := fx.parse(t, out)
	checkImage(t, img, m)
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Fatalf("image checksum %+v ok=%v", c, ok)
	}
	o := fx.opts
	core := bytes.TrimLeft(o.suffix, "\xff")
	if !bytes.HasPrefix(out, o.prefix) || !bytes.HasSuffix(out, core) {
		t.Fatal("container prefix/suffix changed")
	}
	if !o.bare && len(o.suffix) > 0 {
		if len(out) != len(fx.data) {
			t.Fatalf("container length %d, want %d", len(out), len(fx.data))
		}
		end := len(o.prefix) + int(fx.startupU32(out, 36))
		if gap := out[end : len(out)-len(core)]; len(bytes.Trim(gap, "\xff")) != 0 {
			t.Fatal("padding after image is not filler")
		}
	}
	reg := regionOf(img)
	pre := o.pre
	if o.bare {
		pre = append(bytes.Clone(o.prefix), o.pre...)
	}
	hdr := len(pre)
	if !bytes.HasPrefix(reg, pre) || !matchesSignature(reg, hdr) {
		t.Fatal("region prefix changed")
	}
	postAt := hdr + img.Header.ImageSize
	if !bytes.Equal(reg[postAt:min(len(reg), postAt+len(o.post))], o.post) {
		t.Fatal("region suffix changed")
	}
	if o.bare {
		return out
	}
	sc, ok := img.StartupChecksum()
	if o.validStartup && (!ok || !sc.Valid()) {
		t.Fatalf("startup checksum %+v", sc)
	}
	if !o.validStartup && sc.Stored != 0 {
		t.Fatalf("invalid startup trailer was rewritten: %#x", sc.Stored)
	}
	delta := img.Header.ImageSize - origImageSize
	wantFS := uint32(len(o.pre) + img.Header.ImageSize + len(o.post))
	if o.zeroImagefs {
		wantFS = 0
	}
	if got := fx.startupU32(out, 44); got != wantFS {
		t.Fatalf("imagefs_size %d, want %d", got, wantFS)
	}
	if got := fx.startupU32(out, 36); len(o.suffix) == 0 && int(got) != len(out)-len(o.prefix) {
		t.Fatalf("stored_size %d, want %d", got, len(out)-len(o.prefix))
	}
	if got := fx.startupU32(out, 28); int(got) != fxRamSize+max(delta, 0) {
		t.Fatalf("ram_size %#x, delta %d", got, delta)
	}
	if !bytes.Equal(out[len(o.prefix)+100:len(o.prefix)+108], []byte("STARTUP!")) {
		t.Fatal("startup program changed")
	}
	return out
}

type editCase struct {
	name string
	fx   *fxImage
	ent  []fxEntry
}

// matrix builds the standard tree in every variant and byte order.
func matrix(extra func(*fxOpts)) []editCase {
	var out []editCase
	for _, e := range encs {
		for _, v := range variants() {
			o := v.opts
			o.bootPath = "bin/sh"
			if extra != nil {
				extra(&o)
			}
			ent := standardEntries()
			out = append(out, editCase{encName(e) + "/" + v.name, buildFx(e, ent, o), ent})
		}
	}
	return out
}

func forMatrix(t *testing.T, fn func(t *testing.T, c editCase, ed *Editor, m *model, size0 int)) {
	for _, c := range matrix(nil) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			fn(t, c, ed, newModel(c.fx, c.ent), ed.Image().Header.ImageSize)
		})
	}
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func extentZero(img *Image, off, size int) bool {
	b := img.Filesystem[img.HeaderOffset+off : img.HeaderOffset+off+size]
	return bytes.Count(b, []byte{0}) == size
}

func TestEditorUnmodifiedIdentity(t *testing.T) {
	for _, c := range matrix(func(o *fxOpts) {
		o.prefix, o.suffix = []byte("PPPPPPP"), []byte("SUFFIX-BYTES")
		o.pre, o.post = []byte("PRE-REGION-1"), []byte("POST-REGION")
		if o.comp == tcNone && !o.bare {
			o.tail = []byte("TAIL")
		}
	}) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			out, err := ed.Bytes()
			mustNil(t, err)
			if ed.Dirty() || !bytes.Equal(out, c.fx.data) {
				t.Fatal("unmodified Bytes differ from input")
			}
		})
	}
}

func TestEditorDeleteKinds(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		big, _ := ed.Lookup("bin/big")
		bigOff, bigSize := big.Offset, big.Size
		for _, p := range []string{"bin/big", "/bin/link", "dev/console", "dev/blk", "dev/fifo", "etc"} {
			mustNil(t, ed.Delete(p))
			m.drop(cleanPath(p))
		}
		if !ed.Dirty() {
			t.Fatal("not dirty")
		}
		if !extentZero(ed.Image(), bigOff, bigSize) {
			t.Fatal("deleted extent not zeroed")
		}
		wantIs(t, ed.Delete("opt"), ErrDirNotEmpty)
		wantIs(t, ed.Delete("bin/big"), ErrNotFound)
		if ed.Delete("") == nil || ed.Delete("/") == nil {
			t.Fatal("root deletion allowed")
		}
		n, err := ed.DeleteTree("opt")
		mustNil(t, err)
		if n != 5 {
			t.Fatalf("DeleteTree removed %d", n)
		}
		for _, p := range []string{"opt", "opt/a", "opt/sub", "opt/sub/b", "opt/sub/l"} {
			m.drop(p)
		}
		if _, ok := ed.Lookup("optional"); !ok {
			t.Fatal("sibling with common prefix removed")
		}
		mustNil(t, ed.Delete("dev"))
		m.drop("dev")
		out := checkOutput(t, c.fx, ed, m, size0)
		img := c.fx.parse(t, out)
		if img.Header.ImageSize != size0 {
			t.Fatal("delete changed ImageSize")
		}
		if img.Header.HdrDirSize != ed.Image().Header.HdrDirSize || img.Header.DirOffset != c.fx.parse(t, c.fx.data).Header.DirOffset {
			t.Fatal("dir area moved")
		}
	})
}

func TestEditorDeleteSharedKeepsData(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		mustNil(t, ed.Delete("bin/shared"))
		m.drop("bin/shared")
		checkOutput(t, c.fx, ed, m, size0)
		mustNil(t, ed.Delete("bin/small"))
		m.drop("bin/small")
		small := c.fx.offsets["bin/small"]
		if !extentZero(ed.Image(), small, 101) {
			t.Fatal("last sharer deleted but extent kept")
		}
		checkOutput(t, c.fx, ed, m, size0)
	})
}

func TestEditorDirentOffsetsRefresh(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		before, _ := ed.Lookup("data/last")
		at := before.DirentOffset
		link, _ := ed.Lookup("bin/link")
		shrink := link.DirentSize
		mustNil(t, ed.Delete("bin/link"))
		after, _ := ed.Lookup("data/last")
		if after.DirentOffset != at-shrink {
			t.Fatalf("dirent offset %#x, want %#x", after.DirentOffset, at-shrink)
		}
	})
}

func TestEditorReplaceCases(t *testing.T) {
	r := newXorshift(5)
	type step struct {
		path    string
		n       int
		inPlace bool
		align   int
		grow    bool // ImageSize grows
		prep    string
	}
	steps := []step{
		{path: "bin/big", n: 100, inPlace: true},
		{path: "bin/big", n: 5000, inPlace: true},
		{path: "optional", n: 16, inPlace: true},
		{path: "optional", n: 17, inPlace: false, align: 4, grow: true},
		{path: "bin/big", n: 6000, inPlace: false, align: 4, grow: true},
		{path: "bin/sh", n: 5000, inPlace: false, align: 4096, grow: true},
		{path: "bin/sh", n: 6000, inPlace: true, prep: "bin/big"},
		{path: "data/last", n: 5000, inPlace: true, grow: true},
		{path: "data/last", n: 10, inPlace: true},
		{path: "bin/big", n: 0, inPlace: true},
		{path: "bin/empty", n: 0, inPlace: true},
		{path: "bin/empty", n: 10, inPlace: false, align: 4, grow: true},
		{path: "bin/small", n: 50, inPlace: false, align: 4, grow: true},
		{path: "bin/small", n: 0, inPlace: true, prep: "bin/shared"},
	}
	for _, s := range steps {
		t.Run(fmt.Sprintf("%s-%d", s.path, s.n), func(t *testing.T) {
			forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
				ed.AllowBootEdits(true)
				if s.prep != "" {
					mustNil(t, ed.Delete(s.prep))
					m.drop(s.prep)
				}
				old, _ := ed.Lookup(s.path)
				oldOff, oldSize := old.Offset, old.Size
				oldImage := ed.Image().Header.ImageSize
				content := fxRand(r, s.n)
				info, err := ed.Replace(s.path, content)
				mustNil(t, err)
				m.entries[s.path] = mEntry{kind: KindFile, content: content}
				delete(m.offsets, s.path)
				if info.InPlace != s.inPlace || info.OldOffset != oldOff || info.OldSize != oldSize || info.NewSize != s.n {
					t.Fatalf("info %+v", info)
				}
				if info.BootFile != (s.path == "bin/sh") {
					t.Fatalf("BootFile %v", info.BootFile)
				}
				img := ed.Image()
				if s.inPlace && info.NewOffset != oldOff {
					t.Fatal("in-place moved")
				}
				if !s.inPlace {
					if info.NewOffset != (oldImage-4+s.align-1)/s.align*s.align {
						t.Fatalf("append offset %#x (image %#x)", info.NewOffset, oldImage)
					}
					if s.path != "bin/small" && oldSize > 0 && !extentZero(img, oldOff, oldSize) {
						t.Fatal("old extent not zeroed")
					}
				} else if s.n < oldSize && !extentZero(img, oldOff+s.n, oldSize-s.n) {
					t.Fatal("slack not zeroed")
				}
				if grew := img.Header.ImageSize > oldImage; grew != s.grow {
					t.Fatalf("ImageSize %d -> %d", oldImage, img.Header.ImageSize)
				}
				if s.grow && img.Header.ImageSize != align4(info.NewOffset+s.n)+4 {
					t.Fatalf("ImageSize %d", img.Header.ImageSize)
				}
				got, err := ed.ReadFile(s.path)
				mustNil(t, err)
				if !bytes.Equal(got, content) {
					t.Fatal("ReadFile mismatch")
				}
				checkOutput(t, c.fx, ed, m, size0)
			})
		})
	}
}

func TestEditorErrors(t *testing.T) {
	forMatrix(t, func(t *testing.T, c editCase, ed *Editor, m *model, size0 int) {
		_, err := ed.Replace("nope", nil)
		wantIs(t, err, ErrNotFound)
		_, err = ed.ReadFile("nope")
		wantIs(t, err, ErrNotFound)
		_, err = ed.DeleteTree("nope")
		wantIs(t, err, ErrNotFound)
		for _, p := range []string{"bin", "bin/link", "dev/console", ""} {
			_, err = ed.Replace(p, []byte("x"))
			wantIs(t, err, ErrNotFile)
			_, err = ed.ReadFile(p)
			wantIs(t, err, ErrNotFile)
		}
		if ed.Dirty() {
			t.Fatal("failed operations made editor dirty")
		}
		if e, ok := ed.Lookup("/bin/sh"); !ok || e.Path != "bin/sh" {
			t.Fatal("leading slash lookup")
		}
	})
}

func TestEditorInputUntouched(t *testing.T) {
	for _, c := range matrix(nil) {
		t.Run(c.name, func(t *testing.T) {
			data := bytes.Clone(c.fx.data)
			img := c.fx.parse(t, data)
			fsCopy := bytes.Clone(img.Filesystem)
			ed, err := NewEditor(img)
			mustNil(t, err)
			mustNil(t, ed.Delete("bin/big"))
			_, err = ed.Replace("data/last", make([]byte, 9000))
			mustNil(t, err)
			_, err = ed.Bytes()
			mustNil(t, err)
			if !bytes.Equal(data, c.fx.data) || !bytes.Equal(img.Filesystem, fsCopy) || len(img.Entries) != len(c.ent) {
				t.Fatal("input modified")
			}
		})
	}
}

func TestEditorContainerBytesPreserved(t *testing.T) {
	for _, c := range matrix(func(o *fxOpts) {
		o.prefix, o.suffix = []byte("PPPPPPP"), padded(64<<10, "SUFFIX-BYTES")
		o.pre, o.post = []byte("PRE-REGION-1"), []byte("POST-REGION")
		o.dirSlack = 64
	}) {
		t.Run(c.name, func(t *testing.T) {
			ed := c.fx.editor(t)
			m := newModel(c.fx, c.ent)
			size0 := ed.Image().Header.ImageSize
			mustNil(t, ed.Delete("bin/link"))
			m.drop("bin/link")
			content := bytes.Repeat([]byte("z"), 20000)
			_, err := ed.Replace("bin/small", content)
			mustNil(t, err)
			m.entries["bin/small"] = mEntry{kind: KindFile, content: content}
			delete(m.offsets, "bin/small")
			checkOutput(t, c.fx, ed, m, size0)
		})
	}
}

func TestEditorStartupVariants(t *testing.T) {
	for _, e := range encs {
		for _, comp := range compressions() {
			for _, o := range []fxOpts{
				{comp: comp, validStartup: false},
				{comp: comp, validStartup: true, zeroImagefs: true},
			} {
				t.Run(fmt.Sprintf("%s/%d/%v/%v", encName(e), comp, o.validStartup, o.zeroImagefs), func(t *testing.T) {
					ent := standardEntries()
					fx := buildFx(e, ent, o)
					ed := fx.editor(t)
					m := newModel(fx, ent)
					size0 := ed.Image().Header.ImageSize
					content := make([]byte, 7000)
					_, err := ed.Replace("bin/big", content)
					mustNil(t, err)
					m.entries["bin/big"] = mEntry{kind: KindFile, content: content}
					delete(m.offsets, "bin/big")
					checkOutput(t, fx, ed, m, size0)
				})
			}
		}
	}
}

func TestEditorUncompressedTail(t *testing.T) {
	for _, e := range encs {
		ent := standardEntries()
		fx := buildFx(e, ent, fxOpts{comp: tcNone, validStartup: true, tail: []byte("TAIL-BYTES!!")})
		ed := fx.editor(t)
		m := newModel(fx, ent)
		size0 := ed.Image().Header.ImageSize
		_, err := ed.Replace("data/last", make([]byte, 3000))
		mustNil(t, err)
		m.entries["data/last"] = mEntry{kind: KindFile, content: make([]byte, 3000)}
		delete(m.offsets, "data/last")
		out := checkOutput(t, fx, ed, m, size0)
		if !bytes.HasSuffix(out, []byte("TAIL-BYTES!!")) {
			t.Fatal("tail lost")
		}
	}
}

// chainBlocks walks an LZO/UCL chunk chain.
func chainBlocks(t *testing.T, region []byte, k Compress) (blocks int, maxIn int) {
	t.Helper()
	pos := 0
	for {
		n := int(binary.BigEndian.Uint16(region[pos:]))
		pos += 2
		if n == 0 {
			return
		}
		var dec []byte
		var err error
		if k == CompressLzo {
			dec, err = lzo.Decompress(region[pos:pos+n], BlockMaxOutput)
		} else {
			dec, err = ucl.DecompressNRV2B(region[pos:pos+n], BlockMaxOutput)
		}
		if err != nil || len(dec) > BlockMaxOutput {
			t.Fatalf("block %d: %v (%d bytes)", blocks, err, len(dec))
		}
		blocks++
		maxIn = max(maxIn, n)
		pos += n
	}
}

func TestEditorLargeContentChunking(t *testing.T) {
	r := newXorshift(99)
	big := fxRand(r, 3<<20)
	noise := r.bytes(300 << 10)
	for _, e := range encs {
		for _, comp := range compressions() {
			t.Run(fmt.Sprintf("%s/%d", encName(e), comp), func(t *testing.T) {
				ent := []fxEntry{
					{path: "", kind: KindDir},
					{path: "big", kind: KindFile, content: big},
					{path: "x", kind: KindFile, content: []byte("x"), align: 4096},
				}
				fx := buildFx(e, ent, fxOpts{comp: comp, validStartup: true})
				ed := fx.editor(t)
				m := newModel(fx, ent)
				size0 := ed.Image().Header.ImageSize
				_, err := ed.Replace("x", noise)
				mustNil(t, err)
				m.entries["x"] = mEntry{kind: KindFile, content: noise}
				delete(m.offsets, "x")
				out := checkOutput(t, fx, ed, m, size0)
				if comp == tcLzo || comp == tcUcl {
					k := map[testCompress]Compress{tcLzo: CompressLzo, tcUcl: CompressUcl}[comp]
					n, maxIn := chainBlocks(t, out[260:], k)
					if n < 50 || maxIn > 0xFFFF {
						t.Fatalf("%d blocks, max %d", n, maxIn)
					}
				}
			})
		}
	}
}

func TestChunkChainHalvesIncompressible(t *testing.T) {
	requireCodec(t, tcLzo)
	data := newXorshift(3).bytes(4 * BlockMaxOutput)
	out, err := compressRegion(data, CompressLzo, false)
	mustNil(t, err)
	n, _ := chainBlocks(t, out, CompressLzo)
	if n <= 4 {
		t.Fatalf("%d blocks: no halving", n)
	}
	dec, err := DecompressRegion(out, CompressLzo, Limits{})
	if err != nil || !bytes.Equal(dec, data) {
		t.Fatal("round trip")
	}
}

func TestEditorRandomOperations(t *testing.T) {
	for _, c := range matrix(func(o *fxOpts) {
		o.prefix, o.suffix = []byte("PFX"), padded(1<<20, "SFX")
		o.pre, o.post = []byte("PRE!"), []byte("POST")
	}) {
		t.Run(c.name, func(t *testing.T) {
			r := newXorshift(uint64(len(c.name))*7919 + 1)
			for round := 0; round < 3; round++ {
				randomRun(t, c, r)
			}
		})
	}
}

func randomRun(t *testing.T, c editCase, r *xorshift) {
	ed := c.fx.editor(t)
	ed.AllowBootEdits(true) // mechanics; bin/sh is the boot file
	m := newModel(c.fx, c.ent)
	size0 := ed.Image().Header.ImageSize
	for step := 1; step <= 40; step++ {
		paths := m.paths()
		p := paths[r.below(len(paths))]
		want := m.entries[p]
		switch op := r.below(6); {
		case p == "":
			if ed.Delete(p) == nil {
				t.Fatal("deleted root")
			}
		case op == 0:
			err := ed.Delete(p)
			if want.kind == KindDir && len(m.children(p)) > 0 {
				wantIs(t, err, ErrDirNotEmpty)
				break
			}
			mustNil(t, err)
			m.drop(p)
		case op == 1:
			kids := m.children(p)
			if want.kind != KindDir {
				kids = nil
			}
			n, err := ed.DeleteTree(p)
			mustNil(t, err)
			if n != len(kids)+1 {
				t.Fatalf("DeleteTree %q removed %d, want %d", p, n, len(kids)+1)
			}
			for _, k := range kids {
				m.drop(k)
			}
			m.drop(p)
		default:
			var n int
			switch r.below(5) {
			case 0:
				n = 0
			case 1:
				n = r.below(len(want.content) + 1)
			case 2:
				n = len(want.content)
			case 3:
				n = len(want.content) + 1 + r.below(16)
			default:
				n = r.below(20000)
			}
			content := fxRand(r, n)
			info, err := ed.Replace(p, content)
			if want.kind != KindFile {
				wantIs(t, err, ErrNotFile)
				break
			}
			mustNil(t, err)
			if info.InPlace && info.NewOffset != info.OldOffset {
				t.Fatal("in-place moved")
			}
			m.entries[p] = mEntry{kind: KindFile, content: content}
			delete(m.offsets, p)
		}
		checkImage(t, ed.Image(), m)
		if step%5 == 0 {
			out := checkOutput(t, c.fx, ed, m, size0)
			if r.below(2) == 0 {
				next, err := NewEditor(c.fx.parse(t, out))
				mustNil(t, err)
				ed = next
				ed.AllowBootEdits(true)
			}
		}
	}
	checkOutput(t, c.fx, ed, m, size0)
}

func TestOpenEditor(t *testing.T) {
	data := buildImage(eLE, tcNone)
	ed, err := OpenEditor(data)
	mustNil(t, err)
	got, err := ed.ReadFile("bin/sh")
	if err != nil || !bytes.Equal(got, shellBytes) {
		t.Fatal("ReadFile")
	}
	if _, err := OpenEditor([]byte("garbage")); err == nil {
		t.Fatal("garbage accepted")
	}
	if _, err := NewEditor(nil); err == nil {
		t.Fatal("nil accepted")
	}
	mustNil(t, ed.Delete("dev/sock"))
	out, err := ed.Bytes()
	mustNil(t, err)
	if errors.Is(err, ErrTooLarge) || len(mustParse(t, out).Entries) != 9 {
		t.Fatal("delete on legacy fixture")
	}
}
