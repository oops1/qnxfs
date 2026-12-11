package ifs

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Errors of the adding and moving editor operations.
var (
	ErrExists      = errors.New("entry already exists")
	ErrBadName     = errors.New("invalid entry name")
	ErrNotDir      = errors.New("not a directory")
	ErrInvalidMove = errors.New("cannot move the root or a directory into itself")
)

// RelocReserve caps the spare room of a relocated dirent table;
// the room is half the table, at least 64 bytes.
const RelocReserve = 4096

const (
	permMask  = 0o7777
	pageSize  = 4096
	maxDirent = math.MaxUint16 &^ 3
)

// NewAttrs are the attributes of a new entry.
//
// Zero fields are filled in: Mode from the most common permissions
// of same-kind siblings (files: ELF or not), else of the image, else
// 0644 file, 0755 ELF file or directory, 0777 link; UID, GID and
// Mtime from the nearest ancestor that has a dirent.
type NewAttrs struct {
	Mode     uint32 // permission bits; type bits are set
	UID, GID uint32
	Mtime    uint32
	ELF      ELFMode // files only; zero stores content as given
	ELFData  ELFData
}

// AddInfo describes an added entry.
type AddInfo struct {
	Offset, Size int    // file data, relative to the image header
	Ino          uint32 // new inode number
	DirentGrowth int    // growth of hdr_dir_size, or new table room
	Relocated    bool   // dirent table moved to the image end
	ELF          ELFReport
}

// AddFile creates a regular file; the parent directory must exist.
//
// Content is stored as given, like mkifs [+raw]: ELF files are not
// stripped or relocated, only placed at the page phase of the
// image's other ELF files.
func (ed *Editor) AddFile(path string, content []byte, a *NewAttrs) (AddInfo, error) {
	return ed.add(path, KindFile, content, "", a)
}

// Mkdir creates a directory entry; the parent must exist.
func (ed *Editor) Mkdir(path string, a *NewAttrs) (AddInfo, error) {
	return ed.add(path, KindDir, nil, "", a)
}

// AddSymlink creates a symbolic link to target.
func (ed *Editor) AddSymlink(path, target string, a *NewAttrs) (AddInfo, error) {
	if target == "" || strings.IndexByte(target, 0) >= 0 || len(target) >= math.MaxUint16 {
		return AddInfo{}, fmt.Errorf("%w: link target of %s", ErrBadName, path)
	}
	return ed.add(path, KindSymlink, nil, target, a)
}

// MkdirAll creates path and missing parents; all or nothing.
//
// Directories implied by other paths count as existing.
func (ed *Editor) MkdirAll(path string, a *NewAttrs) (int, error) {
	g := ed.startGroup()
	n, cur := 0, ""
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		cur = joinPath(cur, part)
		isDir, exists := ed.stat(cur)
		if exists && !isDir {
			g.undo()
			return 0, fmt.Errorf("%w: %s", ErrNotDir, cur)
		}
		if exists {
			continue
		}
		if _, err := ed.Mkdir(cur, a); err != nil {
			g.undo()
			return 0, err
		}
		n++
	}
	g.end()
	return n, nil
}

// Rename gives an entry a new name in the same directory.
func (ed *Editor) Rename(path, newName string) error {
	if !validName(newName) {
		return fmt.Errorf("%w: %q", ErrBadName, newName)
	}
	p := strings.Trim(path, "/")
	dir := ""
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		dir = p[:i]
	}
	return ed.Move(p, joinPath(dir, newName))
}

// Move gives an entry, and everything under it, a new path.
//
// Dirents hold full paths, so only the table is rewritten; file
// data, inode numbers and attributes do not change, so header boot
// and script references (by inode) keep working. The new parent must
// exist. Paths written in boot scripts or binaries are not updated.
// Of duplicate paths only the first, as Lookup finds it, moves.
func (ed *Editor) Move(path, newPath string) error {
	src, dst := strings.Trim(path, "/"), strings.Trim(newPath, "/")
	if src == "" {
		return ErrInvalidMove
	}
	if _, exists := ed.stat(src); !exists {
		return fmt.Errorf("%w: %s", ErrNotFound, src)
	}
	if dst == src {
		return nil
	}
	if dst == "" || strings.HasPrefix(dst, src+"/") {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidMove, src, dst)
	}
	if err := ed.checkNewPath(dst); err != nil {
		return err
	}
	byOff := ed.entriesByDirent()
	first := -1
	if e := ed.lookup(src); e != nil {
		first = e.DirentOffset
	}
	var chain [][]byte
	var moved []movedEntry
	err := ed.walkChain(func(pos int, raw []byte) error {
		e := byOff[pos]
		// Only the first of duplicate paths moves.
		if e == nil || e.Path == src && pos != first || e.Path != src && !strings.HasPrefix(e.Path, src+"/") {
			chain = append(chain, raw)
			return nil
		}
		if e.ExtattrOffset != 0 {
			return fmt.Errorf("%w: %s has extended attributes", ErrBadName, e.Path)
		}
		np := dst + e.Path[len(src):]
		d, err := ed.reDirent(e, raw, np)
		if err != nil {
			return err
		}
		moved = append(moved, movedEntry{ed.indexOf(e), np})
		chain = append(chain, d)
		return nil
	})
	if err != nil {
		return err
	}
	plan, err := ed.planTable(chain)
	if err != nil {
		return err
	}
	w := ed.begin(plan.size - len(ed.fs))
	w.putTable(plan)
	if err := ed.finish(w); err != nil {
		return err
	}
	ed.noteMove(moved)
	return nil
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func validName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.ContainsAny(n, "/\x00")
}

