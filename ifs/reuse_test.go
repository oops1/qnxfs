package ifs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// padded returns n 0xFF bytes followed by s.
func padded(n int, s string) []byte {
	return append(bytes.Repeat([]byte{0xFF}, n), s...)
}

// litLZO hand-rolls a literal-only LZO1X block (len >= 19).
func litLZO(b []byte) []byte {
	rem := len(b) - 18
	out := []byte{0}
	for ; rem > 255; rem -= 255 {
		out = append(out, 0)
	}
	out = append(out, byte(rem))
	out = append(out, b...)
	return append(out, 0x11, 0, 0)
}

// litUCL hand-rolls a literal-only NRV2B block.
func litUCL(b []byte) []byte {
	var out []byte
	flag, used := 0, 8
	bit := func(v int) {
		if used == 8 {
			flag, used = len(out), 0
			out = append(out, 0)
		}
		out[flag] |= byte(v&1) << (7 - used)
		used++
	}
	for _, c := range b {
		bit(1)
		out = append(out, c)
	}
	bit(0)
	const x = 0x01000002
	for i := 23; i >= 0; i-- {
		bit(x >> i)
		if i == 0 {
			bit(1)
		} else {
			bit(0)
		}
	}
	return append(out, 0xff)
}

// vendorFrame chunks region with irregular sizes and literal blocks.
func vendorFrame(c Compress) func([]byte) []byte {
	sizes := []int{0x8000, 0x8000, 12345, 0x10000, 777, 0x8000, 40000}
	return func(region []byte) []byte {
		var out []byte
		for i, pos := 0, 0; pos < len(region); i++ {
			n := min(sizes[i%len(sizes)], len(region)-pos)
			var block []byte
		retry:
			chunk := region[pos : pos+n]
			switch {
			case c == CompressLzo && i%3 == 1 && n >= 19 && n < 0xF000:
				block = litLZO(chunk)
			case c == CompressUcl && i%3 == 1 && n < 0xE000:
				block = litUCL(chunk)
			case c == CompressLzo:
				block = lzo.Compress(chunk)
			default:
				block = ucl.CompressNRV2B(chunk)
			}
			if len(block) > 0xFFFF {
				n /= 2
				goto retry
			}
			out = binary.BigEndian.AppendUint16(out, uint16(len(block)))
			out = append(out, block...)
			pos += n
		}
		return append(out, 0, 0)
	}
}

func testCompressOf(c Compress) testCompress {
	if c == CompressLzo {
		return tcLzo
	}
	return tcUcl
}

// bigEntries is a multi-megabyte tree for reuse tests.
func bigEntries() []fxEntry {
	r := newXorshift(1234)
	return []fxEntry{
		{path: "", kind: KindDir},
		{path: "a", kind: KindFile, content: fxRand(r, 900_000)},
		{path: "b", kind: KindFile, content: fxRand(r, 700_000), align: 4096},
		{path: "noise", kind: KindFile, content: r.bytes(300_000)},
		{path: "c", kind: KindFile, content: fxRand(r, 1_100_000)},
		{path: "last", kind: KindFile, content: fxRand(r, 50_000)},
	}
}

// storedChain returns the chunk chain and decoded region of a container.
func storedChain(t *testing.T, data []byte, at int) ([]byte, []byte) {
	t.Helper()
	img, err := ParseAt(data, at)
	mustNil(t, err)
	stored := data[at+img.Startup.StartupSize : at+img.Startup.StoredSize]
	region, err := DecompressRegion(stored, img.Startup.Compress, Limits{})
	mustNil(t, err)
	return stored, region
}

// checkReuse verifies every unchanged original chunk is copied verbatim.
func checkReuse(t *testing.T, c Compress, orig, out []byte, at int) (reused, total int) {
	t.Helper()
	oStored, oRegion := storedChain(t, orig, at)
	nStored, nRegion := storedChain(t, out, at)
	oTab := chunkTable(oStored, oRegion, c)
	nTab := chunkTable(nStored, nRegion, c)
	if oTab == nil || nTab == nil {
		t.Fatal("chunk table unavailable")
	}
	byStart := map[int]origChunk{}
	for _, ch := range nTab {
		byStart[ch.start] = ch
	}
	for _, ch := range oTab {
		if ch.end > len(nRegion) || !bytes.Equal(oRegion[ch.start:ch.end], nRegion[ch.start:ch.end]) {
			continue
		}
		got, ok := byStart[ch.start]
		if !ok || got.end != ch.end || !bytes.Equal(got.block, ch.block) {
			t.Fatalf("unchanged chunk at %#x was recompressed", ch.start)
		}
		reused++
	}
	return reused, len(oTab)
}

