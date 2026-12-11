package lzo

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// strictValidate re-decodes a block per lzo.rst, independently.
func strictValidate(blk []byte) ([]byte, error) {
	var out []byte
	i := 0
	need := func(k int) error {
		if i+k > len(blk) {
			return fmt.Errorf("input overrun at %d", i)
		}
		return nil
	}
	// count reads a zero-run length extension.
	count := func(base int) (int, error) {
		z := 0
		for {
			if err := need(1); err != nil {
				return 0, err
			}
			if blk[i] != 0 {
				break
			}
			z++
			i++
		}
		v := base + 255*z + int(blk[i])
		i++
		return v, nil
	}
	copyLit := func(k int) error {
		if err := need(k); err != nil {
			return err
		}
		out = append(out, blk[i:i+k]...)
		i += k
		return nil
	}
	copyMatch := func(dist, k int) error {
		if dist < 1 || dist > len(out) {
			return fmt.Errorf("lookbehind overrun dist=%d out=%d", dist, len(out))
		}
		for j := 0; j < k; j++ {
			out = append(out, out[len(out)-dist])
		}
		return nil
	}
	if err := need(1); err != nil {
		return nil, err
	}
	state := 0
	if blk[0] == 16 || (blk[0] == 17 && !bytes.Equal(blk, []byte{0x11, 0, 0})) {
		return nil, fmt.Errorf("ambiguous first byte %#x", blk[0])
	}
	if blk[0] >= 18 {
		k := int(blk[0]) - 17
		i = 1
		if err := copyLit(k); err != nil {
			return nil, err
		}
		if k >= 4 {
			state = 4
		} else {
			state = k
		}
	}
	for {
		if err := need(1); err != nil {
			return nil, err
		}
		op := int(blk[i])
		i++
		var dist, length, s int
		switch {
		case op <= 15 && state == 0:
			k := op
			if k == 0 {
				var err error
				if k, err = count(15); err != nil {
					return nil, err
				}
			}
			if err := copyLit(k + 3); err != nil {
				return nil, err
			}
			state = 4
			continue
		case op <= 15:
			if err := need(1); err != nil {
				return nil, err
			}
			h := int(blk[i])
			i++
			s = op & 3
			dist = h<<2 + (op>>2)&3 + 1
			length = 2
			if state == 4 {
				dist += 2048
				length = 3
			}
		case op <= 31:
			k := op & 7
			if k == 0 {
				var err error
				if k, err = count(7); err != nil {
					return nil, err
				}
			}
			if err := need(2); err != nil {
				return nil, err
			}
			lo, hi := int(blk[i]), int(blk[i+1])
			i += 2
			s = lo & 3
			raw := (op>>3&1)<<14 | hi<<6 | lo>>2
			if raw == 0 {
				if op != 0x11 || s != 0 {
					return nil, fmt.Errorf("non-canonical EOS")
				}
				if i != len(blk) {
					return nil, fmt.Errorf("%d trailing bytes", len(blk)-i)
				}
				return out, nil
			}
			dist = 16384 + raw
			length = k + 2
		case op <= 63:
			k := op & 31
			if k == 0 {
				var err error
				if k, err = count(31); err != nil {
					return nil, err
				}
			}
			if err := need(2); err != nil {
				return nil, err
			}
			lo, hi := int(blk[i]), int(blk[i+1])
			i += 2
			s = lo & 3
			dist = hi<<6 | lo>>2 + 1
			length = k + 2
		default:
			if err := need(1); err != nil {
				return nil, err
			}
			h := int(blk[i])
			i++
			s = op & 3
			dist = h<<3 | (op>>2)&7 + 1
			length = op>>5 + 1
		}
		if err := copyMatch(dist, length); err != nil {
			return nil, err
		}
		if err := copyLit(s); err != nil {
			return nil, err
		}
		state = s
	}
}

func checkRoundTrip(t testing.TB, name string, src []byte) []byte {
	t.Helper()
	c := Compress(src)
	got, err := Decompress(c, len(src))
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
		if _, err := Decompress(c, len(src)-1); !errors.Is(err, ErrOutputOverrun) {
			t.Fatalf("%s: short maxOut: got %v", name, err)
		}
	}
	return c
}

