package ucl

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// strictValidate mirrors ucl_nrv2b_decompress_safe_8 in C style.
func strictValidate(src []byte) ([]byte, error) {
	var bb, lastOff uint32 = 0, 1
	ilen := 0
	var out []byte
	var bad error
	getbit := func() uint32 {
		if bb&0x7f != 0 {
			bb *= 2
		} else {
			if ilen >= len(src) {
				bad = fmt.Errorf("input overrun")
				return 1 // terminates loops
			}
			bb = uint32(src[ilen])*2 + 1
			ilen++
		}
		return (bb >> 8) & 1
	}
	getbyte := func() uint32 {
		if ilen >= len(src) {
			bad = fmt.Errorf("input overrun")
			return 0
		}
		ilen++
		return uint32(src[ilen-1])
	}
	for {
		for getbit() == 1 {
			if bad != nil {
				return nil, bad
			}
			out = append(out, byte(getbyte()))
		}
		if bad != nil {
			return nil, bad
		}
		mOff := uint32(1)
		for {
			mOff = mOff*2 + getbit()
			if mOff > 0xffffff+3 {
				return nil, fmt.Errorf("lookbehind overrun (offset code)")
			}
			if getbit() == 1 {
				break
			}
		}
		if bad != nil {
			return nil, bad
		}
		if mOff == 2 {
			mOff = lastOff
		} else {
			mOff = (mOff-3)*256 + getbyte()
			if mOff == 0xffffffff {
				break
			}
			mOff++
			lastOff = mOff
		}
		mLen := getbit()
		mLen = mLen*2 + getbit()
		if mLen == 0 {
			mLen++
			for {
				mLen = mLen*2 + getbit()
				if mLen > 1<<26 {
					return nil, fmt.Errorf("length overflow")
				}
				if getbit() == 1 {
					break
				}
			}
			mLen += 2
		}
		if bad != nil {
			return nil, bad
		}
		if mOff > 0xd00 {
			mLen++
		}
		if uint64(mOff) > uint64(len(out)) {
			return nil, fmt.Errorf("lookbehind overrun")
		}
		m := len(out) - int(mOff)
		out = append(out, out[m])
		m++
		for ; mLen > 0; mLen-- {
			out = append(out, out[m])
			m++
		}
	}
	if bad != nil {
		return nil, bad
	}
	if ilen != len(src) {
		return nil, fmt.Errorf("input not consumed")
	}
	if low := bb & 0xff; low&(low-1) != 0 {
		return nil, fmt.Errorf("non-zero padding bits")
	}
	return out, nil
}

func checkRoundTrip(t testing.TB, name string, src []byte) []byte {
	t.Helper()
	c := CompressNRV2B(src)
	got, err := DecompressNRV2B(c, len(src))
	if err != nil {
		t.Fatalf("%s: decompress: %v", name, err)
	}
	if !bytes.Equal(got, src) {
		t.Fatalf("%s: round-trip mismatch", name)
	}
	v, err := strictValidate(c)
	if err != nil {
		t.Fatalf("%s: strict validator: %v", name, err)
	}
	if !bytes.Equal(v, src) {
		t.Fatalf("%s: strict validator output mismatch", name)
	}
	if len(src) > 0 {
		if _, err := DecompressNRV2B(c, len(src)-1); !errors.Is(err, ErrOutputOverrun) {
			t.Fatalf("%s: short maxOut: got %v", name, err)
		}
	}
	return c
}

func TestOracleVectors(t *testing.T) {
	if len(uclOracle) != 202 {
		t.Fatalf("expected 202 vectors, got %d", len(uclOracle))
	}
	for i, v := range uclOracle {
		src, blk := mustHex(t, v[0]), mustHex(t, v[1])
		got, err := DecompressNRV2B(blk, max(len(src), 1))
		if err != nil {
			t.Fatalf("vector %d: %v", i, err)
		}
		if !bytes.Equal(got, src) {
			t.Fatalf("vector %d: mismatch", i)
		}
		sv, err := strictValidate(blk)
		if err != nil || !bytes.Equal(sv, src) {
			t.Fatalf("vector %d: strict validator: %v", i, err)
		}
		checkRoundTrip(t, fmt.Sprintf("oracle%d", i), src)
	}
}

func TestEndMarkerMatchesReference(t *testing.T) {
	want := mustHex(t, "80a5000000000240ff")
	if got := CompressNRV2B([]byte{0xa5}); !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	for n := 1; n <= 9; n++ {
		v := uclOracle[n-1]
		if got := CompressNRV2B(mustHex(t, v[0])); !bytes.Equal(got, mustHex(t, v[1])) {
			t.Errorf("literal-only %d: got %x want %s", n, got, v[1])
		}
	}
}

func TestRoundTripCorpus(t *testing.T) {
	for name, src := range corpus() {
		checkRoundTrip(t, name, src)
	}
}

func TestRoundTripStructured(t *testing.T) {
	for seed := uint64(0); seed < 3000; seed++ {
		r := newRng(seed)
		n := 1 + r.intn(1+r.intn(5000))
		maxDist := []int{16, 0xd00, 0xe00, 17000, 200000}[seed%5]
		if seed%50 == 0 {
			n = 30000 + r.intn(70000)
		}
		checkRoundTrip(t, fmt.Sprintf("seed%d", seed), structured(n, r, maxDist))
	}
}

