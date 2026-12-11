package ifs

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
)

// batchState is the expected result of a running batch.
type batchState struct {
	snap  editorSnap
	start *Image
	want  []expected // in chain order, like Image.Entries
}

// expected is the state an entry should have.
type expected struct {
	path                       string
	kind                       EntryKind
	ino, mode, uid, gid, mtime uint32
	dev, rdev                  uint32
	target                     string
	offset, size               int
	startOff                   int // >= 0: data equal to the start image's there
	sum                        [32]byte
}

// editorSnap is everything an operation or batch may change.
type editorSnap struct {
	buf       []byte
	size      int
	sum       uint32
	view      *Image
	enc       *encoded
	dirty     bool
	markDirty bool
	startup   StartupHeader
}

func (ed *Editor) snapshot() editorSnap {
	return editorSnap{ed.buf, len(ed.fs), ed.sum, ed.view, ed.enc, ed.dirty, ed.markDirty, ed.startup}
}

func (ed *Editor) restore(s editorSnap) {
	ed.buf, ed.fs, ed.sum = s.buf, s.buf[ed.hdr:ed.hdr+s.size], s.sum
	ed.view, ed.enc, ed.dirty, ed.markDirty, ed.startup = s.view, s.enc, s.dirty, s.markDirty, s.startup
}

// batchVerifyHook injects verification faults in tests.
var batchVerifyHook func(*Image) error

// Batch runs fn as one atomic edit; whole-image verification
// happens once at the end. On any error (from fn or from
// verification) the editor is restored to its state before the
// batch.
//
// Inside fn every method behaves as usual and sees earlier
// operations, but writes go in place into one private copy of the
// filesystem instead of a new copy per operation. At the end the
// image is parsed again and checked: header references, checksum,
// every entry not touched by the batch equal to its state before it
// (path after renames, kind, attributes, offset, size, content),
// every touched entry equal to what its last operation set. For a
// bounded image the encoded size is checked too (ErrNoSpace). A
// failed operation leaves earlier ones in place; return its error
// from fn to undo the whole batch. A nested Batch only runs its fn:
// the outermost one owns rollback and verification. Images and
// entries obtained inside fn are valid until the next operation.
// Not safe for concurrent use.
func (ed *Editor) Batch(fn func() error) error {
	if ed.batch != nil {
		return fn()
	}
	b := &batchState{snap: ed.snapshot(), start: ed.view}
	for i := range ed.view.Entries {
		b.want = append(b.want, expectedOf(&ed.view.Entries[i]))
	}
	buf := make([]byte, len(ed.buf), len(ed.buf)+len(ed.buf)/16+1<<16)
	copy(buf, ed.buf)
	ed.reinstall(buf, len(ed.fs), ed.sum)
	ed.batch = b
	err := fn()
	ed.batch, ed.group = nil, nil
	if err == nil {
		err = b.verify(ed)
	}
	if err == nil {
		err = ed.fitErr()
	}
	if err != nil {
		ed.restore(b.snap)
		return err
	}
	return nil
}

func expectedOf(e *Entry) expected {
	x := expected{path: e.Path, kind: e.Kind, ino: e.Ino, mode: e.Mode, uid: e.UID, gid: e.GID,
		mtime: e.Mtime, dev: e.Dev, rdev: e.Rdev, target: e.Target, offset: e.Offset, size: e.Size, startOff: -1}
	if e.Kind == KindFile {
		x.startOff = e.Offset
	}
	return x
}

// fitErr reports a bounded image that no longer fits.
func (ed *Editor) fitErr() error {
	if !ed.Dirty() {
		return nil
	}
	s, bounded := ed.Slack()
	if !bounded || s >= 0 {
		return nil
	}
	n, err := ed.StoredSize()
	if err != nil {
		return err
	}
	g := n - ed.startup.StoredSize
	return &NoSpaceError{Need: g, Available: s + g}
}

