package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/oops1/qnxfs/efs"
)

// AddItem — одна запись пакета добавления.
type AddItem struct {
	Rel    string // slash path under the target dir
	Kind   efs.Kind
	Data   []byte
	Target string // symlink target
	Mtime  uint32 // 0 — as the parent
	Local  string // source path for messages
}

// AddOptions — режим пакета.
type AddOptions struct {
	Compress bool // UCL, if it shrinks
	Replace  bool // existing files are replaced
	Skip     bool // existing files are skipped
}

// AddResult — итог пакета.
type AddResult struct {
	Files, Dirs, Links    int
	Replaced, Skipped     int
	Bytes                 int
	Compacted             bool
	FreeBefore, FreeAfter int
	First                 string // first new path
}

// AddError — пакет прерван на элементе Item.
type AddError struct {
	Item string
	Err  error
}

func (e *AddError) Error() string { return e.Item + ": " + e.Err.Error() }
func (e *AddError) Unwrap() error { return e.Err }

// joinEFS склеивает каталог и относительный путь.
func joinEFS(dir, rel string) string {
	dir, rel = strings.Trim(dir, "/"), strings.Trim(rel, "/")
	switch {
	case dir == "":
		return rel
	case rel == "":
		return dir
	}
	return dir + "/" + rel
}

// efsNameProblem — ключ ошибки имени; "" — годится.
func efsNameProblem(name string) string {
	switch {
	case name == "":
		return "name.empty"
	case name == "." || name == "..":
		return "name.dots"
	case strings.ContainsAny(name, "/\x00"):
		return "name.chars"
	case len(name) > 254:
		return "name.long"
	}
	return ""
}

// BadNames — имена пакета, которые библиотека отвергнет.
func BadNames(items []AddItem) []string {
	var bad []string
	for _, it := range items {
		for _, part := range strings.Split(it.Rel, "/") {
			if why := efsNameProblem(part); why != "" {
				bad = append(bad, Tf("name.bad", it.Rel, T(why)))
				break
			}
		}
	}
	return bad
}

// AddConflicts — существующие пути: заменимые и несовместимые.
func (d *Document) AddConflicts(dir string, items []AddItem) (files, clash []string) {
	if d.eed == nil {
		return nil, nil
	}
	for _, it := range items {
		p := joinEFS(dir, it.Rel)
		e, ok := d.eed.Lookup(p)
		switch {
		case !ok:
		case e.Kind == efs.KindDir && it.Kind == efs.KindDir:
		case e.Kind == efs.KindFile && it.Kind == efs.KindFile:
			files = append(files, p)
		default:
			clash = append(clash, p)
		}
	}
	return files, clash
}

// AddEFS добавляет пакет в каталог dir; всё или ничего.
func (d *Document) AddEFS(dir string, items []AddItem, opt AddOptions, progress func(i, n int)) (res AddResult, err error) {
	if d.eed == nil {
		return res, Errf("err.efsLocked", d.eedErr)
	}
	res.FreeBefore = d.efsFree
	changed := false
	err = d.eed.Batch(func() (ferr error) {
		defer func() {
			if r := recover(); r != nil {
				ferr = Errf("err.editorPanic", r)
			}
		}()
		return d.addItems(dir, items, opt, progress, &res, &changed)
	})
	if err != nil {
		return AddResult{FreeBefore: res.FreeBefore, FreeAfter: d.efsFree}, err
	}
	if changed {
		d.modified = true
		d.container = d.eed.Bytes()
		d.setEFSImage(d.eed.Image())
	}
	res.FreeAfter = d.efsFree
	return res, nil
}

