package main

import (
	"errors"
	"image"
	"path/filepath"
	"strings"
	"time"

	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// hasELF — в пакете есть программа (ELF).
func hasELF(items []AddItem) bool {
	for _, it := range items {
		if it.Kind == efs.KindFile && isELF(it.Data) {
			return true
		}
	}
	return false
}

// addWhyNot — почему добавление недоступно; "" — можно.
func (a *App) addWhyNot() string {
	if !a.doc.Editable() {
		return T("efs.compactRO")
	}
	return ""
}

// addTarget — каталог, куда добавлять.
func (a *App) addTarget() *Node {
	if a.cur != nil && a.cur.IsDir() {
		return a.cur
	}
	return a.doc.Tree
}

// addRefused сообщает причину отказа.
func (a *App) addRefused() bool {
	if !a.needDoc() {
		return true
	}
	if why := a.addWhyNot(); why != "" {
		a.setMsg(Tf("add.off", why))
		a.mb.ShowInfo(T("add.title"), Tf("add.off", why))
		return true
	}
	return false
}

func (a *App) cmdAddFiles() { a.addFilesTo(a.addTarget()) }

// addFilesTo — выбор файла с диска (диалог без множественного выбора).
func (a *App) addFilesTo(dir *Node) {
	if a.addRefused() {
		return
	}
	opts := widget.FileDialogOptions{Title: T("dlg.addFiles"), StartDir: a.startDir(DirAdd)}
	a.mb.ShowOpenFile(opts, func(path string, ok bool) {
		if !ok || path == "" {
			return
		}
		a.rememberDir(DirAdd, filepath.Dir(path))
		a.addLocal(dir, []string{path})
	})
}

func (a *App) cmdAddFolder() { a.addFolderTo(a.addTarget()) }

func (a *App) addFolderTo(dir *Node) {
	if a.addRefused() {
		return
	}
	opts := widget.FileDialogOptions{Title: T("dlg.addFolder"), StartDir: a.startDir(DirAdd)}
	a.mb.ShowPickFolder(opts, func(path string, ok bool) {
		if !ok || path == "" {
			return
		}
		a.rememberDir(DirAdd, filepath.Dir(path))
		a.addLocal(dir, []string{path})
	})
}

func nameError(s string) string {
	if why := efsNameProblem(s); why != "" {
		return T(why)
	}
	return ""
}

func (a *App) cmdNewFolder() { a.newFolderIn(a.addTarget()) }

func (a *App) newFolderIn(dir *Node) {
	if a.addRefused() {
		return
	}
	a.mb.ShowInput(T("add.mkdirTitle"), Tf("add.mkdirLabel", DisplayPath(dir.Path)), "", nameError, func(name string, ok bool) {
		if ok {
			a.addItems(dir, []AddItem{{Rel: name, Kind: efs.KindDir}}, AddOptions{}, 0)
		}
	})
}

func (a *App) cmdNewLink() {
	if a.addRefused() {
		return
	}
	dir := a.addTarget()
	a.mb.ShowInput(T("add.linkTitle"), Tf("add.linkName", DisplayPath(dir.Path)), "", nameError, func(name string, ok bool) {
		if !ok {
			return
		}
		check := func(t string) string {
			if t == "" || len(t) > 4096 || strings.ContainsRune(t, 0) {
				return T("add.badTarget")
			}
			return ""
		}
		a.mb.ShowInput(T("add.linkTitle"), Tf("add.linkTarget", name), "", check, func(target string, ok bool) {
			if ok {
				a.addItems(dir, []AddItem{{Rel: name, Kind: efs.KindSymlink, Target: target}}, AddOptions{}, 0)
			}
		})
	})
}

// addLocal — добавить файлы и папки с диска в dir.
func (a *App) addLocal(dir *Node, paths []string) {
	if a.addRefused() {
		return
	}
	items, skipped, err := CollectLocal(paths)
	if err != nil {
		a.showErr(T("add.title"), err)
		return
	}
	if len(items) == 0 {
		a.setMsg(Tf("msg.addedSkipped", skipped))
		return
	}
	if bad := BadNames(items); len(bad) > 0 {
		a.setMsg(T("add.badName"))
		a.mb.ShowWarning(T("add.title"), T("add.badName")+"\n"+listHead(bad, 8))
		return
	}
	d := a.doc
	if need := batchBytes(items); d.IsEFS() && need > d.efsFree+d.efsReclaim {
		a.setMsg(T("efs.noSpaceTitle"))
		a.mb.ShowWarning(T("efs.noSpaceTitle"), Tf("add.noSpace", FormatSize(need), FormatSize(d.efsFree), FormatSize(d.efsReclaim))+"\n"+T("efs.unchanged"))
		return
	}
	files, clash := d.AddConflicts(dir.Path, items)
	if len(clash) > 0 {
		a.setMsg(T("add.clashTitle"))
		a.mb.ShowWarning(T("add.clashTitle"), T("add.clash")+"\n"+listHead(clash, 8))
		return
	}
	next := func(opt AddOptions) { a.confirmAdd(dir, items, opt, skipped) }
	if len(files) == 0 {
		next(AddOptions{})
		return
	}
	a.askExists(files, next)
}

// listHead — первые n строк списка и «ещё K».
func listHead(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, "\n")
	}
	return strings.Join(list[:n], "\n") + "\n" + Tf("list.more", len(list)-n)
}

