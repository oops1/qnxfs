package main

import (
	"errors"
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// opInfo — итог одной правки записи.
type opInfo struct {
	Compacted bool // EFS: image compacted first
	Relocated bool // IFS: dirent table moved to the end
	ELF       qnxifs.ELFReport
}

// fileOpts — как записать файл.
type fileOpts struct {
	Compress bool           // EFS: UCL if smaller
	ELF      qnxifs.ELFMode // IFS: ELF processing
}

// isELF — содержимое начинается с сигнатуры ELF.
func isELF(b []byte) bool { return len(b) >= 4 && string(b[:4]) == "\x7fELF" }

// elfModeFor: не-ELF всегда как есть.
func elfModeFor(data []byte, m qnxifs.ELFMode) qnxifs.ELFMode {
	if !isELF(data) {
		return qnxifs.ELFRaw
	}
	return m
}

// entryOps — правка записей; одна реализация на формат.
type entryOps interface {
	stat(p string) (efs.Kind, bool)
	addFile(p string, data []byte, mtime uint32, o fileOpts) (opInfo, error)
	mkdir(p string, mtime uint32) (opInfo, error)
	symlink(p, target string, mtime uint32) (opInfo, error)
	replace(p string, data []byte, o fileOpts) (opInfo, error)
	move(p, newPath string) (opInfo, error)
	atomic(fn func() error) error // all or nothing
	done()                        // refresh the model after a change
}

// ops — правка записей документа или причина отказа.
func (d *Document) ops() (entryOps, error) {
	switch {
	case d.IsEFS() && d.eed != nil:
		return efsOps{d}, nil
	case d.IsEFS():
		return nil, Errf("err.efsLocked", d.eedErr)
	case d.ed != nil:
		return ifsOps{d}, nil
	}
	return nil, Errf("err.ro", d.ReadOnly)
}

// entryPath — путь записи для библиотеки.
func (d *Document) entryPath(n *Node) (string, error) {
	if d.IsEFS() {
		return d.efsPath(n)
	}
	if n == nil {
		return "", qnxifs.ErrNotFound
	}
	if n.Entry != nil {
		return n.Entry.Path, nil
	}
	return n.Path, nil
}

// MoveEntry переносит или переименовывает n в newPath.
func (d *Document) MoveEntry(n *Node, newPath string) (info opInfo, err error) {
	ops, err := d.ops()
	if err != nil {
		return info, err
	}
	p, err := d.entryPath(n)
	if err != nil || strings.Trim(newPath, "/") == strings.Trim(p, "/") {
		return info, err
	}
	err = ops.atomic(func() error {
		info, err = ops.move(p, newPath)
		return err
	})
	if err == nil {
		ops.done()
	}
	return info, err
}

// MoveEntryEx — перенос IFS с правкой ссылок сценариев.
func (d *Document) MoveEntryEx(n *Node, newPath string, o qnxifs.RenameOptions) (info opInfo, refs []qnxifs.PathRef, err error) {
	if d.IsEFS() {
		info, err = d.MoveEntry(n, newPath)
		return info, nil, err
	}
	ops, err := d.ops()
	if err != nil {
		return info, nil, err
	}
	p, err := d.entryPath(n)
	if err != nil || strings.Trim(newPath, "/") == strings.Trim(p, "/") {
		return info, nil, err
	}
	err = ops.atomic(func() error {
		refs, err = d.ed.MoveEx(p, newPath, o)
		return err
	})
	if err != nil {
		return info, nil, err
	}
	ops.done()
	return info, refs, nil
}

// recovered turns a panic into an error.
func recovered(err *error) {
	if r := recover(); r != nil {
		*err = Errf("err.editorPanic", r)
	}
}

// ─── EFS ────────────────────────────────────────────────────────────────────

type efsOps struct{ d *Document }

func (o efsOps) stat(p string) (efs.Kind, bool) {
	e, ok := o.d.eed.Lookup(p)
	if !ok {
		return 0, false
	}
	return e.Kind, true
}

func (o efsOps) addFile(p string, data []byte, mtime uint32, fo fileOpts) (opInfo, error) {
	info, err := o.d.eed.AddFile(p, data, &efs.NewAttrs{Mtime: mtime, Ctime: mtime, Compress: fo.Compress})
	return opInfo{Compacted: info.Compacted}, err
}

func (o efsOps) mkdir(p string, mtime uint32) (opInfo, error) {
	info, err := o.d.eed.Mkdir(p, &efs.NewAttrs{Mtime: mtime, Ctime: mtime})
	return opInfo{Compacted: info.Compacted}, err
}

func (o efsOps) symlink(p, target string, mtime uint32) (opInfo, error) {
	info, err := o.d.eed.AddSymlink(p, target, &efs.NewAttrs{Mtime: mtime, Ctime: mtime})
	return opInfo{Compacted: info.Compacted}, err
}

func (o efsOps) replace(p string, data []byte, _ fileOpts) (opInfo, error) {
	info, err := o.d.eed.Replace(p, data)
	return opInfo{Compacted: info.Compacted}, err
}

func (o efsOps) move(p, newPath string) (opInfo, error) {
	info, err := o.d.eed.Move(p, newPath)
	return opInfo{Compacted: info.Compacted}, err
}

func (o efsOps) atomic(fn func() error) error {
	return o.d.eed.Batch(func() (err error) {
		defer recovered(&err)
		return fn()
	})
}

func (o efsOps) done() {
	d := o.d
	if !d.eed.Dirty() {
		return
	}
	d.modified = true
	d.container = d.eed.Bytes()
	d.setEFSImage(d.eed.Image())
}

// ─── IFS ────────────────────────────────────────────────────────────────────

type ifsOps struct{ d *Document }

// ifsKind — вид записи IFS в терминах пакета.
func ifsKind(k qnxifs.EntryKind) efs.Kind {
	switch k {
	case qnxifs.KindDir:
		return efs.KindDir
	case qnxifs.KindFile:
		return efs.KindFile
	case qnxifs.KindSymlink:
		return efs.KindSymlink
	}
	return efs.KindUnknown
}

// stat: подразумеваемые каталоги тоже существуют.
func (o ifsOps) stat(p string) (efs.Kind, bool) {
	p = strings.Trim(p, "/")
	if p == "" {
		return efs.KindDir, true
	}
	if e, ok := o.d.ed.Lookup(p); ok {
		return ifsKind(e.Kind), true
	}
	for _, e := range o.d.ed.Image().Entries {
		if strings.HasPrefix(e.Path, p+"/") {
			return efs.KindDir, true
		}
	}
	return 0, false
}

func (o ifsOps) addFile(p string, data []byte, mtime uint32, fo fileOpts) (opInfo, error) {
	info, err := o.d.ed.AddFile(p, data, &qnxifs.NewAttrs{Mtime: mtime, ELF: elfModeFor(data, fo.ELF)})
	return opInfo{Relocated: info.Relocated, ELF: info.ELF}, err
}

func (o ifsOps) mkdir(p string, mtime uint32) (opInfo, error) {
	info, err := o.d.ed.Mkdir(p, &qnxifs.NewAttrs{Mtime: mtime})
	return opInfo{Relocated: info.Relocated}, err
}

func (o ifsOps) symlink(p, target string, mtime uint32) (opInfo, error) {
	info, err := o.d.ed.AddSymlink(p, target, &qnxifs.NewAttrs{Mtime: mtime})
	return opInfo{Relocated: info.Relocated}, err
}

func (o ifsOps) replace(p string, data []byte, fo fileOpts) (opInfo, error) {
	info, err := o.d.ed.ReplaceWith(p, data, qnxifs.ReplaceOptions{ELF: elfModeFor(data, fo.ELF)})
	return opInfo{ELF: info.ELF}, err
}

func (o ifsOps) move(p, newPath string) (opInfo, error) {
	return opInfo{}, o.d.ed.Move(p, newPath)
}

// IFSNoSpace — образ перестал помещаться перед следующим.
type IFSNoSpace struct {
	Grow, Avail int // growth and padding, from the library
	Err         error
}

func (e *IFSNoSpace) Error() string {
	return Tf("ifs.noSpace", FormatSize(e.Grow), FormatSize(e.Avail), FormatSize(e.Grow-e.Avail))
}

func (e *IFSNoSpace) Unwrap() error { return e.Err }

// ifsNoSpace adds the numbers of a batch fit error.
func ifsNoSpace(err error) error {
	var ns *qnxifs.NoSpaceError
	if !errors.As(err, &ns) {
		return err
	}
	return &IFSNoSpace{Grow: ns.Need, Avail: max(ns.Available, 0), Err: err}
}

// atomic: Batch библиотеки, паника — ошибка с откатом.
func (o ifsOps) atomic(fn func() error) error {
	err := o.d.ed.Batch(func() (err error) {
		defer recovered(&err)
		return fn()
	})
	return ifsNoSpace(err)
}
func (o ifsOps) done() {
	if o.d.ed.Dirty() {
		o.d.refresh()
	}
}