type reuseCase struct {
	name  string
	edit  func(t *testing.T, ed *Editor, m *model)
	dirty int // max original chunks expected to change
}

func reuseCases() []reuseCase {
	return []reuseCase{
		{"inplace", func(t *testing.T, ed *Editor, m *model) {
			c := bytes.Clone(m.entries["c"].content)
			copy(c[500_000:], "patched bytes in the middle")
			_, err := ed.Replace("c", c)
			mustNil(t, err)
			m.entries["c"] = mEntry{kind: KindFile, content: c}
		}, 3},
		{"append", func(t *testing.T, ed *Editor, m *model) {
			c := bytes.Repeat([]byte("grown "), 140_000)
			info, err := ed.Replace("b", c)
			mustNil(t, err)
			if info.InPlace {
				t.Fatal("expected append")
			}
			m.entries["b"] = mEntry{kind: KindFile, content: c}
			delete(m.offsets, "b")
		}, 30},
		{"delete", func(t *testing.T, ed *Editor, m *model) {
			mustNil(t, ed.Delete("noise"))
			m.drop("noise")
		}, 14},
		{"shrink-last", func(t *testing.T, ed *Editor, m *model) {
			c := []byte("short")
			_, err := ed.Replace("last", c)
			mustNil(t, err)
			m.entries["last"] = mEntry{kind: KindFile, content: c}
		}, 5},
	}
}

func TestEditorChunkReuse(t *testing.T) {
	for _, c := range []Compress{CompressLzo, CompressUcl} {
		requireCodec(t, testCompressOf(c))
		ent := bigEntries()
		fx := buildFx(eLE, ent, fxOpts{comp: testCompressOf(c), validStartup: true, frame: vendorFrame(c)})
		for _, rc := range reuseCases() {
			t.Run(fmt.Sprintf("%v/%s", c, rc.name), func(t *testing.T) {
				ed := fx.editor(t)
				m := newModel(fx, ent)
				size0 := ed.Image().Header.ImageSize
				oldStored := fx.parse(t, fx.data).Startup.StoredSize
				rc.edit(t, ed, m)
				out := checkOutput(t, fx, ed, m, size0)
				reused, total := checkReuse(t, c, fx.data, out, 0)
				if total < 60 || total-reused > rc.dirty {
					t.Fatalf("reused %d of %d chunks", reused, total)
				}
				if r, n := ed.ReusedChunks(); r != reused || n != total {
					t.Fatalf("ReusedChunks %d/%d, want %d/%d", r, n, reused, total)
				}
				newStored := fx.parse(t, out).Startup.StoredSize
				diff := newStored - oldStored
				if rc.name == "inplace" && (diff > 0x20000 || diff < -0x20000) {
					t.Fatalf("stored size changed by %d", diff)
				}
				again, err := ed.Bytes()
				mustNil(t, err)
				ed2 := fx.editor(t)
				rc.edit(t, ed2, newModel(fx, ent))
				fresh, err := ed2.Bytes()
				mustNil(t, err)
				if !bytes.Equal(again, out) || !bytes.Equal(fresh, out) {
					t.Fatal("output not deterministic")
				}
			})
		}
	}
}

func TestEditorChunkReuseSmallEdit(t *testing.T) {
	for _, c := range []Compress{CompressLzo, CompressUcl} {
		requireCodec(t, testCompressOf(c))
		ent := bigEntries()
		fx := buildFx(eBE, ent, fxOpts{comp: testCompressOf(c), frame: vendorFrame(c)})
		ed := fx.editor(t)
		a := bytes.Clone(ent[1].content)
		a[123_456] ^= 0x55
		_, err := ed.Replace("a", a)
		mustNil(t, err)
		out, err := ed.Bytes()
		mustNil(t, err)
		reused, total := checkReuse(t, c, fx.data, out, 0)
		if total-reused != 2 {
			t.Fatalf("%v: reused %d of %d, want all but 2", c, reused, total)
		}
		got, err := mustEditor(t, out).ReadFile("a")
		if err != nil || !bytes.Equal(got, a) {
			t.Fatal("content")
		}
	}
}

