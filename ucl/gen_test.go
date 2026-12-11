package ucl

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

type rng struct{ s uint64 }

func newRng(seed uint64) *rng { return &rng{s: seed*0x9E3779B97F4A7C15 + 1} }

func (r *rng) next() uint64 {
	r.s ^= r.s << 13
	r.s ^= r.s >> 7
	r.s ^= r.s << 17
	return r.s
}

func (r *rng) intn(n int) int { return int(r.next() % uint64(n)) }

func randomBytes(n int, seed uint64) []byte {
	r := newRng(seed)
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.next() >> 32)
	}
	return b
}

var words = strings.Fields(`the of and to in is that for it as was with be by on not he this are
or his from at which but have an they you were her she there been one all we their has would when
if so no will more up out them some into can time only other new could than any these may first then
do my now such like our over man me even most made after also did many before must through back years
where much your way well down should because each just those people how too little state good very make
world still own see men work long get here between both life being under never day same another know
while last might us great old year off come since against go came right used take three firmware image
kernel boot startup flash block driver memory device address filesystem process thread message channel`)

// textLike returns English-like word salad.
func textLike(n int, seed uint64) []byte {
	r := newRng(seed)
	var sb strings.Builder
	for sb.Len() < n {
		// Skew towards frequent words.
		i := r.intn(len(words))
		i = i * r.intn(len(words)) / len(words)
		sb.WriteString(words[i])
		switch r.intn(12) {
		case 0:
			sb.WriteString(". ")
		case 1:
			sb.WriteString(", ")
		case 2:
			sb.WriteString("\n")
		default:
			sb.WriteByte(' ')
		}
	}
	return []byte(sb.String()[:n])
}

func repeatByte(b byte, n int) []byte {
	return []byte(strings.Repeat(string([]byte{b}), n))
}

func periodic(period, n int, seed uint64) []byte {
	unit := randomBytes(period, seed)
	out := make([]byte, n)
	for i := range out {
		out[i] = unit[i%period]
	}
	return out
}

// farRepeat repeats random data at a given distance.
func farRepeat(dist, tail int, seed uint64) []byte {
	unit := randomBytes(dist, seed)
	return append(unit, unit[:min(tail, dist)]...)
}

// structured mixes literal runs and copies of earlier output.
func structured(n int, r *rng, maxDist int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		if len(out) < 4 || r.intn(3) == 0 {
			k := 1 + r.intn(1+r.intn(40))
			if r.intn(4) == 0 {
				// Low-entropy literals create short matches.
				for i := 0; i < k; i++ {
					out = append(out, byte('a'+r.intn(3)))
				}
			} else {
				for i := 0; i < k; i++ {
					out = append(out, byte(r.next()>>40))
				}
			}
			continue
		}
		var d int
		switch r.intn(4) {
		case 0:
			d = 1 + r.intn(min(8, len(out)))
		case 1:
			d = 1 + r.intn(min(1100, len(out)))
		default:
			d = 1 + r.intn(min(maxDist, len(out)))
		}
		l := 2 + r.intn(1+r.intn(300))
		if r.intn(8) == 0 {
			l = 2 + r.intn(4)
		}
		p := len(out) - d
		for i := 0; i < l; i++ {
			out = append(out, out[p+i])
		}
	}
	return out[:n]
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// corpus returns named round-trip inputs.
func corpus() map[string][]byte {
	c := map[string][]byte{"empty": {}}
	for n := 1; n <= 20; n++ {
		c["small"+itoa(n)] = randomBytes(n, uint64(n))
		c["smallrep"+itoa(n)] = periodic(1+n%3, n, uint64(n))
	}
	sizes := []int{1, 2, 3, 4, 17, 18, 19, 20, 21, 238, 255, 256, 270, 271, 272, 4096, 65535, 65536}
	for _, n := range sizes {
		c["zeros"+itoa(n)] = make([]byte, n)
		c["run"+itoa(n)] = repeatByte(0xA5, n)
	}
	for p := 1; p <= 40; p++ {
		c["period"+itoa(p)] = periodic(p, 3000+p*7, uint64(p))
	}
	for _, d := range []int{0x3ff, 0x400, 0x401, 0x7ff, 0x800, 0x801, 0xbff, 0xc00, 0xc01, 0xcff, 0xd00, 0xd01,
		0x3fff, 0x4000, 0x4001, 0x8000, 0xbffe, 0xbfff, 0xc000, 0xc001, 0x10000, 0x20001} {
		c["far"+itoa(d)] = farRepeat(d, 300, uint64(d))
		c["farshort"+itoa(d)] = farRepeat(d, 5, uint64(d))
	}
	c["text64k"] = textLike(65536, 7)
	c["text200k"] = textLike(210000, 8)
	c["random64k"] = randomBytes(65536, 9)
	c["random200k"] = randomBytes(205000, 10)
	mix := append(make([]byte, 0, 1<<18), textLike(30000, 11)...)
	mix = append(mix, randomBytes(20000, 12)...)
	mix = append(mix, make([]byte, 40000)...)
	mix = append(mix, textLike(30000, 11)...)
	mix = append(mix, periodic(13, 30000, 13)...)
	c["mixed"] = mix
	c["structured200k"] = structured(220000, newRng(14), 60000)
	return c
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// boundaryMix places short copies at exact distances.
func boundaryMix(dists []int, seed uint64) []byte {
	r := newRng(seed)
	out := randomBytes(50000+slices.Max(dists), seed)
	for _, d := range dists {
		for _, l := range []int{2, 3, 4, 9} {
			for k := 0; k <= 5; k++ {
				for i := 0; i < k; i++ {
					out = append(out, byte(r.next()>>40))
				}
				p := len(out) - d
				for i := 0; i < l; i++ {
					out = append(out, out[p+i])
				}
			}
		}
	}
	return out
}
