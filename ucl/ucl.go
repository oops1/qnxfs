// Package ucl implements UCL NRV2B (8-bit) block compression.
package ucl

import (
	"errors"
	"fmt"
)

// ErrOutputOverrun reports output beyond maxOut.
var ErrOutputOverrun = errors.New("ucl: output overrun")

// ErrCorrupt reports a malformed block.
var ErrCorrupt = errors.New("ucl: corrupt input")

func corrupt(msg string) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, msg)
}

var (
	errTruncated  = corrupt("unexpected end of compressed block")
	errOffset     = corrupt("match offset too large")
	errLookbehind = corrupt("match distance exceeds output")
	errTrailing   = corrupt("trailing data after end marker")
)

// maxOffsetCode bounds the offset prefix code.
const maxOffsetCode = 0x00ffffff + 3

// farDistance is where matches get one extra byte.
const farDistance = 0x0d00

type bitReader struct {
	src  []byte
	pos  int
	bits byte
	left uint
}

func (r *bitReader) bit() (int, error) {
	if r.left == 0 {
		if r.pos >= len(r.src) {
			return 0, errTruncated
		}
		r.bits = r.src[r.pos]
		r.pos++
		r.left = 8
	}
	r.left--
	return int(r.bits>>r.left) & 1, nil
}

func (r *bitReader) byte() (byte, error) {
	if r.pos >= len(r.src) {
		return 0, errTruncated
	}
	b := r.src[r.pos]
	r.pos++
	return b, nil
}

// gamma reads the interleaved variable-length code.
func (r *bitReader) gamma(limit int, tooBig error) (int, error) {
	v := 1
	for {
		b, err := r.bit()
		if err != nil {
			return 0, err
		}
		v = v*2 + b
		if v > limit {
			return 0, tooBig
		}
		stop, err := r.bit()
		if err != nil {
			return 0, err
		}
		if stop == 1 {
			return v, nil
		}
	}
}

// DecompressNRV2B decodes exactly one NRV2B _8 block.
func DecompressNRV2B(src []byte, maxOut int) ([]byte, error) {
	if maxOut < 0 {
		maxOut = 0
	}
	r := &bitReader{src: src}
	out := make([]byte, 0, min(maxOut, 8*len(src)+64))
	last := 1
	for {
		b, err := r.bit()
		if err != nil {
			return nil, err
		}
		if b == 1 {
			c, err := r.byte()
			if err != nil {
				return nil, err
			}
			if len(out) >= maxOut {
				return nil, ErrOutputOverrun
			}
			out = append(out, c)
			continue
		}
		code, err := r.gamma(maxOffsetCode, errOffset)
		if err != nil {
			return nil, err
		}
		dist := last
		if code != 2 {
			low, err := r.byte()
			if err != nil {
				return nil, err
			}
			enc := uint32(code-3)<<8 | uint32(low)
			if enc == 0xffffffff {
				break
			}
			// Keep in int range on 32-bit hosts.
			if uint64(enc)+1 > uint64(len(out)) {
				return nil, errLookbehind
			}
			last = int(enc) + 1
			dist = last
		}
		hi, err := r.bit()
		if err != nil {
			return nil, err
		}
		lo, err := r.bit()
		if err != nil {
			return nil, err
		}
		n := hi*2 + lo
		if n == 0 {
			if n, err = r.gamma(maxOut+2, ErrOutputOverrun); err != nil {
				return nil, err
			}
			n += 2
		}
		if dist > farDistance {
			n++
		}
		n++ // first byte is copied unconditionally
		if dist <= 0 || dist > len(out) {
			return nil, errLookbehind
		}
		if n > maxOut-len(out) {
			return nil, ErrOutputOverrun
		}
		p := len(out) - dist
		for i := 0; i < n; i++ {
			out = append(out, out[p+i])
		}
	}
	if r.pos != len(src) {
		return nil, errTrailing
	}
	return out, nil
}

type bitWriter struct {
	out   []byte
	flagI int
	used  uint
}

func (w *bitWriter) bit(b int) {
	if w.used == 8 {
		w.flagI = len(w.out)
		w.out = append(w.out, 0)
		w.used = 0
	}
	w.out[w.flagI] |= byte(b&1) << (7 - w.used)
	w.used++
}

// gamma writes x >= 2 as value/continuation bit pairs.
func (w *bitWriter) gamma(x int) {
	top := bitLen(x) - 1
	for i := top - 1; i >= 0; i-- {
		w.bit(x >> i)
		if i == 0 {
			w.bit(1)
		} else {
			w.bit(0)
		}
	}
}

