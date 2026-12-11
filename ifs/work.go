package ifs

import "encoding/binary"

// work is one operation's writes to the region buffer.
//
// Outside a batch it writes a private copy, so earlier views stay
// valid; inside a batch it writes the batch buffer in place and
// keeps an undo log. The image checksum sum is kept up to date.
type work struct {
	ed    *Editor
	buf   []byte // prefix + fs + post
	size  int    // image size
	sum   uint32 // word sum of fs[:size-4]
	undo  []undoRec
	track bool
	size0 int
	sum0  uint32
}

type undoRec struct {
	off    int
	old    []byte
	resize bool // old is nil; off is the old size
}

// begin starts an operation; extra is a capacity hint.
func (ed *Editor) begin(extra int) *work {
	w := &work{ed: ed, size: len(ed.fs), sum: ed.sum, size0: len(ed.fs), sum0: ed.sum}
	if ed.batch != nil {
		w.buf, w.track = ed.buf, true
		return w
	}
	// append skips zeroing the copied part.
	n := len(ed.buf)
	if extra <= 0 {
		w.buf = append([]byte(nil), ed.buf...)
	} else {
		w.buf = append(ed.buf[:n:n], make([]byte, extra)...)[:n]
	}
	return w
}

func (w *work) fs() []byte { return w.buf[w.ed.hdr : w.ed.hdr+w.size] }

// words sums the checksummed words overlapping [from, to).
func (w *work) words(from, to int) uint32 {
	from &^= 3
	lim := min(alignUp(to, 4), (w.size-4)&^3)
	if from >= lim {
		return 0
	}
	return wordSum(w.fs()[from:lim], w.ed.endian)
}

func (w *work) save(off, n int) {
	if w.track {
		w.undo = append(w.undo, undoRec{off: off, old: append([]byte(nil), w.fs()[off:off+n]...)})
	}
}

// put writes b at off inside the image.
func (w *work) put(off int, b []byte) {
	if len(b) == 0 {
		return
	}
	w.save(off, len(b))
	w.sum -= w.words(off, off+len(b))
	copy(w.fs()[off:], b)
	w.sum += w.words(off, off+len(b))
}

// zero clears n bytes at off.
func (w *work) zero(off, n int) {
	if n <= 0 {
		return
	}
	w.save(off, n)
	w.sum -= w.words(off, off+n)
	clear(w.fs()[off : off+n])
	w.sum += w.words(off, off+n)
}

func (w *work) putU32(off int, v uint32) {
	var b [4]byte
	w.ed.endian.order().PutUint32(b[:], v)
	w.put(off, b[:])
}

// resize grows the image to n zeroed bytes; the old checksum
// word becomes data and is cleared.
func (w *work) resize(n int) {
	old := w.size
	if n <= old {
		return
	}
	w.zero(old-4, 4)
	if w.track {
		w.undo = append(w.undo, undoRec{off: old, resize: true})
	}
	w.setLen(n)
	clear(w.buf[w.ed.hdr+old : w.ed.hdr+n])
	w.size = n
}

// setLen sets the image length and moves the post bytes.
func (w *work) setLen(n int) {
	hdr, post := w.ed.hdr, w.ed.post
	need := hdr + n + len(post)
	if need > cap(w.buf) {
		nb := make([]byte, need, need+need/8)
		copy(nb, w.buf[:hdr+min(n, w.size)])
		w.buf = nb
	} else {
		w.buf = w.buf[:need]
	}
	copy(w.buf[hdr+n:], post)
}

// rollback undoes a failed operation inside a batch.
func (w *work) rollback() {
	if !w.track {
		return
	}
	w.apply(w.undo)
	w.size, w.sum = w.size0, w.sum0
	w.ed.reinstall(w.buf, w.size, w.sum)
}

// apply reverts undo records, newest first.
func (w *work) apply(undo []undoRec) {
	for i := len(undo) - 1; i >= 0; i-- {
		u := undo[i]
		if u.resize {
			w.setLen(u.off)
			w.size = u.off
			continue
		}
		copy(w.fs()[u.off:], u.old)
	}
}

// fail rolls back and returns err.
func (w *work) fail(err error) error {
	w.rollback()
	return err
}

// wordSum adds the whole words of b in byte order e.
func wordSum(b []byte, e Endian) uint32 {
	var lo, hi uint64
	n := len(b) &^ 7
	if e == BigEndian {
		for i := 0; i < n; i += 8 {
			x := binary.BigEndian.Uint64(b[i:])
			lo += x & 0xffffffff
			hi += x >> 32
		}
	} else {
		for i := 0; i < n; i += 8 {
			x := binary.LittleEndian.Uint64(b[i:])
			lo += x & 0xffffffff
			hi += x >> 32
		}
	}
	s := uint32(lo + hi)
	if len(b)-n >= 4 {
		s += e.order().Uint32(b[n:])
	}
	return s
}
