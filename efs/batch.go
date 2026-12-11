package efs

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// batchState is the expected result of a running batch.
type batchState struct {
	data0     []byte
	img0      *Image
	dirty0    bool
	origin    map[string]string    // current path -> path at start
	relink    map[string]bool      // start paths with a new dirent
	expect    map[string]*expected // entries written in the batch
	clearing  bool                 // only bits cleared so far
	compacted bool
}

// expected is the state an operation left an entry in.
type expected struct {
	kind                   Kind
	mode, uid, gid, mt, ct uint32
	sum                    [32]byte
	relinked               bool
}

// batchVerifyHook injects verification faults in tests.
var batchVerifyHook func(*Image) error

// Batch runs fn as one atomic edit; verification of the whole
// image is done once at the end. On any error (from fn or from
// verification) the editor is restored to its state before the
// batch.
//
// Inside fn every method behaves as usual and sees earlier
// operations, but the whole-image checks of each operation are
// replaced by one final check: Check, every untouched entry equal
// to its state before the batch (metadata, extents, content), every
// written entry equal to what its last operation set, and, unless
// something was rewritten or compacted, only cleared bits. A failed
// operation leaves earlier ones in place; return its error from fn
// to undo the whole batch. A nested Batch only runs its fn: the
// outermost one owns rollback and verification. Images obtained by
// Image inside fn are valid until the next operation. Not safe for
// concurrent use.
func (ed *Editor) Batch(fn func() error) error {
	if ed.batch != nil {
		return fn()
	}
	if err := ed.img.Check(); err != nil {
		return fmt.Errorf("before batch: %w", err)
	}
	b := &batchState{data0: ed.data, img0: ed.img, dirty0: ed.dirty, clearing: true,
		origin: map[string]string{}, relink: map[string]bool{}, expect: map[string]*expected{}}
	for i := range ed.img.Entries {
		p := ed.img.Entries[i].Path
		b.origin[p] = p
	}
	// Writes go in place into a private copy.
	buf := slices.Clone(ed.data)
	ni, err := Parse(buf)
	if err != nil {
		return err
	}
	ed.adopt(buf, ni)
	ed.dirty = b.dirty0
	ed.batch = b
	err = fn()
	ed.batch = nil
	if err == nil {
		err = b.verify(ed)
	}
	if err != nil {
		ed.data, ed.img, ed.dirty = b.data0, b.img0, b.dirty0
		return err
	}
	return nil
}