func bitLen(x int) int {
	n := 0
	for ; x > 0; x >>= 1 {
		n++
	}
	return n
}

func gammaCost(x int) int { return 2 * (bitLen(x) - 1) }

// lenCode maps copy length to the coded value.
func lenCode(dist, n int) int {
	if dist > farDistance {
		return n - 2
	}
	return n - 1
}

func lenCost(m int) int {
	if m <= 3 {
		return 2
	}
	return 2 + gammaCost(m-2)
}

func minLen(dist int) int {
	if dist > farDistance {
		return 3
	}
	return 2
}

// matchCost returns the bit cost of a match.
func matchCost(dist, n, last int) int {
	c := 1 + lenCost(lenCode(dist, n))
	if dist == last {
		return c + 2
	}
	return c + gammaCost((dist-1)>>8+3) + 8
}

const (
	hashBits   = 16
	chainDepth = 64
	maxWindow  = 1 << 22
	niceLen    = 256
)

type matcher struct {
	src  []byte
	head []int32
	prev []int32
	pair []int32 // last position of each 2-byte pair
	next int
}

func hash3(b []byte) uint32 {
	v := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	return (v * 0x9E3779B1) >> (32 - hashBits)
}

func (m *matcher) insertUpTo(p int) {
	for ; m.next < p; m.next++ {
		i := m.next
		if i+2 <= len(m.src) {
			m.pair[int(m.src[i])<<8|int(m.src[i+1])] = int32(i)
		}
		if i+3 <= len(m.src) {
			h := hash3(m.src[i:])
			m.prev[i] = m.head[h]
			m.head[h] = int32(i)
		}
	}
}

func (m *matcher) length(c, p int) int {
	src := m.src
	n := 0
	for p+n < len(src) && src[c+n] == src[p+n] {
		n++
	}
	return n
}

// best returns the highest-gain match at p.
func (m *matcher) best(p, last int) (dist, n, gain int) {
	m.insertUpTo(p)
	try := func(d, l int) {
		if l < minLen(d) {
			return
		}
		if g := 9*l - matchCost(d, l, last); g > gain {
			dist, n, gain = d, l, g
		}
	}
	if p+2 > len(m.src) {
		return
	}
	if last <= p {
		try(last, m.length(p-last, p))
	}
	if c := int(m.pair[int(m.src[p])<<8|int(m.src[p+1])]); c >= 0 && c < p {
		try(p-c, m.length(c, p))
	}
	if p+3 > len(m.src) {
		return
	}
	for c, depth := m.head[hash3(m.src[p:])], 0; c >= 0 && depth < chainDepth; c, depth = m.prev[c], depth+1 {
		d := p - int(c)
		if d > maxWindow {
			break
		}
		if n > 0 && p+n < len(m.src) && m.src[int(c)+n] != m.src[p+n] {
			continue
		}
		try(d, m.length(int(c), p))
		if n >= niceLen {
			break
		}
	}
	return
}

// CompressNRV2B encodes src as one NRV2B _8 block.
func CompressNRV2B(src []byte) []byte {
	w := &bitWriter{out: make([]byte, 0, len(src)+len(src)/8+16), used: 8}
	m := &matcher{
		src:  src,
		head: make([]int32, 1<<hashBits),
		prev: make([]int32, len(src)),
		pair: make([]int32, 1<<16),
	}
	for i := range m.head {
		m.head[i] = -1
	}
	for i := range m.pair {
		m.pair[i] = -1
	}
	last := 1
	for p := 0; p < len(src); {
		dist, n, gain := m.best(p, last)
		if gain > 0 && n < niceLen && p+1 < len(src) {
			if _, _, g1 := m.best(p+1, last); g1 > gain+9 {
				n = 0
			}
		}
		if n == 0 || gain <= 0 {
			w.bit(1)
			w.out = append(w.out, src[p])
			p++
			continue
		}
		w.bit(0)
		if dist == last {
			w.gamma(2)
		} else {
			w.gamma((dist-1)>>8 + 3)
			w.out = append(w.out, byte(dist-1))
			last = dist
		}
		lc := lenCode(dist, n)
		if lc <= 3 {
			w.bit(lc >> 1)
			w.bit(lc)
		} else {
			w.bit(0)
			w.bit(0)
			w.gamma(lc - 2)
		}
		p += n
	}
	// End marker: offset value 0xffffffff.
	w.bit(0)
	w.gamma(0x01000002)
	w.out = append(w.out, 0xff)
	return w.out
}
