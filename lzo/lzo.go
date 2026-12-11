// Package lzo implements LZO1X block compression.
package lzo

import (
	"errors"
	"fmt"
)

// ErrOutputOverrun reports output beyond maxOut.
var ErrOutputOverrun = errors.New("lzo: output overrun")

// ErrCorrupt reports a malformed block.
var ErrCorrupt = errors.New("lzo: corrupt input")

func corrupt(msg string) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, msg)
}

var (
	errTruncated  = corrupt("truncated input")
	errLookbehind = corrupt("match before start of output")
	errTrailing   = corrupt("data after end marker")
	errBadEOS     = corrupt("malformed end marker")
)

type decoder struct {
	src    []byte
	pos    int
	out    []byte
	maxOut int
}

func (d *decoder) byte() (int, error) {
	if d.pos >= len(d.src) {
		return 0, errTruncated
	}
	b := d.src[d.pos]
	d.pos++
	return int(b), nil
}

// extLen reads a zero-extended length field.
func (d *decoder) extLen(base int) (int, error) {
	n := 0
	for {
		b, err := d.byte()
		if err != nil {
			return 0, err
		}
		if b != 0 {
			return n + base + b, nil
		}
		n += 255
	}
}

func (d *decoder) literals(n int) error {
	if n > len(d.src)-d.pos {
		return errTruncated
	}
	if n > d.maxOut-len(d.out) {
		return ErrOutputOverrun
	}
	d.out = append(d.out, d.src[d.pos:d.pos+n]...)
	d.pos += n
	return nil
}

func (d *decoder) match(dist, n int) error {
	if dist <= 0 || dist > len(d.out) {
		return errLookbehind
	}
	if n > d.maxOut-len(d.out) {
		return ErrOutputOverrun
	}
	p := len(d.out) - dist
	for i := 0; i < n; i++ {
		d.out = append(d.out, d.out[p+i])
	}
	return nil
}

// Decompress decodes exactly one LZO1X block.
func Decompress(src []byte, maxOut int) ([]byte, error) {
	if maxOut < 0 {
		maxOut = 0
	}
	capHint := min(maxOut, 4*len(src)+64)
	d := &decoder{src: src, out: make([]byte, 0, capHint), maxOut: maxOut}
	if err := d.run(); err != nil {
		return nil, err
	}
	return d.out, nil
}

func (d *decoder) run() error {
	// state: literals copied since last match (4 = long run).
	state := 0
	if len(d.src) > 0 && d.src[0] > 17 {
		d.pos = 1
		n := int(d.src[0]) - 17
		if err := d.literals(n); err != nil {
			return err
		}
		state = min(n, 4)
	}
	for {
		t, err := d.byte()
		if err != nil {
			return err
		}
		var dist, n int
		switch {
		case t < 16 && state == 0:
			n = t + 3
			if t == 0 {
				if n, err = d.extLen(15); err != nil {
					return err
				}
				n += 3
			}
			if err := d.literals(n); err != nil {
				return err
			}
			state = 4
			continue
		case t < 16:
			b, err := d.byte()
			if err != nil {
				return err
			}
			dist = 1 + t>>2 + b<<2
			n = 2
			if state == 4 {
				dist += 0x800
				n = 3
			}
		case t >= 64:
			b, err := d.byte()
			if err != nil {
				return err
			}
			dist = 1 + (t>>2)&7 + b<<3
			n = t>>5 + 1
		case t >= 32:
			n = t & 31
			if n == 0 {
				if n, err = d.extLen(31); err != nil {
					return err
				}
			}
			n += 2
			if dist, err = d.dist14(); err != nil {
				return err
			}
			dist++
		default: // M4
			n = t & 7
			if n == 0 {
				if n, err = d.extLen(7); err != nil {
					return err
				}
			}
			n += 2
			if dist, err = d.dist14(); err != nil {
				return err
			}
			dist += (t & 8) << 11
			if dist == 0 {
				if t != 0x11 || d.src[d.pos-2] != 0 {
					return errBadEOS
				}
				if d.pos != len(d.src) {
					return errTrailing
				}
				return nil
			}
			dist += 0x4000
		}
		if err := d.match(dist, n); err != nil {
			return err
		}
		state = int(d.src[d.pos-2] & 3)
		if err := d.literals(state); err != nil {
			return err
		}
	}
}

// dist14 reads the two-byte DDDDDDSS DDDDDDDD distance.
func (d *decoder) dist14() (int, error) {
	if len(d.src)-d.pos < 2 {
		return 0, errTruncated
	}
	v := int(d.src[d.pos])>>2 + int(d.src[d.pos+1])<<6
	d.pos += 2
	return v, nil
}

const (
	m2MaxOffset = 0x0800
	m3MaxOffset = 0x4000
	m4MaxOffset = 0xbfff
	m1bMinOff   = m2MaxOffset + 1
	m1bMaxOff   = m2MaxOffset + 0x400
	m1aMaxOff   = 0x400
	hashBits    = 15
	chainDepth  = 32
	niceLen     = 128
)

type encoder struct {
	out   []byte
	sIdx  int // byte holding S bits of last match, -1 if none
	first bool
}