// askExists: «N уже есть: заменить / пропустить / отмена».
func (a *App) askExists(files []string, next func(AddOptions)) {
	shown := make([]string, len(files))
	for i, f := range files {
		shown[i] = DisplayPath(f)
	}
	msg := Tf("add.existsN", len(files)) + "\n" + listHead(shown, 6)
	a.askButtons(T("add.existsTitle"), msg, nil, []string{T("add.replace"), T("add.skip"), T("dlg.cancel")}, func(i int) {
		switch i {
		case 0:
			next(AddOptions{Replace: true})
		case 1:
			next(AddOptions{Skip: true})
		}
	})
}

// confirmAdd — сводка, атрибуты и сжатие перед пакетом.
func (a *App) confirmAdd(dir *Node, items []AddItem, opt AddOptions, skipped int) {
	files, dirs := 0, 0
	for _, it := range items {
		if it.Kind == efs.KindDir {
			dirs++
		} else {
			files++
		}
	}
	lines := []string{Tf("add.summary", DisplayPath(dir.Path), files, dirs, FormatSize(batchBytes(items))), T("add.attrs")}
	if skipped > 0 {
		lines = append(lines, Tf("add.skippedLocal", skipped))
	}
	if a.isEFS() && !a.efsWarned {
		lines = append(lines, "", T("efs.caution"))
	}
	var extras []widget.Widget
	var check *widget.CheckBox
	if a.isEFS() && a.doc.efsStats.Compressed > 0 && files > 0 {
		check = widget.NewCheckBox(T("add.compress"))
		extras = append(extras, dockInset(check, widget.DockBottom, askWidth, 30, 18, 0, 18, 0))
	}
	var pick *elfPick
	if !a.isEFS() && hasELF(items) {
		pick = a.elfSelector(askWidth)
		extras = append(extras, pick.parts...)
	}
	a.elfPick = pick
	dlg := a.askButtons(T("add.title"), strings.Join(lines, "\n"), extras, []string{T("add.ok"), T("dlg.cancel")}, func(i int) {
		a.elfPick = nil
		if i != 0 {
			return
		}
		if a.isEFS() {
			a.efsWarned = true
		}
		opt.Compress = check != nil && check.IsChecked()
		if pick != nil {
			opt.ELF = pick.mode()
			a.keepELFMode(opt.ELF)
		}
		a.addItems(dir, items, opt, skipped)
	})
	if pick != nil {
		pick.dlg = dlg
	}
}

// addItems выполняет пакет в фоне и обновляет вид.
func (a *App) addItems(dir *Node, items []AddItem, opt AddOptions, skipped int) {
	if a.isEFS() && !a.efsWarned && len(items) == 1 {
		a.confirmEFS("", func() { a.addItems(dir, items, opt, skipped) })
		return
	}
	doc, path := a.doc, dir.Path
	var pd *widget.ProgressDialog
	if a.async && len(items) > 50 {
		pd = a.mb.ShowProgress(T("add.title"), Tf("add.progress", 0, len(items)), nil)
	}
	progress := func(i, n int) {
		if pd != nil && i%10 == 0 {
			pd.SetProgress(float64(i) / float64(n))
			pd.SetStatus(Tf("add.progress", i, n))
		}
	}
	a.background(T("add.busy"), func() func() {
		start := time.Now()
		res, err := doc.AddEntries(path, items, opt, progress)
		took := time.Since(start)
		return func() {
			if pd != nil {
				pd.Close()
			}
			a.log.Info("добавление", "dir", path, "items", len(items), "took", took, "err", err,
				"files", res.Files, "dirs", res.Dirs, "free", res.FreeAfter)
			if err != nil {
				a.afterEdit("")
				a.showAddErr(err)
				return
			}
			a.afterEdit(firstUnder(path, res.First))
			a.setMsg(fmtAddSummary(res, skipped))
			a.showELFResult(res.ELF, opt.ELF)
		}
	})
}

