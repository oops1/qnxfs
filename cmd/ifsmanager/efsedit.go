package main

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/qnxfs/efs"
)

// replaceEFS — замена файла EFS содержимым любого размера.
func (a *App) replaceEFS(n *Node, data []byte, src string) {
	d := a.doc
	x := d.EFSEntry(n.Entry)
	if x == nil || x.Kind != efs.KindFile {
		a.setMsg(T("efs.notFile"))
		a.mb.ShowWarning(Tf("err.replace", DisplayPath(n.Path)), T("efs.notFile"))
		return
	}
	need := d.EFSNeed(n, len(data))
	if need > d.efsFree+d.efsReclaim {
		a.showEFSNoSpace(n, need)
		return
	}
	var notes []string
	if x.Compressed {
		if h, ok := d.InflatorInfo(x); ok && h.Type == efs.CompressUCL {
			notes = append(notes, T("efs.packedUCL"))
		} else {
			notes = append(notes, T("efs.packedNote"))
		}
	}
	if need > d.efsFree {
		notes = append(notes, Tf("efs.willCompact", FormatSize(d.efsReclaim)))
	}
	a.confirmEFS(strings.Join(notes, "\n"), func() { a.doReplaceEFS(n, data, src) })
}

// showEFSNoSpace — не помещается даже после уплотнения.
func (a *App) showEFSNoSpace(n *Node, need int) {
	d := a.doc
	a.log.Warn("нет места в EFS", "entry", n.Path, "need", need, "free", d.efsFree, "reclaim", d.efsReclaim)
	a.setMsg(T("efs.noSpaceTitle"))
	msg := Tf("efs.noSpacePacked", n.Name, FormatSize(d.efsFree), FormatSize(d.efsReclaim))
	if need > 0 {
		msg = Tf("efs.noSpace", n.Name, FormatSize(need), FormatSize(d.efsFree), FormatSize(d.efsReclaim))
	}
	a.mb.ShowWarning(T("efs.noSpaceTitle"), msg+"\n"+T("efs.unchanged"))
}

// cmdCompact — уплотнение образа EFS.
func (a *App) cmdCompact() {
	if !a.needDoc() {
		return
	}
	if why := a.compactWhyNot(); why != "" {
		a.setMsg(Tf("efs.compactOff", why))
		a.mb.ShowInfo(T("efs.compactTitle"), Tf("efs.compactOff", why))
		return
	}
	msg := Tf("efs.compactAsk", FormatSize(a.doc.efsReclaim)) + "\n\n" + T("efs.proceed")
	a.mb.ShowSeverity(T("efs.compactTitle"), msg, widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
		if r == widget.MBResultYes {
			a.efsWarned = true
			a.doCompact()
		}
	})
}

// compactWhyNot — почему уплотнение недоступно; "" — можно.
func (a *App) compactWhyNot() string {
	switch {
	case !a.isEFS():
		return T("efs.compactIFS")
	case !a.doc.Editable():
		return T("efs.compactRO")
	case a.doc.efsReclaim <= 0:
		return T("efs.compactNothing")
	}
	return ""
}

func (a *App) doCompact() {
	sel := ""
	if n := a.selectedNode(); n != nil {
		sel = n.Path
	}
	info, err := a.doc.CompactEFS()
	if err != nil {
		a.log.Error("уплотнение EFS", "err", err)
		text := efsErrText(err)
		a.setMsg(strings.SplitN(text, "\n", 2)[0])
		a.mb.ShowError(T("efs.compactTitle"), text)
		return
	}
	a.afterEdit(sel)
	a.log.Info("образ EFS уплотнён", "units", info.Units, "reclaimed", info.Reclaimed,
		"headers", info.HeadersFreed, "before", info.FreeBefore, "after", info.FreeAfter)
	a.setMsg(Tf("msg.compacted", len(info.Units), FormatSize(info.FreeAfter-info.FreeBefore), FormatSize(info.FreeBefore), FormatSize(info.FreeAfter)))
}

// confirmEFS: caveat once per run; extra — per-edit note.
func (a *App) confirmEFS(extra string, next func()) {
	msg := extra
	if !a.efsWarned {
		msg = strings.TrimSpace(T("efs.caution") + "\n\n" + extra)
	}
	if msg == "" {
		next()
		return
	}
	a.mb.ShowSeverity(T("efs.cautionTitle"), msg+"\n\n"+T("efs.proceed"), widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
		if r == widget.MBResultYes {
			a.efsWarned = true
			next()
		}
	})
}