func TestOracleVectors(t *testing.T) {
	n := 0
	for _, v := range lzoOracle {
		src := mustHex(t, v.source)
		for _, b := range v.blocks {
			blk := mustHex(t, b[1])
			got, err := Decompress(blk, len(src))
			if err != nil {
				t.Fatalf("%s/%s: %v", v.name, b[0], err)
			}
			if !bytes.Equal(got, src) {
				t.Fatalf("%s/%s: mismatch", v.name, b[0])
			}
			sv, err := strictValidate(blk)
			if err != nil || !bytes.Equal(sv, src) {
				t.Fatalf("%s/%s: strict validator: %v", v.name, b[0], err)
			}
			n++
		}
		checkRoundTrip(t, v.name, src)
	}
	if n != 82 {
		t.Fatalf("expected 82 oracle blocks, got %d", n)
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
		maxDist := []int{16, 1100, 3100, 17000, 50000}[seed%5]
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
		out := Compress(c.src)
		r := float64(len(out)) / float64(len(c.src))
		t.Logf("%s: %d -> %d (%.2f%%)", c.name, len(c.src), len(out), 100*r)
		if r > c.limit {
			t.Errorf("%s: ratio %.3f above %.3f", c.name, r, c.limit)
		}
	}
	rnd := randomBytes(65536, 3)
	if n := len(Compress(rnd)); n > 65536+65536/16+64+3 {
		t.Errorf("random expansion too large: %d", n)
	}
}

func TestOracleRatio(t *testing.T) {
	var ref1, ref999, ours int
	for _, v := range lzoOracle {
		src := mustHex(t, v.source)
		for _, b := range v.blocks {
			if b[0] == "lzo1x_1" {
				ref1 += len(b[1]) / 2
			} else {
				ref999 += len(b[1]) / 2
			}
		}
		ours += len(Compress(src))
	}
	t.Logf("oracle total: lzo1x_1=%d lzo1x_999=%d ours=%d", ref1, ref999, ours)
	if float64(ours) > 1.2*float64(ref1) {
		t.Errorf("ratio worse than lzo1x_1 by more than 20%%")
	}
}

func sampleBlocks() [][]byte {
	return [][]byte{
		Compress(nil),
		Compress([]byte("a")),
		Compress(textLike(3000, 5)),
		Compress(structured(5000, newRng(6), 50000)),
		Compress(farRepeat(0x8000, 100, 7)),
		Compress(make([]byte, 5000)),
	}
}

func TestTruncated(t *testing.T) {
	for bi, blk := range sampleBlocks() {
		for n := 0; n < len(blk); n++ {
			if _, err := Decompress(blk[:n], 1<<20); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("block %d prefix %d: got %v", bi, n, err)
			}
		}
	}
}

func TestTrailing(t *testing.T) {
	for bi, blk := range sampleBlocks() {
		for _, extra := range [][]byte{{0}, {0x11, 0, 0}, {0xff, 0xff}} {
			b := append(append([]byte{}, blk...), extra...)
			if _, err := Decompress(b, 1<<20); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("block %d trailing %x: got %v", bi, extra, err)
			}
		}
	}
}

func TestMalformed(t *testing.T) {
	cases := map[string][]byte{
		"empty":            {},
		"ffffff":           {0xff, 0xff, 0xff},
		"lookbehind":       {0x12, 0x41, 0x40, 0x10, 0x11, 0, 0},
		"m4 at start":      {0x11, 0x04, 0x00, 0x11, 0, 0},
		"bad eos length":   {0x12, 0x41, 0x12, 0x00, 0x00},
		"bad eos state":    {0x12, 0x41, 0x11, 0x01, 0x00, 0x42},
		"no eos":           {0x12, 0x41},
		"zero ext forever": {0x00, 0x00, 0x00, 0x00},
	}
	for name, b := range cases {
		if _, err := Decompress(b, 1<<20); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v", name, err)
		}
		if _, err := strictValidate(b); err == nil {
			t.Errorf("%s: strict validator accepted", name)
		}
	}
	if _, err := Decompress([]byte{0x15, 1, 2, 3, 4, 0x11, 0, 0}, 3); !errors.Is(err, ErrOutputOverrun) {
		t.Errorf("overrun: got %v", err)
	}
}

func checkDecodeSafe(t testing.TB, b []byte, maxOut int) {
	t.Helper()
	out, err := Decompress(b, maxOut)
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
	f.Add([]byte("hello hello hello lzo"))
	f.Add(make([]byte, 300))
	f.Fuzz(func(t *testing.T, b []byte) {
		checkRoundTrip(t, "fuzz", b)
	})
}

func TestRoundTripBoundaries(t *testing.T) {
	dists := []int{1, 2, 3, 4, 5, 8, 9, 1023, 1024, 1025, 1026, 2047, 2048, 2049, 2050,
		3071, 3072, 3073, 3074, 16383, 16384, 16385, 16386, 32767, 32768, 32769, 49150, 49151, 49152}
	for s := uint64(0); s < 4; s++ {
		checkRoundTrip(t, "boundaries", boundaryMix(dists, s))
	}
}