func mustEditor(t *testing.T, data []byte) *Editor {
	t.Helper()
	ed, err := OpenEditor(data)
	mustNil(t, err)
	return ed
}

func TestChunkTableFallback(t *testing.T) {
	requireCodec(t, tcLzo)
	r := newXorshift(9)
	region := fxRand(r, 200_000)
	stored := vendorFrame(CompressLzo)(region)
	if tab := chunkTable(stored, region, CompressLzo); len(tab) == 0 {
		t.Fatal("valid chain rejected")
	}
	other := bytes.Clone(region)
	other[150_000] ^= 1
	bogus := [][]byte{nil, stored[:len(stored)-1], stored[:len(stored)-2], append(bytes.Clone(stored), 0, 0)}
	if tab := chunkTable(stored, other, CompressLzo); tab != nil {
		t.Fatal("mismatching region accepted")
	}
	if tab := chunkTable(stored, region[:len(region)-1], CompressLzo); tab != nil {
		t.Fatal("short region accepted")
	}
	if tab := chunkTable(stored, append(bytes.Clone(region), 1), CompressLzo); tab != nil {
		t.Fatal("long region accepted")
	}
	if tab := chunkTable(stored, region, CompressUcl); tab != nil {
		t.Fatal("wrong codec accepted")
	}
	if tab := chunkTable(stored, region, CompressZlib); tab != nil {
		t.Fatal("zlib table")
	}
	for i, s := range bogus[:3] {
		if tab := chunkTable(s, region, CompressLzo); tab != nil {
			t.Fatalf("bogus chain %d accepted", i)
		}
	}
	// Trailing bytes after the terminator are ignored like the parser.
	if tab := chunkTable(bogus[3], region, CompressLzo); tab == nil {
		t.Fatal("chain with trailing terminator rejected")
	}

	// Without a table the editor recompresses everything.
	ent := bigEntries()[:3]
	fx := buildFx(eLE, ent, fxOpts{comp: tcLzo, frame: vendorFrame(CompressLzo)})
	ed := fx.editor(t)
	if _, n := ed.ReusedChunks(); n == 0 {
		t.Fatal("no table")
	}
	ed.chunks, ed.origRegion = nil, nil
	m := newModel(fx, ent)
	mustNil(t, ed.Delete("b"))
	m.drop("b")
	out := checkOutput(t, fx, ed, m, ed.Image().Header.ImageSize)
	if r, n := ed.ReusedChunks(); r != 0 || n != 0 {
		t.Fatalf("ReusedChunks %d/%d", r, n)
	}
	want, err := compressRegion(ed.region(), CompressLzo, false)
	mustNil(t, err)
	if !bytes.HasSuffix(out, want) {
		t.Fatal("fallback output differs from full recompression")
	}
}

func TestReuseChainBogusTable(t *testing.T) {
	requireCodec(t, tcUcl)
	codec, _ := codecFor(CompressUcl)
	region := fxRand(newXorshift(4), 100_000)
	orig := bytes.Clone(region)
	orig[10] ^= 1
	table := []origChunk{
		{block: []byte{1, 2, 3}, start: 0, end: 5000},      // differs from region
		{block: []byte{4, 5}, start: 90_000, end: 200_000}, // beyond region
	}
	out, reused, err := reuseChain(region, orig, table, codec)
	mustNil(t, err)
	if reused != 0 {
		t.Fatalf("reused %d", reused)
	}
	dec, err := DecompressRegion(out, CompressUcl, Limits{})
	if err != nil || !bytes.Equal(dec, region) {
		t.Fatal("round trip")
	}
}

// buildPadded builds a fixture followed by pad filler and tail.
func buildPadded(comp testCompress, fill byte, pad int, tail []byte) (*fxImage, []fxEntry) {
	ent := standardEntries()
	suffix := append(bytes.Repeat([]byte{fill}, pad), tail...)
	return buildFx(eLE, ent, fxOpts{comp: comp, validStartup: true, suffix: suffix}), ent
}

