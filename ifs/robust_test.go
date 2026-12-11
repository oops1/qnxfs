package ifs

import (
	"testing"

	"github.com/oops1/qnxfs/ucl"
)

const (
	mutationRounds = 512
	randomRounds   = 1024
)

// xorshift is a deterministic xorshift64* generator.
type xorshift struct{ state uint64 }

func newXorshift(seed uint64) *xorshift {
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	return &xorshift{seed}
}

func (r *xorshift) next() uint64 {
	x := r.state
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	return x * 0x2545F4914F6CDD1D
}

func (r *xorshift) below(bound int) int {
	if bound <= 0 {
		return 0
	}
	return int(r.next() % uint64(bound))
}

func (r *xorshift) byte() byte { return byte(r.next() >> 32) }

func (r *xorshift) bytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = r.byte()
	}
	return b
}

// mutate applies random bit flips, byte writes, swaps and truncation.
func mutate(base []byte, r *xorshift) []byte {
	out := append([]byte(nil), base...)
	for rounds := 1 + r.below(8); rounds > 0 && len(out) > 0; rounds-- {
		switch r.below(5) {
		case 0:
			out[r.below(len(out))] ^= 1 << r.below(8)
		case 1:
			out[r.below(len(out))] = r.byte()
		case 2:
			out[r.below(len(out))] = 0
		case 3:
			a, b := r.below(len(out)), r.below(len(out))
			out[a], out[b] = out[b], out[a]
		default:
			out = out[:r.below(len(out)+1)]
		}
	}
	return out
}

// checkInvariants asserts structural properties of a parsed image.
func checkInvariants(t *testing.T, img *Image, input []byte) {
	t.Helper()
	if img.TotalSize() > len(input) {
		t.Fatalf("TotalSize %d beyond input %d", img.TotalSize(), len(input))
	}
	if len(img.Omitted) > MaxOmittedDirents {
		t.Fatal("omitted cap exceeded")
	}
	for i := range img.Entries {
		e := &img.Entries[i]
		if e.Ino == 0 {
			t.Fatalf("zero-inode entry %q", e.Path)
		}
		if e.DirentSize < 24 || e.DirentOffset < 0 {
			t.Fatalf("bad dirent position %+v", e)
		}
		if e.Kind == KindFile {
			b, ok := img.FileBytes(e)
			if !ok || len(b) != e.Size {
				t.Fatalf("file %q contents missing", e.Path)
			}
		}
	}
	img.ImageChecksum()
	img.StartupChecksum()
	img.StartupBytes()
}

func TestMutatedImagesNeverPanic(t *testing.T) {
	r := newXorshift(0xC0FFEE0120261001)
	for _, c := range compressions() {
		base := buildImage(eLE, c)
		for i := 0; i < mutationRounds; i++ {
			in := mutate(base, r)
			if img, err := Parse(in); err == nil {
				checkInvariants(t, img, in)
			}
			if img, err := ParseImagefs(in); err == nil {
				checkInvariants(t, img, in)
			}
			if img, err := ParseWithOptions(in, ParseOptions{LenientStartupHeader: true}); err == nil {
				checkInvariants(t, img, in)
			}
		}
	}
}

func TestMutatedBigEndianNeverPanic(t *testing.T) {
	r := newXorshift(0xB16E0D1A4026)
	base := buildImage(eBE, tcNone)
	for i := 0; i < mutationRounds; i++ {
		in := mutate(base, r)
		if img, err := Parse(in); err == nil {
			checkInvariants(t, img, in)
		}
		if img, err := ParseImagefs(mutate(buildFilesystem(eBE), r)); err == nil {
			checkInvariants(t, img, img.RawBytes())
		}
	}
}

