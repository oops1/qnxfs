package main

import (
	"fmt"
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// opInfo — итог одной правки записи.
type opInfo struct {
	Compacted bool // EFS: image compacted first
	Relocated bool // IFS: dirent table moved to the end
}

// entryOps — правка записей; одна реализация на формат.
type entryOps interface {
	stat(p string) (efs.Kind, bool)
	addFile(p string, data []byte, mtime uint32, compress bool) (opInfo, error)
	mkdir(p string, mtime uint32) (opInfo, error)
	symlink(p, target string, mtime uint32) (opInfo, error)
	replace(p string, data []byte) (opInfo, error)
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

func (o efsOps) addFile(p string, data []byte, mtime uint32, compress bool) (opInfo, error) {
	info, err := o.d.eed.AddFile(p, data, &efs.NewAttrs{Mtime: mtime, Ctime: mtime, Compress: compress})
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

func (o efsOps) replace(p string, data []byte) (opInfo, error) {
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

func (o ifsOps) addFile(p string, data []byte, mtime uint32, _ bool) (opInfo, error) {
	info, err := o.d.ed.AddFile(p, data, &qnxifs.NewAttrs{Mtime: mtime})
	return opInfo{Relocated: info.Relocated}, err
}

func (o ifsOps) mkdir(p string, mtime uint32) (opInfo, error) {
	info, err := o.d.ed.Mkdir(p, &qnxifs.NewAttrs{Mtime: mtime})
	return opInfo{Relocated: info.Relocated}, err
}

func (o ifsOps) symlink(p, target string, mtime uint32) (opInfo, error) {
	info, err := o.d.ed.AddSymlink(p, target, &qnxifs.NewAttrs{Mtime: mtime})
	return opInfo{Relocated: info.Relocated}, err
}

func (o ifsOps) replace(p string, data []byte) (opInfo, error) {
	_, err := o.d.ed.Replace(p, data)
	return opInfo{}, err
}

func (o ifsOps) move(p, newPath string) (opInfo, error) {
	return opInfo{}, o.d.ed.Move(p, newPath)
}

// IFSNoSpace — образ перестал помещаться перед следующим.
type IFSNoSpace struct {
	Grow, Avail int // growth and padding before the edit
}

func (e *IFSNoSpace) Error() string {
	return Tf("ifs.noSpace", FormatSize(e.Grow), FormatSize(e.Avail), FormatSize(e.Grow-e.Avail))
}

func (e *IFSNoSpace) Unwrap() error { return qnxifs.ErrNoSpace }

// atomic: снимок контейнера, откат повторным открытием.
func (o ifsOps) atomic(fn func() error) (err error) {
	d := o.d
	snap, err := d.Bytes()
	if err != nil {
		return err
	}
	was := d.Dirty()
	avail0, bounded := d.ed.Slack()
	defer func() {
		recovered(&err)
		if err == nil {
			return
		}
		d.container, d.modified = snap, was
		if d.Active >= 0 {
			d.Images = qnxifs.ScanImages(snap)
		}
		if lerr := d.load(); lerr != nil {
			err = fmt.Errorf("%w; %v", err, lerr)
		}
	}()
	if err = fn(); err != nil {
		return err
	}
	if !bounded {
		return nil
	}
	if avail, _ := d.ed.Slack(); avail < 0 {
		return &IFSNoSpace{Grow: avail0 - avail, Avail: max(avail0, 0)}
	}
	return nil
}

func (o ifsOps) done() {
	if o.d.ed.Dirty() {
		o.d.refresh()
	}
}