// addItems — тело пакета внутри Batch.
func (d *Document) addItems(dir string, items []AddItem, opt AddOptions, progress func(i, n int), res *AddResult, changed *bool) error {
	for i, it := range items {
		if progress != nil {
			progress(i, len(items))
		}
		p := joinEFS(dir, it.Rel)
		at := &efs.NewAttrs{Mtime: it.Mtime, Ctime: it.Mtime}
		var info efs.AddInfo
		var ierr error
		if e, ok := d.eed.Lookup(p); ok {
			switch {
			case e.Kind == efs.KindDir && it.Kind == efs.KindDir:
				continue
			case e.Kind == efs.KindFile && it.Kind == efs.KindFile && opt.Skip:
				res.Skipped++
				continue
			case e.Kind == efs.KindFile && it.Kind == efs.KindFile && opt.Replace:
				ri, rerr := d.eed.Replace(p, it.Data)
				if rerr != nil {
					return &AddError{p, rerr}
				}
				res.Replaced++
				res.Bytes += len(it.Data)
				res.Compacted = res.Compacted || ri.Compacted
				*changed = true
				continue
			}
			return &AddError{p, efs.ErrExists}
		}
		switch it.Kind {
		case efs.KindDir:
			info, ierr = d.eed.Mkdir(p, at)
			res.Dirs++
		case efs.KindSymlink:
			info, ierr = d.eed.AddSymlink(p, it.Target, at)
			res.Links++
		default:
			at.Compress = opt.Compress
			info, ierr = d.eed.AddFile(p, it.Data, at)
			res.Files++
			res.Bytes += len(it.Data)
		}
		if ierr != nil {
			return &AddError{p, ierr}
		}
		if res.First == "" {
			res.First = p
		}
		res.Compacted = res.Compacted || info.Compacted
		*changed = true
	}
	return nil
}

// fileTime — время файла в секундах QNX.
func fileTime(fi os.FileInfo) uint32 {
	t := fi.ModTime().Unix()
	if t < 0 || t > 0xffffffff {
		return 0
	}
	return uint32(t)
}

// CollectLocal читает файлы и каталоги с диска в пакет.
// Ссылки и особые файлы пропускаются и считаются.
func CollectLocal(paths []string) (items []AddItem, skipped int, err error) {
	for _, root := range paths {
		base := filepath.Dir(filepath.Clean(root))
		err = filepath.WalkDir(root, func(p string, de fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, _ := filepath.Rel(base, p)
			rel = filepath.ToSlash(rel)
			fi, ierr := de.Info()
			if ierr != nil {
				return ierr
			}
			switch {
			case de.IsDir():
				items = append(items, AddItem{Rel: rel, Kind: efs.KindDir, Mtime: fileTime(fi), Local: p})
			case de.Type().IsRegular():
				data, rerr := os.ReadFile(p)
				if rerr != nil {
					return rerr
				}
				items = append(items, AddItem{Rel: rel, Kind: efs.KindFile, Data: data, Mtime: fileTime(fi), Local: p})
			default:
				skipped++
			}
			return nil
		})
		if err != nil {
			return nil, skipped, err
		}
	}
	return items, skipped, nil
}

// batchBytes — нижняя оценка нужного места.
func batchBytes(items []AddItem) int {
	n := 0
	for _, it := range items {
		n += len(it.Data) + len(it.Target)
	}
	return n
}

// addErrText — понятный текст ошибки пакета.
func addErrText(err error) string {
	item := ""
	var ae *AddError
	if errors.As(err, &ae) {
		item = Tf("add.failedItem", DisplayPath(ae.Item)) + "\n"
	}
	switch {
	case errors.Is(err, efs.ErrExists):
		return item + T("add.exists1")
	case errors.Is(err, efs.ErrBadName):
		return item + T("add.badName") + "\n" + err.Error()
	case errors.Is(err, efs.ErrNotDir):
		return item + T("add.notDir")
	}
	return item + efsErrText(err)
}

// fmtAddSummary — строка итога для статуса.
func fmtAddSummary(r AddResult, skippedLocal int) string {
	s := Tf("msg.added", r.Files, r.Dirs, FormatSize(r.Bytes), FormatSize(r.FreeBefore), FormatSize(r.FreeAfter))
	if r.Links > 0 {
		s += ", " + Tf("msg.addedLinks", r.Links)
	}
	if r.Replaced > 0 {
		s += ", " + Tf("msg.addedReplaced", r.Replaced)
	}
	if r.Skipped+skippedLocal > 0 {
		s += ", " + Tf("msg.addedSkipped", r.Skipped+skippedLocal)
	}
	if r.Compacted {
		s += ", " + T("msg.addedCompact")
	}
	return s
}