func TestCompressionRatio(t *testing.T) {
	cases := []struct {
		name  string
		src   []byte
		limit float64
	}{
		{"zeros64k", make([]byte, 65536), 0.05},
		{"period37_64k", periodic(37, 65536, 1), 0.05},
		{"text64k", textLike(65536, 2), 0.65},
	}
	for _, c := range cases {
		out := CompressNRV2B(c.src)
		r := float64(len(out)) / float64(len(c.src))
		t.Logf("%s: %d -> %d (%.2f%%)", c.name, len(c.src), len(out), 100*r)
		if r > c.limit {
			t.Errorf("%s: ratio %.3f above %.3f", c.name, r, c.limit)
		}
	}
	rnd := randomBytes(65536, 3)
	if n := len(CompressNRV2B(rnd)); n > 65536+65536/8+16 {
		t.Errorf("random expansion too large: %d", n)
	}
}

func TestOracleRatio(t *testing.T) {
	var ref, ours int
	for _, v := range uclOracle {
		ref += len(v[1]) / 2
		ours += len(CompressNRV2B(mustHex(t, v[0])))
	}
	t.Logf("oracle total: ucl_nrv2b_99=%d ours=%d (%.1f%%)", ref, ours, 100*float64(ours)/float64(ref))
	if float64(ours) > 1.25*float64(ref) {
		t.Errorf("ratio worse than reference by more than 25%%")
	}
}

func sampleBlocks() [][]byte {
	return [][]byte{
		CompressNRV2B(nil),
		CompressNRV2B([]byte("a")),
		CompressNRV2B(textLike(3000, 5)),
		CompressNRV2B(structured(5000, newRng(6), 50000)),
		CompressNRV2B(farRepeat(0xd01, 100, 7)),
		CompressNRV2B(make([]byte, 5000)),
	}
}

func TestTruncated(t *testing.T) {
	for bi, blk := range sampleBlocks() {
		for n := 0; n < len(blk); n++ {
			if _, err := DecompressNRV2B(blk[:n], 1<<20); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("block %d prefix %d: got %v", bi, n, err)
			}
		}
	}
}

func TestTrailing(t *testing.T) {
	for bi, blk := range sampleBlocks() {
		for _, extra := range [][]byte{{0}, {0xff}, {0x80, 0x41}} {
			b := append(append([]byte{}, blk...), extra...)
			if _, err := DecompressNRV2B(b, 1<<20); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("block %d trailing %x: got %v", bi, extra, err)
			}
		}
	}
}

func TestMalformed(t *testing.T) {
	cases := map[string][]byte{
		"empty":            {},
		"lookbehind":       {0x80, 0x41, 0x10, 0x05}, // far offset at start
		"reuse at start":   {0x2c},
		"offset too large": make([]byte, 12),
		"no end":           {0x80, 0x41},
	}
	for name, b := range cases {
		if _, err := DecompressNRV2B(b, 1<<20); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v", name, err)
		}
		if _, err := strictValidate(b); err == nil {
			t.Errorf("%s: strict validator accepted", name)
		}
	}
	blk := CompressNRV2B(make([]byte, 100))
	if _, err := DecompressNRV2B(blk, 99); !errors.Is(err, ErrOutputOverrun) {
		t.Errorf("overrun: got %v", err)
	}
	if _, err := DecompressNRV2B(blk, 0); !errors.Is(err, ErrOutputOverrun) {
		t.Errorf("overrun zero: got %v", err)
	}
}

func checkDecodeSafe(t testing.TB, b []byte, maxOut int) {
	t.Helper()
	out, err := DecompressNRV2B(b, maxOut)
	if err != nil {
		if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrOutputOverrun) {
			t.Fatalf("unexpected error kind: %v", err)
		}
		return
	}
	if len(out) > maxOut {
		t.Fatalf("output %d beyond maxOut %d", len(out), maxOut)
	}
	sv, serr := strictValidate(b)
	if serr == nil && !bytes.Equal(sv, out) {
		t.Fatalf("decoders disagree")
	}
}

func TestMutations(t *testing.T) {
	r := newRng(99)
	bases := sampleBlocks()
	for iter := 0; iter < 20000; iter++ {
		b := append([]byte{}, bases[iter%len(bases)]...)
		for k := 1 + r.intn(4); k > 0 && len(b) > 0; k-- {
			p := r.intn(len(b))
			switch r.intn(3) {
			case 0:
				b[p] ^= 1 << r.intn(8)
			case 1:
				b[p] = byte(r.next())
			default:
				b = b[:p]
			}
		}
		checkDecodeSafe(t, b, 1<<16)
	}
	for iter := 0; iter < 20000; iter++ {
		checkDecodeSafe(t, randomBytes(r.intn(64), r.next()), 4096)
	}
}

func FuzzDecompress(f *testing.F) {
	for _, b := range sampleBlocks() {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		checkDecodeSafe(t, b, 1<<16)
	})
}

func FuzzRoundTrip(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("hello hello hello ucl"))
	f.Add(make([]byte, 300))
	f.Fuzz(func(t *testing.T, b []byte) {
		checkRoundTrip(t, "fuzz", b)
	})
}

func TestRoundTripBoundaries(t *testing.T) {
	dists := []int{1, 2, 3, 4, 5, 255, 256, 257, 258, 0xcff, 0xd00, 0xd01, 0xd02,
		0xffff, 0x10000, 0x10001, 0x1ffff, 0x20000, 0x20001}
	for s := uint64(0); s < 4; s++ {
		src := boundaryMix(dists, s)
		src = append(src, farRepeat(0x30000, 500, s)...)
		checkRoundTrip(t, "boundaries", src)
	}
}
