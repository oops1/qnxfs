package efs

import (
	"encoding/binary"
	"testing"

	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// bhead is a header under construction.
type bhead struct {
	typ        ExtType
	cond       Cond
	unwritten  bool
	off, size  int
	next, supr ExtPtr
}

type bunit struct {
	logi   uint16 // nullLogical for spare
	erased bool
	buf    []byte
	heads  []bhead
	top    int
}

// builder assembles synthetic flash images.
type builder struct {
	t        testing.TB
	e        Endian
	pow2     uint
	align    uint
	units    []*bunit
	byLogi   map[uint16]*bunit
	cur      uint16 // logical unit receiving new text
	maxLogi  uint16
	rootPtr  ExtPtr
	maxChunk int
	noECC    bool // leave header ECC erased
}

// newBuilder lays out physical units; logi[i]==0 erased, 0xffff spare.
func newBuilder(t testing.TB, e Endian, pow2, align uint, logi []uint16) *builder {
	b := &builder{t: t, e: e, pow2: pow2, align: align, byLogi: map[uint16]*bunit{}, cur: 1, maxChunk: 700}
	for _, l := range logi {
		u := &bunit{logi: l, erased: l == 0, buf: make([]byte, 1<<pow2)}
		for i := range u.buf {
			u.buf[i] = 0xff
		}
		b.units = append(b.units, u)
		if l == 0 {
			continue
		}
		b.place(u, ExtSys, b.unitInfo())
		if l != nullLogical {
			b.byLogi[l] = u
			b.place(u, ExtSys, b.unitLogi(l))
			if l > b.maxLogi {
				b.maxLogi = l
			}
		}
	}
	// Boot info is header 2 of logical unit 1.
	b.place(b.byLogi[1], ExtSys, make([]byte, bootInfoSize))
	return b
}

func (b *builder) o() binary.ByteOrder { return b.e.order() }

func (b *builder) unitInfo() []byte {
	t := make([]byte, unitInfoSize)
	o := b.o()
	o.PutUint16(t, unitInfoSize)
	t[2] = "LB"[b.e]
	t[3] = 0xff
	o.PutUint16(t[4:], uint16(b.pow2))
	o.PutUint16(t[6:], 0xffff)
	o.PutUint32(t[8:], 7)
	o.PutUint16(t[12:], 1)
	o.PutUint16(t[14:], 2)
	return t
}

func (b *builder) unitLogi(l uint16) []byte {
	t := make([]byte, 24)
	o := b.o()
	o.PutUint16(t, 24)
	o.PutUint16(t[2:], l)
	o.PutUint32(t[4:], 1)
	for i := 8; i < 24; i++ {
		t[i] = byte(l) ^ byte(i)
	}
	return t
}

func (b *builder) fits(u *bunit, n int) bool {
	off := alignUp(u.top, 1<<b.align)
	return off+n <= len(u.buf)-(len(u.heads)+1)*HeadSize
}

func (b *builder) place(u *bunit, typ ExtType, text []byte) int {
	if !b.fits(u, len(text)) {
		b.t.Fatalf("text of %d bytes does not fit", len(text))
	}
	off := alignUp(u.top, 1<<b.align)
	copy(u.buf[off:], text)
	u.top = off + len(text)
	u.heads = append(u.heads, bhead{typ: typ, cond: CondAlloc, off: off, size: len(text)})
	return len(u.heads) - 1
}

// add stores text in the first logical unit with room.
func (b *builder) add(typ ExtType, text []byte) ExtPtr {
	for ; b.cur <= b.maxLogi; b.cur++ {
		if u := b.byLogi[b.cur]; u != nil && b.fits(u, len(text)) {
			return ExtPtr{b.cur, uint16(b.place(u, typ, text))}
		}
	}
	b.t.Fatalf("image full")
	return ExtPtr{}
}

func (b *builder) head(p ExtPtr) *bhead { return &b.byLogi[p.Logical].heads[p.Index] }

func (b *builder) text(p ExtPtr) []byte {
	h := b.head(p)
	return b.byLogi[p.Logical].buf[h.off : h.off+h.size]
}

// data writes content as a chain of file extents.
func (b *builder) data(content []byte) ExtPtr {
	var first, prev ExtPtr
	for len(content) > 0 {
		n := min(len(content), b.maxChunk)
		p := b.add(ExtFile, content[:n])
		content = content[n:]
		if first.IsNull() {
			first = p
		} else {
			b.head(prev).next = p
		}
		prev = p
	}
	return first
}

func (b *builder) dirent(name string, mode uint16, first ExtPtr) []byte {
	o := b.o()
	n := len(name) + 1
	t := make([]byte, direntFixed+align4(n)+statSize)
	o.PutUint16(t, direntFixed)
	t[3] = byte(n)
	o.PutUint16(t[4:], first.Logical)
	o.PutUint16(t[6:], first.Index)
	copy(t[direntFixed:], name)
	st := t[direntFixed+align4(n):]
	o.PutUint16(st, statSize)
	o.PutUint16(st[2:], mode)
	o.PutUint32(st[4:], 1000)
	o.PutUint32(st[8:], 100)
	o.PutUint32(st[12:], 1700000000)
	o.PutUint32(st[16:], 1600000000)
	return t
}

func nullPtr() ExtPtr { return ExtPtr{nullLogical, nullLogical} }

// node is a tree item for build.
type node struct {
	name     string
	mode     uint16
	content  []byte
	kids     []*node
	deleted  bool
	empty    bool   // zero-size placeholder dirent
	stub     bool   // empty dir-type extent as data (fifo)
	pre      ExtPtr // prebuilt data chain
	ptr      ExtPtr
	dataPtrs []ExtPtr
}

// build writes a subtree and returns the dirent pointer.
func (b *builder) build(n *node) ExtPtr {
	if n.empty {
		n.ptr = b.add(ExtDir, nil)
		return n.ptr
	}
	first := nullPtr()
	if n.mode&0xf000 == 0x4000 {
		var prev ExtPtr
		for i, k := range n.kids {
			p := b.build(k)
			if i == 0 {
				first = p
			} else {
				b.head(prev).next = p
			}
			prev = p
		}
	} else if len(n.content) > 0 {
		first = b.data(n.content)
	} else if !n.pre.IsNull() {
		first = n.pre
	} else if n.stub {
		first = b.add(ExtDir, nil)
	}
	n.ptr = b.add(ExtDir, b.dirent(n.name, n.mode, first))
	if n.deleted {
		b.head(n.ptr).cond = CondDeleted
		for p := first; !p.IsNull(); p = b.head(p).next {
			b.head(p).cond = CondDeleted
		}
	}
	return n.ptr
}

func (b *builder) setRoot(p ExtPtr) { b.rootPtr = p }

// bytes renders the image.
func (b *builder) bytes() []byte {
	o := b.o()
	boot := b.text(ExtPtr{1, 2})
	o.PutUint16(boot, bootInfoSize)
	boot[2], boot[3] = 3, 0
	copy(boot[4:], Signature)
	o.PutUint16(boot[12:], 0)
	o.PutUint16(boot[14:], uint16(len(b.units)))
	o.PutUint16(boot[16:], 1)
	o.PutUint16(boot[18:], uint16(b.align))
	o.PutUint16(boot[20:], b.rootPtr.Logical)
	o.PutUint16(boot[22:], b.rootPtr.Index)
	var out []byte
	for _, u := range b.units {
		for i, h := range u.heads {
			hb := u.buf[len(u.buf)-HeadSize*(i+1):][:HeadSize]
			f := uint16(0xfcff) | uint16(h.typ)<<8
			f = f&^condMask | uint16(h.cond)<<4
			if !h.unwritten {
				f &^= flagNoWrite
			}
			if i != len(u.heads)-1 {
				f &^= flagLast
			}
			next, supr := h.next, h.supr
			if next.IsNull() {
				next = nullPtr()
			} else {
				f &^= flagNoNext
			}
			if supr.IsNull() {
				supr = nullPtr()
			} else {
				f &^= flagNoSuper
			}
			for k := 0; k < 3; k++ {
				o.PutUint32(hb[4*k:], uint32(f))
			}
			for k := 12; k < 19; k++ {
				hb[k] = 0xff
			}
			raw := uint32(h.off >> b.align)
			hb[19] = byte(raw >> 16)
			o.PutUint16(hb[20:], uint16(raw))
			o.PutUint16(hb[22:], uint16(h.size))
			o.PutUint16(hb[24:], next.Logical)
			o.PutUint16(hb[26:], next.Index)
			o.PutUint16(hb[28:], supr.Logical)
			o.PutUint16(hb[30:], supr.Index)
			if !b.noECC {
				ecc := HeaderECC(hb)
				copy(hb[12:15], ecc[:])
			}
		}
		out = append(out, u.buf...)
	}
	return out
}

// inflator encodes content in blocks of blk bytes.
func inflator(content []byte, typ uint8, blk int, endMarker bool) []byte {
	le := binary.LittleEndian
	out := make([]byte, inflatorHeaderSize)
	copy(out, InflatorSignature)
	le.PutUint32(out[8:], uint32(len(content)))
	le.PutUint16(out[12:], uint16(blk))
	out[14] = typ
	var prevNext, prevU uint16
	for len(content) > 0 {
		n := min(len(content), blk)
		var c []byte
		if typ == CompressLZO {
			c = lzo.Compress(content[:n])
		} else {
			c = ucl.CompressNRV2B(content[:n])
		}
		h := make([]byte, blockHeaderSize)
		next := uint16(len(c) + blockHeaderSize)
		le.PutUint16(h, prevNext)
		le.PutUint16(h[2:], next)
		le.PutUint16(h[4:], prevU)
		le.PutUint16(h[6:], uint16(n))
		out = append(append(out, h...), c...)
		prevNext, prevU = next, uint16(n)
		content = content[n:]
	}
	if endMarker {
		h := make([]byte, blockHeaderSize)
		le.PutUint16(h, prevNext)
		le.PutUint16(h[4:], prevU)
		out = append(out, h...)
	}
	return out
}