func (a *App) doReplaceEFS(n *Node, data []byte, src string) {
	x := a.doc.EFSEntry(n.Entry)
	wasPacked := x != nil && x.Compressed
	rec := a.doc.efsReclaim // free-space gain of compaction
	info, err := a.doc.ReplaceEFS(n, data)
	if err != nil {
		a.log.Error("замена EFS", "entry", n.Path, "src", src, "err", err)
		if errors.Is(err, efs.ErrNoSpace) {
			a.showEFSNoSpace(n, a.doc.EFSNeed(n, len(data)))
			return
		}
		text := efsErrText(err)
		a.setMsg(strings.SplitN(text, "\n", 2)[0])
		a.mb.ShowError(Tf("err.replace", DisplayPath(n.Path)), text)
		return
	}
	a.afterEdit(n.Path)
	a.log.Info("файл EFS заменён", "entry", n.Path, "src", src, "old", info.OldSize, "new", info.NewSize,
		"inPlace", info.InPlace, "added", info.NewExtents, "freed", info.FreedExtents, "units", info.UnitsTouched,
		"compacted", info.Compacted, "reclaimed", info.Reclaimed, "recompressed", info.Recompressed)
	msg := Tf("msg.efsReplaced", n.Name, FormatSize(info.OldSize), FormatSize(info.NewSize), info.NewExtents, info.FreedExtents)
	if info.InPlace {
		msg = Tf("msg.efsInPlace", n.Name, FormatSize(info.NewSize))
	}
	switch {
	case info.Recompressed:
		msg += ", " + T("msg.efsRepacked")
	case wasPacked:
		msg += ", " + T("msg.efsUnpacked")
	}
	if info.Compacted {
		msg += ", " + Tf("msg.efsWithCompact", FormatSize(rec))
	}
	a.setMsg(msg)
}

// efsErrText — понятный текст ошибки библиотеки.
func efsErrText(err error) string {
	switch {
	case errors.Is(err, efs.ErrNoSpace):
		return T("err.efsNoSpace") + "\n" + err.Error()
	case errors.Is(err, efs.ErrUnsupportedLayout):
		return T("err.efsLayout") + "\n" + err.Error()
	case errors.Is(err, efs.ErrInconsistent):
		return T("err.efsInconsistent") + "\n" + err.Error()
	case errors.Is(err, efs.ErrDirNotEmpty):
		return T("err.efsNotEmpty")
	case errors.Is(err, efs.ErrNotFile), errors.Is(err, efs.ErrNotFound):
		return T("efs.notFile")
	}
	return Tf("err.efsGeneric", err.Error())
}

// ─── Файловые диалоги и недавние файлы ──────────────────────────────────────

// openFilters — фильтры диалога открытия.
func openFilters() []widget.FileFilter {
	return []widget.FileFilter{
		{Label: T("filter.qnx"), Exts: []string{".ifs", ".efs", ".bin", ".img", ".raw"}},
		{Label: T("filter.ifs"), Exts: []string{".ifs"}},
		{Label: T("filter.efs"), Exts: []string{".efs"}},
		{Label: T("filter.all"), Exts: []string{"*"}},
	}
}

// saveFilters — фильтры «Сохранить как» под формат документа.
func saveFilters(isEFS bool, ext string) []widget.FileFilter {
	label, fmtExt := T("filter.ifs"), ".ifs"
	if isEFS {
		label, fmtExt = T("filter.efs"), ".efs"
	}
	exts := []string{ext}
	if !strings.EqualFold(ext, fmtExt) {
		exts = append(exts, fmtExt)
	}
	return []widget.FileFilter{{Label: label, Exts: exts}, {Label: T("filter.all"), Exts: []string{"*"}}}
}

// DefaultExt — расширение для «Сохранить как».
func (d *Document) DefaultExt() string {
	if e := filepath.Ext(d.Name); e != "" {
		return e
	}
	if d.IsEFS() {
		return ".efs"
	}
	return ".ifs"
}

func (a *App) docPath() string {
	if a.doc == nil {
		return ""
	}
	return a.doc.Path
}

// startDir — начальный каталог диалога вида k.
func (a *App) startDir(k DirKind) string { return a.cfg.StartDir(k, a.docPath()) }

// rememberDir запоминает каталог диалога и пишет настройки.
func (a *App) rememberDir(k DirKind, dir string) {
	a.cfg.RememberDir(k, dir)
	a.saveConfig()
}

// rememberFile — открытый или сохранённый файл образа.
func (a *App) rememberFile(path string) {
	if path == "" {
		return
	}
	a.cfg.RememberDir(DirImage, filepath.Dir(path))
	a.cfg.AddRecent(path)
	a.saveConfig()
	a.buildMenus()
}

// recentMenuItems — подменю «Недавние файлы».
func (a *App) recentMenuItems() []widget.MenuItem {
	files := a.cfg.RecentFiles()
	if len(files) == 0 {
		return []widget.MenuItem{{Text: T("menu.noRecent"), Disabled: true}}
	}
	var items []widget.MenuItem
	for _, p := range files {
		items = append(items, widget.MenuItem{Text: p, OnClick: func() { a.openRecent(p) }})
	}
	return items
}

// openRecent открывает файл из списка недавних.
func (a *App) openRecent(path string) {
	if !a.guard() {
		return
	}
	a.askSave(func() { a.openPath(path) })
}