// stat reports whether p exists, explicitly or implied, and is a dir.
func (ed *Editor) stat(p string) (isDir, exists bool) {
	if p == "" {
		return true, true
	}
	if e := ed.lookup(p); e != nil {
		return e.Kind == KindDir, true
	}
	for i := range ed.view.Entries {
		if strings.HasPrefix(ed.view.Entries[i].Path, p+"/") {
			return true, true
		}
	}
	return false, false
}

// checkNewPath validates a path that is about to be created.
func (ed *Editor) checkNewPath(p string) error {
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if !validName(part) {
			return fmt.Errorf("%w: %q", ErrBadName, p)
		}
	}
	if _, exists := ed.stat(p); exists {
		return fmt.Errorf("%w: %s", ErrExists, p)
	}
	parent := strings.Join(parts[:len(parts)-1], "/")
	isDir, exists := ed.stat(parent)
	switch {
	case !exists:
		return fmt.Errorf("%w: %s", ErrNotFound, parent)
	case !isDir:
		return fmt.Errorf("%w: %s", ErrNotDir, parent)
	}
	return nil
}

func (ed *Editor) entriesByDirent() map[int]*Entry {
	m := make(map[int]*Entry, len(ed.view.Entries))
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		m[e.DirentOffset] = e
	}
	return m
}

// walkChain visits each raw dirent of the table in order.
func (ed *Editor) walkChain(fn func(pos int, raw []byte) error) error {
	h := ed.view.Header
	o := ed.endian.order()
	for pos := h.DirOffset; ; {
		if pos+2 > h.HdrDirSize {
			return ErrUnterminatedDirents
		}
		size := int(o.Uint16(ed.fs[pos:]))
		if size == 0 {
			return nil
		}
		if err := fn(pos, ed.fs[pos:pos+size]); err != nil {
			return err
		}
		pos += size
	}
}

// chainEndOf returns the table end including the terminator.
func (ed *Editor) chainEndOf() int {
	end := ed.view.Header.DirOffset
	ed.walkChain(func(pos int, raw []byte) error {
		end = pos + len(raw)
		return nil
	})
	return end + 2
}

// dirent builds a dirent with the given fixed tail and names.
func (ed *Editor) dirent(head []byte, ino, mode uint32, a NewAttrs, path, target string, kind EntryKind) ([]byte, error) {
	o := ed.endian.order()
	b := make([]byte, attrSize, 64+len(path)+len(target))
	o.PutUint32(b[4:], ino)
	o.PutUint32(b[8:], mode)
	o.PutUint32(b[12:], a.GID)
	o.PutUint32(b[16:], a.UID)
	o.PutUint32(b[20:], a.Mtime)
	b = append(b, head...)
	b = append(append(b, path...), 0)
	if kind == KindSymlink {
		o.PutUint16(b[attrSize:], uint16(len(path)+1))
		o.PutUint16(b[attrSize+2:], uint16(len(target)))
		b = append(append(b, target...), 0)
	}
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	if len(b) > maxDirent {
		return nil, fmt.Errorf("%w: path too long: %s", ErrBadName, path)
	}
	o.PutUint16(b, uint16(len(b)))
	return b, nil
}

// reDirent copies raw with a new path.
func (ed *Editor) reDirent(e *Entry, raw []byte, path string) ([]byte, error) {
	a := NewAttrs{Mode: e.Mode, UID: e.UID, GID: e.GID, Mtime: e.Mtime}
	switch e.Kind {
	case KindFile:
		return ed.dirent(raw[attrSize:fileDirentFixed], e.Ino, e.Mode, a, path, "", e.Kind)
	case KindDir:
		return ed.dirent(nil, e.Ino, e.Mode, a, path, "", e.Kind)
	case KindSymlink:
		return ed.dirent(make([]byte, 4), e.Ino, e.Mode, a, path, string(e.RawTarget), e.Kind)
	}
	return ed.dirent(raw[attrSize:deviceDirentFixed], e.Ino, e.Mode, a, path, "", e.Kind)
}