func (e *encoder) ext(v int) {
	for v > 255 {
		e.out = append(e.out, 0)
		v -= 255
	}
	e.out = append(e.out, byte(v))
}

// literals emits a run and returns the new state.
func (e *encoder) literals(lit []byte) int {
	n := len(lit)
	switch {
	case n == 0:
	case e.first && n <= 238:
		e.out = append(e.out, byte(17+n))
	case n <= 3:
		e.out[e.sIdx] |= byte(n)
	case n <= 18:
		e.out = append(e.out, byte(n-3))
	default:
		e.out = append(e.out, 0)
		e.ext(n - 18)
	}
	e.first = false
	e.out = append(e.out, lit...)
	return min(n, 4)
}

// match emits one match valid for state.
func (e *encoder) match(state, dist, n int) {
	d := dist - 1
	switch {
	case n == 2:
		e.sIdx = len(e.out)
		e.out = append(e.out, byte(d&3)<<2, byte(d>>2))
	case n == 3 && state == 4 && dist >= m1bMinOff && dist <= m1bMaxOff:
		d -= m2MaxOffset
		e.sIdx = len(e.out)
		e.out = append(e.out, byte(d&3)<<2, byte(d>>2))
	case n <= 8 && dist <= m2MaxOffset:
		e.sIdx = len(e.out)
		e.out = append(e.out, byte(n-1)<<5|byte(d&7)<<2, byte(d>>3))
	case dist <= m3MaxOffset:
		if n-2 <= 31 {
			e.out = append(e.out, 32|byte(n-2))
		} else {
			e.out = append(e.out, 32)
			e.ext(n - 2 - 31)
		}
		e.sIdx = len(e.out)
		e.out = append(e.out, byte(d&63)<<2, byte(d>>6))
	default:
		d = dist - 0x4000
		h := byte(d>>14&1) << 3
		if n-2 <= 7 {
			e.out = append(e.out, 16|h|byte(n-2))
		} else {
			e.out = append(e.out, 16|h)
			e.ext(n - 2 - 7)
		}
		d &= 0x3fff
		e.sIdx = len(e.out)
		e.out = append(e.out, byte(d&63)<<2, byte(d>>6))
	}
}

func hash3(b []byte) uint32 {
	v := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	return (v * 0x9E3779B1) >> (32 - hashBits)
}

type matcher struct {
	src  []byte
	head []int32
	prev []int32
	next int // next position to insert
}

func (m *matcher) insertUpTo(p int) {
	for ; m.next < p && m.next+3 <= len(m.src); m.next++ {
		h := hash3(m.src[m.next:])
		m.prev[m.next] = m.head[h]
		m.head[h] = int32(m.next)
	}
	if m.next < p {
		m.next = p
	}
}

// find returns the best encodable match at p.
func (m *matcher) find(p, state int) (dist, n int) {
	src := m.src
	m.insertUpTo(p)
	if p+3 > len(src) {
		return m.short(p, state)
	}
	h := hash3(src[p:])
	limit := len(src) - p
	for c, depth := m.head[h], 0; c >= 0 && depth < chainDepth; c, depth = m.prev[c], depth+1 {
		cd := p - int(c)
		if cd <= 0 {
			continue
		}
		if cd > m4MaxOffset {
			break
		}
		if n > 0 && n < limit && src[int(c)+n] != src[p+n] {
			continue
		}
		l := 0
		for l < limit && src[int(c)+l] == src[p+l] {
			l++
		}
		if l > n && usable(state, cd, l) {
			dist, n = cd, l
			if l >= niceLen || l == limit {
				break
			}
		}
	}
	if n == 0 {
		return m.short(p, state)
	}
	return dist, n
}

// short tries a 2-byte M1 match.
func (m *matcher) short(p, state int) (int, int) {
	if state < 1 || state > 3 || p+2 > len(m.src) {
		return 0, 0
	}
	for d := 1; d <= m1aMaxOff && d <= p; d++ {
		if m.src[p-d] == m.src[p] && m.src[p-d+1] == m.src[p+1] {
			return d, 2
		}
	}
	return 0, 0
}

// usable reports whether a match is worth encoding.
func usable(state, dist, n int) bool {
	switch {
	case n < 3:
		return false
	case n == 3:
		return dist <= m2MaxOffset || (state == 4 && dist <= m1bMaxOff)
	default:
		return true
	}
}

// Compress encodes src as one LZO1X block.
func Compress(src []byte) []byte {
	e := &encoder{out: make([]byte, 0, len(src)+len(src)/16+64+3), sIdx: -1, first: true}
	m := &matcher{src: src, head: make([]int32, 1<<hashBits), prev: make([]int32, len(src))}
	for i := range m.head {
		m.head[i] = -1
	}
	lit := 0
	for p := 0; p < len(src); {
		dist, n := m.find(p, min(p-lit, 4))
		if n == 0 {
			p++
			continue
		}
		if n >= 3 && n < niceLen && p+1 < len(src) {
			if _, n1 := m.find(p+1, min(p+1-lit, 4)); n1 > n+1 {
				p++
				continue
			}
		}
		state := e.literals(src[lit:p])
		e.match(state, dist, n)
		p += n
		lit = p
	}
	e.literals(src[lit:])
	return append(e.out, 0x11, 0, 0)
}