func TestTruncatedAndExtendedNeverPanic(t *testing.T) {
	r := newXorshift(0xDEADC0DEADD11111)
	base := buildImage(eBE, tcNone)
	for _, cut := range []int{0, 3, 7, 47, 255, 256, 259, 263, 264} {
		if cut < len(base) {
			Parse(base[:cut])
		}
	}
	for i := 0; i < 128; i++ {
		Parse(append(append([]byte(nil), base...), r.bytes(1+r.below(64))...))
	}
	// Every prefix of both fixtures.
	for _, fs := range [][]byte{buildFilesystem(eLE), base} {
		for n := 0; n <= len(fs); n++ {
			Parse(fs[:n])
			ParseImagefs(fs[:n])
		}
	}
}

func TestRandomBytesNeverPanic(t *testing.T) {
	r := newXorshift(0x5EEDBEEFF00D2026)
	for i := 0; i < randomRounds; i++ {
		data := r.bytes(1 + r.below(512))
		if img, err := Parse(data); err == nil {
			checkInvariants(t, img, data)
		}
		for _, k := range []Compress{CompressNone, CompressZlib, CompressLzo, CompressUcl} {
			DecompressRegion(data, k, DefaultLimits())
		}
	}
}

func TestRandomUCLBlocksNeverPanic(t *testing.T) {
	requireCodec(t, tcUcl)
	r := newXorshift(0x1EE64242B0B5FA4E)
	for i := 0; i < randomRounds; i++ {
		out, _ := ucl.DecompressNRV2B(r.bytes(1+r.below(256)), 1<<20)
		if len(out) > 1<<20 {
			t.Fatal("output beyond limit")
		}
	}
}

// framedRegion builds a region from random data, sometimes mutated.
func framedRegion(build func([]byte) []byte, r *xorshift) []byte {
	if r.below(2) == 0 {
		return build(r.bytes(1 + r.below(256)))
	}
	return mutate(build(r.bytes(r.below(1024))), r)
}

func TestMutatedRegionsNeverPanic(t *testing.T) {
	cases := []struct {
		name  string
		c     testCompress
		k     Compress
		build func([]byte) []byte
		seed  uint64
	}{
		{"lzo", tcLzo, CompressLzo, lzoFrame, 0x105A0420BE00F00D},
		{"ucl", tcUcl, CompressUcl, uclFrame, 0x0EE5A5E5DEADF00D},
		{"zlib", tcZlib, CompressZlib, zlibEncode, 0x21211AB1FA0E0FFB},
		{"gzip", tcGzip, CompressZlib, gzipEncode, 0x6210BEEF5A5A0001},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireCodec(t, c.c)
			r := newXorshift(c.seed)
			for i := 0; i < randomRounds; i++ {
				DecompressRegion(framedRegion(c.build, r), c.k, DefaultLimits())
			}
		})
	}
}

func TestHostileSizeFieldsNeverPanic(t *testing.T) {
	r := newXorshift(0xF1E1D5A11)
	base := buildImage(eLE, tcNone)
	// Overwrite 32-bit fields of both headers with extreme values.
	extremes := []uint32{0, 1, 3, 4, 0x7FFFFFFF, 0x80000000, 0xFFFFFFFC, 0xFFFFFFFF}
	for i := 0; i < 2000; i++ {
		in := append([]byte(nil), base...)
		for k := 0; k < 1+r.below(3); k++ {
			var off int
			if r.below(2) == 0 {
				off = 8 + r.below(14)*4 // startup header words
			} else {
				off = fsOffset + 8 + r.below(10)*4
			}
			if off+4 <= len(in) {
				v := extremes[r.below(len(extremes))]
				in[off], in[off+1], in[off+2], in[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
			}
		}
		if img, err := Parse(in); err == nil {
			checkInvariants(t, img, in)
		}
		ParseWithOptions(in, ParseOptions{LenientStartupHeader: true})
	}
}

func TestPRNGDeterministic(t *testing.T) {
	stream := func() []int {
		r := newXorshift(42)
		out := make([]int, 128)
		for i := range out {
			out[i] = r.below(97)
		}
		return out
	}
	a, b := stream(), stream()
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("PRNG not deterministic")
		}
	}
}