// tableRoomEnd is the first file byte after the table, or -1.
func (ed *Editor) tableRoomEnd() int {
	h := ed.view.Header
	end := -1
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind == KindFile && e.Size > 0 && e.Offset+e.Size > h.DirOffset && (end < 0 || e.Offset < end) {
			end = max(e.Offset, h.DirOffset)
		}
	}
	return end
}

// tablePlan is where a new dirent table goes.
type tablePlan struct {
	tbl                  []byte
	dirOff, hdrDir, size int
	clearFrom, clearTo   int
	growth               int
	relocated            bool
}

// planTable places chain as the dirent table.
//
// The table grows in place up to the first file data after it;
// otherwise it moves to the image end with some spare room.
// File data never moves.
func (ed *Editor) planTable(chain [][]byte) (tablePlan, error) {
	h := ed.view.Header
	var p tablePlan
	for _, d := range chain {
		p.tbl = append(p.tbl, d...)
	}
	need := len(p.tbl) + 4
	oldEnd := ed.chainEndOf()
	room := ed.tableRoomEnd()
	p.size, p.dirOff, p.hdrDir = len(ed.fs), h.DirOffset, h.HdrDirSize
	p.clearFrom = h.DirOffset
	switch {
	case room < 0 || p.dirOff+need <= room:
		end := alignUp(p.dirOff+need, 4)
		p.size = max(p.size, end+4)
		p.clearTo = max(oldEnd, p.dirOff+need)
		p.hdrDir = max(p.hdrDir, end)
		p.growth = p.hdrDir - h.HdrDirSize
	default:
		p.clearTo = max(oldEnd, min(p.hdrDir, room))
		p.dirOff = alignUp(len(ed.fs)-4, 4)
		p.hdrDir = p.dirOff + alignUp(need, 4) + min(RelocReserve, max(64, alignUp(len(p.tbl)/2, 4)))
		p.size = p.hdrDir + 4
		p.growth, p.relocated = p.hdrDir-p.dirOff, true
	}
	if p.size > math.MaxUint32 {
		return p, ErrTooLarge
	}
	return p, nil
}

// putTable writes a planned table.
func (w *work) putTable(p tablePlan) {
	w.resize(p.size)
	w.zero(p.clearFrom, p.clearTo-p.clearFrom)
	w.put(p.dirOff, p.tbl)
	w.putU32(8, uint32(w.size))
	w.putU32(12, uint32(p.hdrDir))
	w.putU32(16, uint32(p.dirOff))
}

func isELF(b []byte) bool { return len(b) >= 4 && string(b[:4]) == "\x7fELF" }

// elfPhase is the most common page offset of ELF file data.
func (ed *Editor) elfPhase() int {
	count := map[int]int{}
	best, bestN := 0, 0
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind != KindFile || e.Size < 4 {
			continue
		}
		if b, ok := ed.view.FileBytes(e); ok && isELF(b) {
			p := e.Offset % pageSize
			count[p]++
			if count[p] > bestN {
				best, bestN = p, count[p]
			}
		}
	}
	return best
}

// dataOffset places content at or after base.
func (ed *Editor) dataOffset(base int, content []byte) int {
	if !isELF(content) {
		return alignUp(base, 4)
	}
	phase := ed.elfPhase()
	off := base - base%pageSize + phase
	if off < base {
		off += pageSize
	}
	return off
}

// parentOf returns the nearest ancestor that has a dirent.
func (ed *Editor) parentOf(p string) *Entry {
	for {
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			p = ""
		} else {
			p = p[:i]
		}
		if e := ed.lookup(p); e != nil && e.Kind == KindDir {
			return e
		}
		if p == "" {
			return nil
		}
	}
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// attrsFor fills defaults for a new entry.
func (ed *Editor) attrsFor(p string, kind EntryKind, elf bool, a *NewAttrs) NewAttrs {
	var r NewAttrs
	if a != nil {
		r = *a
	}
	r.Mode &= permMask
	same := func(e *Entry) bool {
		if e.Kind != kind || e.Path == "" {
			return false
		}
		if kind != KindFile {
			return true
		}
		b, _ := ed.view.FileBytes(e)
		return isELF(b) == elf
	}
	if r.Mode == 0 {
		r.Mode = ed.commonMode(func(e *Entry) bool { return dirOf(e.Path) == dirOf(p) && same(e) })
	}
	if r.Mode == 0 {
		r.Mode = ed.commonMode(same)
	}
	if r.Mode == 0 {
		switch {
		case kind == KindSymlink:
			r.Mode = 0o777
		case kind == KindDir || elf:
			r.Mode = 0o755
		default:
			r.Mode = 0o644
		}
	}
	parent := ed.parentOf(p)
	if parent != nil {
		if r.UID == 0 {
			r.UID = parent.UID
		}
		if r.GID == 0 {
			r.GID = parent.GID
		}
	}
	if r.Mtime == 0 && parent != nil {
		r.Mtime = parent.Mtime
	}
	if r.Mtime == 0 {
		count := map[uint32]int{}
		for i := range ed.view.Entries {
			m := ed.view.Entries[i].Mtime
			count[m]++
			if count[m] > count[r.Mtime] {
				r.Mtime = m
			}
		}
	}
	return r
}