// firstUnder — путь строки списка в каталоге dir.
func firstUnder(dir, p string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(p, strings.Trim(dir, "/")), "/")
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	return joinEFS(dir, rest)
}

func (a *App) showAddErr(err error) {
	var ae *AddError
	if errors.As(err, &ae) && a.showBootErr(Tf("add.failedItem", DisplayPath(ae.Item)), err) {
		return
	}
	if !a.isEFS() && errors.Is(err, qnxifs.ErrNoSpace) {
		text := addErrText(err) + "\n" + T("efs.unchanged")
		a.setMsg(T("nospace.title"))
		a.mb.ShowWarning(T("nospace.title"), text)
		return
	}
	if errors.Is(err, efs.ErrNoSpace) {
		d := a.doc
		a.setMsg(T("efs.noSpaceTitle"))
		a.mb.ShowWarning(T("efs.noSpaceTitle"), addErrText(err)+"\n"+Tf("add.freeNow", FormatSize(d.efsFree), FormatSize(d.efsReclaim))+"\n"+T("efs.unchanged"))
		return
	}
	text := addErrText(err) + "\n" + T("efs.unchanged")
	a.setMsg(strings.SplitN(text, "\n", 2)[0])
	a.mb.ShowError(T("add.title"), text)
}

const askWidth = 560

// askButtons — диалог с подписанными кнопками; extras — сверху вниз.
func (a *App) askButtons(title, msg string, extras []widget.Widget, labels []string, onPick func(i int)) *widget.Dialog {
	return a.askButtonsW(askWidth, title, msg, extras, labels, onPick)
}

// askButtonsW — то же с шириной w.
func (a *App) askButtonsW(w int, title, msg string, extras []widget.Widget, labels []string, onPick func(i int)) *widget.Dialog {
	lines := strings.Split(msg, "\n")
	h := 120 + 22*len(lines)
	for _, x := range extras {
		h += x.Bounds().Dy()
	}
	dlg := widget.NewDialog(title, w, h)
	dock := widget.NewDockPanel()
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 60))
	buttons.Padding = 14
	buttons.Spacing = 8
	buttons.AddStretch()
	var first *widget.Button
	for i, l := range labels {
		b := widget.NewButton(l)
		bw := max(110, int(widget.DefaultFontSize()*float64(len([]rune(l)))*0.62)+36)
		b.SetBounds(image.Rect(0, 0, bw, 32))
		b.OnClick = func() {
			a.eng.CloseModal(dlg)
			onPick(i)
		}
		if i == 0 {
			first = b
		}
		buttons.AddChild(b)
	}
	dock.AddChild(buttons)
	for i := len(extras) - 1; i >= 0; i-- {
		dock.AddChild(extras[i])
	}
	col := widget.NewStackPanel(widget.OrientationVertical)
	for i, l := range lines {
		lbl := widget.NewLabel(l, widget.CurrentTheme().LabelText)
		lbl.Muted = i > 0 && l != ""
		lbl.SetBounds(image.Rect(0, 0, w-36, 22))
		col.AddChild(lbl)
	}
	dock.AddChild(newInset(col, 18, 12, 18, 0))
	dlg.DefaultAction = func() {
		a.eng.CloseModal(dlg)
		onPick(0)
	}
	dlg.SetContent(dock)
	a.showDialog(dlg, first)
	return dlg
}

// addLabel — пункт меню с подсказкой, когда недоступен.
func (a *App) addLabel(key string) string {
	if a.doc != nil {
		if why := a.addWhyNot(); why != "" {
			return Tf("cmd.offHint", T(key), why)
		}
	}
	return T(key)
}