func TestEditorFixedSuffixGrowth(t *testing.T) {
	// Uncompressed growth is exact: appended 17 bytes plus alignment.
	probe, _ := buildPadded(tcNone, 0xFF, 0, nil)
	ed := probe.editor(t)
	if _, bounded := ed.Slack(); bounded {
		t.Fatal("image at EOF is bounded")
	}
	_, err := ed.Replace("optional", make([]byte, 17))
	mustNil(t, err)
	grown, err := ed.StoredSize()
	mustNil(t, err)
	g := grown - probe.parse(t, probe.data).Startup.StoredSize
	if g <= 0 {
		t.Fatalf("growth %d", g)
	}
	out, err := ed.Bytes()
	mustNil(t, err)
	if len(out) != len(probe.data)+g {
		t.Fatal("EOF image did not grow")
	}

	for _, fill := range []byte{0xFF, 0x00} {
		for _, pad := range []int{g, g + 100, g - 1} {
			t.Run(fmt.Sprintf("%#x/%d", fill, pad-g), func(t *testing.T) {
				fx, _ := buildPadded(tcNone, fill, pad, []byte("NEXT-IMAGE"))
				ed := fx.editor(t)
				if s, b := ed.Slack(); !b || s != pad {
					t.Fatalf("Slack %d %v, want %d", s, b, pad)
				}
				_, err := ed.Replace("optional", make([]byte, 17))
				mustNil(t, err)
				if s, _ := ed.Slack(); s != pad-g {
					t.Fatalf("Slack after edit %d, want %d", s, pad-g)
				}
				out, err := ed.Bytes()
				if pad < g {
					if !errors.Is(err, ErrNoSpace) {
						t.Fatalf("err %v", err)
					}
					return
				}
				mustNil(t, err)
				if len(out) != len(fx.data) || !bytes.HasSuffix(out, []byte("NEXT-IMAGE")) {
					t.Fatal("following data moved")
				}
				img := fx.parse(t, out)
				end := img.Startup.StoredSize
				if gap := out[end : len(out)-10]; len(gap) != pad-g || len(bytes.Trim(gap, string([]byte{fill}))) != 0 {
					t.Fatal("padding")
				}
			})
		}
	}
}

func TestEditorFixedSuffixShrink(t *testing.T) {
	requireCodec(t, tcLzo)
	for _, tc := range []struct {
		fill byte
		pad  int
		want byte
	}{{0xFF, 50, 0xFF}, {0x00, 50, 0x00}, {0xFF, 0, 0xFF}} {
		t.Run(fmt.Sprintf("%#x/%d", tc.fill, tc.pad), func(t *testing.T) {
			r := newXorshift(8)
			ent := []fxEntry{
				{path: "", kind: KindDir},
				{path: "noise", kind: KindFile, content: r.bytes(40_000)},
				{path: "keep", kind: KindFile, content: []byte("keep me")},
			}
			suffix := append(bytes.Repeat([]byte{tc.fill}, tc.pad), "DATA"...)
			fx := buildFx(eLE, ent, fxOpts{comp: tcLzo, suffix: suffix})
			ed := fx.editor(t)
			mustNil(t, ed.Delete("noise"))
			s, bounded := ed.Slack()
			if !bounded || s <= tc.pad+1000 {
				t.Fatalf("Slack %d %v", s, bounded)
			}
			out, err := ed.Bytes()
			mustNil(t, err)
			if len(out) != len(fx.data) || !bytes.HasSuffix(out, []byte("DATA")) {
				t.Fatal("following data moved")
			}
			end := fx.parse(t, out).Startup.StoredSize
			gap := out[end : len(out)-4]
			if len(gap) != s || len(bytes.Trim(gap, string([]byte{tc.want}))) != 0 {
				t.Fatalf("gap %d bytes, Slack %d", len(gap), s)
			}
		})
	}
}

func TestFillRun(t *testing.T) {
	be := startupHeader(eBE, 0x02, 256, 256, 256, 0)
	for _, tc := range []struct {
		in   []byte
		fill byte
		n    int
	}{
		{nil, 0xFF, 0},
		{[]byte("x"), 0xFF, 0},
		{[]byte{0xFF, 0xFF, 1}, 0xFF, 2},
		{[]byte{0, 0, 0}, 0, 3},
		{append([]byte{0, 0, 0}, be...), 0, 3},
		{be, 0xFF, 0},
		{append([]byte{0xFF}, be...), 0xFF, 1},
	} {
		if f, n := fillRun(tc.in); f != tc.fill || n != tc.n {
			t.Fatalf("%x: %#x %d", tc.in[:min(len(tc.in), 8)], f, n)
		}
	}
}

func TestEditorBareSlack(t *testing.T) {
	fx := buildFx(eLE, standardEntries(), fxOpts{bare: true, suffix: padded(100, "S")})
	ed := fx.editor(t)
	if s, b := ed.Slack(); s != 0 || b {
		t.Fatal("bare image bounded")
	}
	n, err := ed.StoredSize()
	if err != nil || n != ed.Image().Header.ImageSize {
		t.Fatal("bare StoredSize")
	}
}

