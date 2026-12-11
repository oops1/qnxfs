package main

import (
	"errors"
	"image"
	"path/filepath"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/qnxfs/efs"
)

// replaceEFS — замена файла EFS файлом того же размера.
func (a *App) replaceEFS(n *Node, data []byte, src string) {
	title := Tf("err.replace", DisplayPath(n.Path))
	if why := a.doc.EFSWhyNot(n.Entry); why != "" {
		a.setMsg(T(why))
		a.mb.ShowWarning(title, T(why))
		return
	}
	size := n.Entry.Size
	if len(data) != size {
		msg := Tf("efs.sizeMismatch", n.Name, FormatSize(size), src, FormatSize(len(data)))
		a.setMsg(T("efs.sizeTitle"))
		orig, _ := a.doc.ReadFile(n)
		padded, ok := PadWithSpaces(orig, data, size)
		if !ok {
			a.mb.ShowWarning(T("efs.sizeTitle"), msg)
			return
		}
		a.choice(T("efs.sizeTitle"), msg+"\n"+T("efs.padHint"), T("efs.pad"), func() {
			a.confirmEFS(func() { a.doReplaceEFS(n, padded, src) })
		})
		return
	}
	a.confirmEFS(func() { a.doReplaceEFS(n, data, src) })
}

// confirmEFS — разовое предупреждение перед первой заменой.
func (a *App) confirmEFS(next func()) {
	if a.efsWarned {
		next()
		return
	}
	a.mb.ShowSeverity(T("efs.cautionTitle"), T("efs.caution"), widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
		if r == widget.MBResultYes {
			a.efsWarned = true
			next()
		}
	})
}

func (a *App) doReplaceEFS(n *Node, data []byte, src string) {
	k, err := a.doc.ReplaceSameSize(n, data)
	if err != nil {
		a.log.Error("замена EFS", "entry", n.Path, "src", src, "err", err)
		text := efsErrText(err)
		a.setMsg(strings.SplitN(text, "\n", 2)[0])
		a.mb.ShowError(Tf("err.replace", DisplayPath(n.Path)), text)
		return
	}
	a.afterEdit(n.Path)
	a.log.Info("файл EFS заменён", "entry", n.Path, "src", src, "bytes", len(data), "extents", k)
	a.setMsg(Tf("msg.efsReplaced", n.Name, FormatSize(len(data)), k))
}

// efsErrText — понятный текст ошибки библиотеки.
func efsErrText(err error) string {
	switch {
	case errors.Is(err, efs.ErrCompressed):
		return T("efs.compressed")
	case errors.Is(err, efs.ErrUnsupportedLayout):
		return T("err.efsLayout") + "\n" + err.Error()
	case errors.Is(err, efs.ErrNotFile), errors.Is(err, efs.ErrNotFound):
		return T("efs.notFile")
	case errors.Is(err, efs.ErrSizeMismatch):
		return T("err.efsSize")
	}
	return Tf("err.efsGeneric", err.Error())
}

// choice — сообщение с основной кнопкой action и «Отмена».
func (a *App) choice(title, msg, action string, onAction func()) *widget.Dialog {
	lines := strings.Split(msg, "\n")
	w := 560
	h := 136 + 24*len(lines)
	dlg := widget.NewDialog(title, w, h)
	dock := widget.NewDockPanel()
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 64))
	buttons.Padding = 16
	buttons.AddStretch()
	act := widget.NewButton(action)
	act.SetBounds(image.Rect(0, 0, 200, 32))
	act.OnClick = func() { a.eng.CloseModal(dlg); onAction() }
	cancel := widget.NewButton(T("dlg.cancel"))
	cancel.SetBounds(image.Rect(0, 0, 110, 32))
	cancel.OnClick = func() { a.eng.CloseModal(dlg) }
	buttons.AddChild(act)
	buttons.AddChild(cancel)
	dock.AddChild(buttons)
	for i, l := range lines {
		lbl := widget.NewLabel(l, widget.CurrentTheme().LabelText)
		lbl.PaddingX, lbl.PaddingY = 16, 3
		lbl.Muted = i > 0 && i == len(lines)-1
		lbl.SetDock(widget.DockTop)
		lbl.SetBounds(image.Rect(0, 0, w, 24))
		dock.AddChild(lbl)
	}
	dlg.DefaultAction = act.OnClick
	dlg.SetContent(newInset(dock, 0, 8, 0, 0))
	a.showDialog(dlg, act)
	return dlg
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