func (ed *Editor) commonMode(match func(*Entry) bool) uint32 {
	count := map[uint32]int{}
	best := uint32(0)
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if !match(e) {
			continue
		}
		m := e.Mode & permMask
		count[m]++
		if count[m] > count[best] || count[m] == count[best] && m < best {
			best = m
		}
	}
	return best
}

func (ed *Editor) nextIno() (uint32, error) {
	var hi uint32
	for i := range ed.view.Entries {
		hi = max(hi, ed.view.Entries[i].Ino&inoNumberMask)
	}
	if hi >= inoNumberMask {
		return 0, ErrTooLarge
	}
	return hi + 1, nil
}

var typeBits = map[EntryKind]uint32{KindFile: SIfreg, KindDir: SIfdir, KindSymlink: SIflnk}

// add appends one dirent and, for files, the data.
func (ed *Editor) add(path string, kind EntryKind, content []byte, target string, a *NewAttrs) (AddInfo, error) {
	p := strings.Trim(path, "/")
	if p == "" {
		return AddInfo{}, fmt.Errorf("%w: empty path", ErrBadName)
	}
	if err := ed.checkNewPath(p); err != nil {
		return AddInfo{}, err
	}
	if len(content) > math.MaxUint32 {
		return AddInfo{}, ErrTooLarge
	}
	ino, err := ed.nextIno()
	if err != nil {
		return AddInfo{}, err
	}
	var ep *elfPlan
	var rep ELFReport
	if kind == KindFile && a != nil {
		if ep, rep, err = ed.elfPlanFor(content, a.ELF, a.ELFData); err != nil {
			return AddInfo{ELF: rep}, err
		}
	}
	at := ed.attrsFor(p, kind, isELF(content), a)
	if ep != nil {
		content = ep.pre
		ino, at.Mode = ep.ino(ino), ep.mode(at.Mode)
	}
	var head []byte
	switch kind {
	case KindFile:
		head = make([]byte, 8)
	case KindSymlink:
		head = make([]byte, 4)
	}
	d, err := ed.dirent(head, ino, typeBits[kind]|at.Mode, at, p, target, kind)
	if err != nil {
		return AddInfo{}, err
	}
	var chain [][]byte
	if err := ed.walkChain(func(_ int, raw []byte) error {
		chain = append(chain, raw)
		return nil
	}); err != nil {
		return AddInfo{}, err
	}
	at0 := 0
	for _, c := range chain {
		at0 += len(c)
	}
	chain = append(chain, d)

	plan, err := ed.planTable(chain)
	if err != nil {
		return AddInfo{}, err
	}
	info := AddInfo{Ino: ino, Size: len(content), DirentGrowth: plan.growth, Relocated: plan.relocated, ELF: rep}
	size := plan.size
	if kind == KindFile {
		info.Offset = size - 4
		if len(content) > 0 {
			info.Offset = ed.dataOffset(size-4, content)
			if ep != nil {
				info.Offset = ep.offset(size - 4)
				if content, err = ep.process(info.Offset); err != nil {
					return AddInfo{ELF: ep.report}, err
				}
				info.ELF = ep.report
			}
			size = alignUp(info.Offset+len(content), 4) + 4
			if size > math.MaxUint32 {
				return AddInfo{}, ErrTooLarge
			}
		}
	}
	w := ed.begin(size - len(ed.fs))
	w.putTable(plan)
	if kind == KindFile {
		w.resize(size)
		w.put(info.Offset, content)
		w.putU32(8, uint32(size))
		w.putU32(plan.dirOff+at0+direntOffsetField, uint32(info.Offset))
		w.putU32(plan.dirOff+at0+direntSizeField, uint32(len(content)))
	}
	if err := ed.finish(w); err != nil {
		return AddInfo{}, err
	}
	ed.noteAdd(expected{path: p, kind: kind, ino: ino, mode: typeBits[kind] | at.Mode, uid: at.UID, gid: at.GID,
		mtime: at.Mtime, target: target, offset: info.Offset, size: len(content)}, content)
	return info, nil
}