// verify checks the final image against the batch model.
func (b *batchState) verify(ed *Editor) error {
	bad := func(f string, a ...any) error {
		return fmt.Errorf("batch verification: "+f, a...)
	}
	parts, err := filesystemParts(ed.buf, ed.hdr, ed.limits)
	if err != nil {
		return bad("%v", err)
	}
	h, sh := parts.header, b.start.Header
	fs := ed.buf[ed.hdr : ed.hdr+h.ImageSize]
	switch {
	case h.ImageSize != len(ed.fs):
		return bad("image_size %d, have %d bytes", h.ImageSize, len(ed.fs))
	case h.BootIno != sh.BootIno || h.ScriptIno != sh.ScriptIno || h.ChainPaddr != sh.ChainPaddr ||
		h.Flags != sh.Flags || !bytes.Equal(h.RawMountpoint, sh.RawMountpoint):
		return bad("header references changed")
	case ed.endian.order().Uint32(fs[len(fs)-4:]) != ChecksumRegion(fs[:len(fs)-4], ed.endian):
		return bad("image checksum")
	case len(parts.omitted) != len(b.start.Omitted):
		return bad("%d omitted dirents, had %d", len(parts.omitted), len(b.start.Omitted))
	case len(parts.entries) != len(b.want):
		return bad("%d entries, want %d", len(parts.entries), len(b.want))
	}
	for i := range parts.entries {
		e, w := &parts.entries[i], &b.want[i]
		if e.Path != w.path || e.Kind != w.kind || e.Ino != w.ino || e.Mode != w.mode || e.UID != w.uid ||
			e.GID != w.gid || e.Mtime != w.mtime || e.Dev != w.dev || e.Rdev != w.rdev || e.Target != w.target {
			return bad("entry %q differs", w.path)
		}
		if w.kind != KindFile {
			continue
		}
		if e.Offset != w.offset || e.Size != w.size || e.Offset+e.Size > len(fs) {
			return bad("%s: extent %#x+%d, want %#x+%d", w.path, e.Offset, e.Size, w.offset, w.size)
		}
		got := fs[e.Offset : e.Offset+e.Size]
		if w.startOff >= 0 {
			o := b.start.HeaderOffset + w.startOff
			if !bytes.Equal(got, b.start.Filesystem[o:o+w.size]) {
				return bad("%s: content changed", w.path)
			}
		} else if sha256.Sum256(got) != w.sum {
			return bad("%s: content differs", w.path)
		}
	}
	if batchVerifyHook != nil {
		return batchVerifyHook(ed.view)
	}
	return nil
}

func (ed *Editor) indexOf(e *Entry) int {
	for i := range ed.view.Entries {
		if &ed.view.Entries[i] == e {
			return i
		}
	}
	return -1
}

func (ed *Editor) indexes(set map[int]bool) []int {
	var out []int
	for i := range ed.view.Entries {
		if set[ed.view.Entries[i].DirentOffset] {
			out = append(out, i)
		}
	}
	return out
}

// noteAdd records a new last entry.
func (ed *Editor) noteAdd(x expected, content []byte) {
	if ed.batch == nil {
		return
	}
	x.startOff = -1
	x.sum = sha256.Sum256(content)
	ed.batch.want = append(ed.batch.want, x)
}

func (ed *Editor) noteReplace(i int, content []byte, off int, ino, mode uint32) {
	if ed.batch == nil {
		return
	}
	w := &ed.batch.want[i]
	w.offset, w.size, w.startOff, w.sum = off, len(content), -1, sha256.Sum256(content)
	w.ino, w.mode = ino, mode
}

func (ed *Editor) noteRemove(idx []int) {
	if ed.batch == nil {
		return
	}
	for k := len(idx) - 1; k >= 0; k-- {
		ed.batch.want = slices.Delete(ed.batch.want, idx[k], idx[k]+1)
	}
}

type movedEntry struct {
	index int
	path  string
}

func (ed *Editor) noteMove(moved []movedEntry) {
	if ed.batch == nil {
		return
	}
	for _, m := range moved {
		ed.batch.want[m.index].path = m.path
	}
}

// groupRec is the undo log of one finished operation.
type groupRec struct {
	undo  []undoRec
	size0 int
	sum0  uint32
}

// opGroup makes several operations one.
type opGroup struct {
	ed   *Editor
	snap editorSnap
	want []expected
	recs []groupRec
	prev *[]groupRec
}

func (ed *Editor) startGroup() *opGroup {
	g := &opGroup{ed: ed, snap: ed.snapshot(), prev: ed.group}
	if ed.batch != nil {
		g.want = slices.Clone(ed.batch.want)
		ed.group = &g.recs
	}
	return g
}

func (g *opGroup) end() {
	g.ed.group = g.prev
	if g.prev != nil {
		*g.prev = append(*g.prev, g.recs...)
	}
}

// undo reverts every operation of the group.
func (g *opGroup) undo() {
	ed := g.ed
	ed.group = g.prev
	if ed.batch == nil {
		ed.restore(g.snap)
		return
	}
	if len(g.recs) == 0 {
		return
	}
	w := &work{ed: ed, buf: ed.buf, size: len(ed.fs)}
	for i := len(g.recs) - 1; i >= 0; i-- {
		w.apply(g.recs[i].undo)
	}
	ed.reinstall(w.buf, g.recs[0].size0, g.recs[0].sum0)
	ed.dirty, ed.enc = g.snap.dirty, g.snap.enc
	ed.batch.want = g.want
}