// under reports whether p is root or below it.
func under(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

func (b *batchState) added(path string, k Kind, a NewAttrs, content []byte) {
	if b == nil {
		return
	}
	delete(b.origin, path)
	b.expect[path] = &expected{kind: k, mode: a.Mode, uid: a.UID, gid: a.GID, mt: a.Mtime, ct: a.Ctime,
		sum: sha256.Sum256(content), relinked: true}
}

func (b *batchState) replaced(ed *Editor, path string, content []byte) {
	if b == nil {
		return
	}
	b.clearing = false
	if x := b.expect[path]; x != nil {
		x.sum = sha256.Sum256(content)
		return
	}
	s, _ := lookup(b.img0, b.origin[path])
	delete(b.origin, path)
	b.expect[path] = &expected{kind: s.Kind, mode: s.Mode, uid: s.UID, gid: s.GID, mt: s.Mtime, ct: s.Ctime,
		sum: sha256.Sum256(content), relinked: b.relink[s.Path]}
}

func (b *batchState) removed(path string) {
	if b == nil {
		return
	}
	for p := range b.origin {
		if under(p, path) {
			delete(b.origin, p)
		}
	}
	for p := range b.expect {
		if under(p, path) {
			delete(b.expect, p)
		}
	}
}

func (b *batchState) moved(from, to string) {
	if b == nil {
		return
	}
	if s, ok := b.origin[from]; ok {
		b.relink[s] = true
	}
	if x := b.expect[from]; x != nil {
		x.relinked = true
	}
	org, exp := map[string]string{}, map[string]*expected{}
	for p, s := range b.origin {
		if under(p, from) {
			p = to + p[len(from):]
		}
		org[p] = s
	}
	for p, x := range b.expect {
		if under(p, from) {
			p = to + p[len(from):]
		}
		exp[p] = x
	}
	b.origin, b.expect = org, exp
}

func (b *batchState) compact() {
	if b != nil {
		b.compacted, b.clearing = true, false
	}
}

// verify checks the final image against the batch model.
func (b *batchState) verify(ed *Editor) error {
	fail := func(f string, a ...any) error {
		return fmt.Errorf("batch verification failed, batch undone: %s", fmt.Sprintf(f, a...))
	}
	ni, err := Parse(ed.data)
	if err != nil {
		return fail("re-parse: %v", err)
	}
	if err := ni.Check(); err != nil {
		return fail("%v", err)
	}
	if batchVerifyHook != nil {
		if err := batchVerifyHook(ni); err != nil {
			return fail("%v", err)
		}
	}
	ra, rb := b.img0.Root, ni.Root
	if sameFirst(&ra, &rb) {
		rb.First = ra.First
	}
	if !sameEntry(&ra, &rb) {
		return fail("root changed")
	}
	if len(ni.Entries) != len(b.origin)+len(b.expect) {
		return fail("%d entries, expected %d", len(ni.Entries), len(b.origin)+len(b.expect))
	}
	for i := range ni.Entries {
		y := &ni.Entries[i]
		if s, ok := b.origin[y.Path]; ok {
			x, _ := lookup(b.img0, s)
			if err := b.sameOrigin(x, y, b.img0, ni); err != nil {
				return fail("/%s: %v", y.Path, err)
			}
			continue
		}
		e := b.expect[y.Path]
		if e == nil {
			return fail("unexpected entry /%s", y.Path)
		}
		c, err := ni.ReadFile(y)
		if y.Kind == KindDir {
			c, err = nil, nil
		}
		if err != nil || y.Kind != e.kind || y.Mode != e.mode || y.UID != e.uid || y.GID != e.gid ||
			y.Mtime != e.mt || y.Ctime != e.ct || sha256.Sum256(c) != e.sum {
			return fail("/%s does not hold what its last operation wrote", y.Path)
		}
	}
	if b.clearing {
		for _, u := range ni.Units {
			a, c := b.data0[u.Offset:u.Offset+u.Size], ed.data[u.Offset:u.Offset+u.Size]
			if bytes.Equal(a, c) {
				continue
			}
			for i := range a {
				if c[i]&^a[i] != 0 {
					return fail("byte %#x: bits set, not only cleared", u.Offset+i)
				}
			}
		}
	}
	ed.adopt(ed.data, ni)
	return nil
}

// sameOrigin compares an untouched entry with its start state.
func (b *batchState) sameOrigin(x, y *Entry, a, n *Image) error {
	same := x.Kind == y.Kind && x.Mode == y.Mode && x.UID == y.UID && x.GID == y.GID &&
		x.Mtime == y.Mtime && x.Ctime == y.Ctime && x.Moves == y.Moves && x.Size == y.Size &&
		x.Target == y.Target && x.Compressed == y.Compressed && len(x.Extents) == len(y.Extents)
	same = same && sameFirst(x, y)
	if !b.relink[x.Path] {
		same = same && x.Dirent == y.Dirent && x.Current == y.Current
	}
	if !same {
		return errors.New("metadata changed")
	}
	for i := range x.Extents {
		p, q := x.Extents[i], y.Extents[i]
		if p.Ptr != q.Ptr || p.Size != q.Size || p.Offset != q.Offset && !b.compacted {
			return errors.New("extents changed")
		}
	}
	if x.Kind != KindDir {
		c, err1 := a.ReadFileRaw(x)
		d, err2 := n.ReadFileRaw(y)
		if err1 != nil || err2 != nil || !bytes.Equal(c, d) {
			return errors.New("content changed")
		}
	}
	return nil
}