// container joins images at aligned offsets with 0xFF padding.
func container(lead []byte, align int, images ...[]byte) ([]byte, []int) {
	data := bytes.Clone(lead)
	var offs []int
	for i, img := range images {
		if i > 0 {
			for len(data)%align != 0 {
				data = append(data, 0xFF)
			}
		}
		offs = append(offs, len(data))
		data = append(data, img...)
	}
	return data, offs
}

func TestScanImages(t *testing.T) {
	requireCodec(t, tcLzo)
	requireCodec(t, tcUcl)
	inner := buildImage(eLE, tcNone)
	ent := standardEntries()
	ent = append(ent, fxEntry{path: "fake", kind: KindFile, content: inner})
	a := buildFx(eLE, ent, fxOpts{comp: tcNone, validStartup: true}).data
	b := buildFx(eBE, standardEntries(), fxOpts{comp: tcLzo}).data
	c := buildFx(eLE, standardEntries(), fxOpts{comp: tcUcl, validStartup: true}).data
	data, offs := container([]byte("ARMCODE!"), 0x1000, a, b, c)
	locs := ScanImages(data)
	if len(locs) != 3 {
		t.Fatalf("%d images", len(locs))
	}
	for i, l := range locs {
		if l.Offset != offs[i] || l.End != offs[i]+l.Startup.StoredSize {
			t.Fatalf("image %d at %#x-%#x, want %#x", i, l.Offset, l.End, offs[i])
		}
	}
	if locs[2].End != len(data) || locs[1].Startup.Compress != CompressLzo {
		t.Fatal("layout")
	}
	if len(ScanImages(data[:len(data)-1])) != 2 {
		t.Fatal("truncated last image reported")
	}
	if len(ScanImages(buildFx(eLE, standardEntries(), fxOpts{bare: true}).data)) != 0 {
		t.Fatal("bare imagefs reported")
	}
	if len(ScanImages(nil)) != 0 {
		t.Fatal("nil")
	}
}

func TestMultiImageEdit(t *testing.T) {
	requireCodec(t, tcLzo)
	requireCodec(t, tcUcl)
	for _, comps := range [][]testCompress{{tcLzo, tcNone}, {tcNone, tcUcl, tcZlib}, {tcUcl, tcLzo, tcGzip}} {
		t.Run(fmt.Sprint(comps), func(t *testing.T) {
			var imgs [][]byte
			for i, c := range comps {
				imgs = append(imgs, buildFx(encs[i%2], standardEntries(), fxOpts{comp: c, validStartup: true}).data)
			}
			data, offs := container([]byte{1, 2, 3, 4, 5, 6, 7, 8}, 0x8000, imgs...)
			for k := range comps {
				ed, err := OpenEditorAt(data, offs[k])
				mustNil(t, err)
				s, bounded := ed.Slack()
				last := k == len(comps)-1
				if bounded == last || !last && s != offs[k+1]-offs[k]-len(imgs[k]) {
					t.Fatalf("image %d: Slack %d %v", k, s, bounded)
				}
				content := bytes.Repeat([]byte{byte('A' + k)}, 1500)
				_, err = ed.Replace("bin/big", content)
				mustNil(t, err)
				out, err := ed.Bytes()
				mustNil(t, err)
				if !bytes.Equal(out[:offs[k]], data[:offs[k]]) {
					t.Fatal("bytes before image changed")
				}
				if !last {
					if len(out) != len(data) || !bytes.Equal(out[offs[k+1]:], data[offs[k+1]:]) {
						t.Fatal("following images changed")
					}
				}
				locs := ScanImages(out)
				if len(locs) != len(comps) {
					t.Fatalf("%d images after edit", len(locs))
				}
				for i, l := range locs {
					if l.Offset != offs[i] {
						t.Fatalf("image %d moved", i)
					}
					ed2, err := OpenEditorAt(out, l.Offset)
					mustNil(t, err)
					got, err := ed2.ReadFile("bin/big")
					mustNil(t, err)
					if (i == k) != bytes.Equal(got, content) {
						t.Fatalf("image %d content", i)
					}
				}
			}
		})
	}
	if _, err := OpenEditorAt([]byte("nothing here"), 0); err == nil {
		t.Fatal("garbage accepted")
	}
}
