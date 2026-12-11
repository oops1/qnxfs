package main

import (
	"errors"
	"image"
	"path"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	tv "github.com/oops1/headless-gui/v4/widget/treeview"
	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// parentPath — каталог пути ("" — корень).
func parentPath(p string) string {
	if d := path.Dir(strings.Trim(p, "/")); d != "." {
		return d
	}
	return ""
}

// rebase меняет префикс old на new у пути p.
func rebase(p, old, new string) string {
	switch {
	case p == old:
		return new
	case strings.HasPrefix(p, old+"/"):
		return new + p[len(old):]
	}
	return p
}

// moveSubject — запись для переименования или переноса.
func (a *App) moveSubject() *Node {
	if n := a.selectedNode(); n != nil {
		return n
	}
	if a.cur != nil && a.cur.Parent != nil {
		return a.cur
	}
	return nil
}

func (a *App) moveRefused() (*Node, bool) {
	if a.addRefused() {
		return nil, true
	}
	n := a.moveSubject()
	if n == nil {
		a.mb.ShowInfo(appName, T("msg.selectEntry"))
		return nil, true
	}
	return n, false
}

func (a *App) cmdRename() {
	if n, no := a.moveRefused(); !no {
		a.renameNode(n)
	}
}

func (a *App) renameNode(n *Node) {
	if a.addRefused() {
		return
	}
	a.mb.ShowInput(T("mv.renameTitle"), Tf("mv.renameLabel", DisplayPath(n.Path)), n.Name, nameError, func(name string, ok bool) {
		if ok {
			a.doMove(n, joinEFS(parentPath(n.Path), name), false)
		}
	})
}

func (a *App) cmdMove() {
	if n, no := a.moveRefused(); !no {
		a.movePicker(n)
	}
}

// insideOf — p совпадает с n или лежит внутри.
func insideOf(p string, n *Node) bool {
	return n.IsDir() && (p == n.Path || strings.HasPrefix(p, n.Path+"/"))
}

// movePicker — выбор каталога назначения в дереве образа.
func (a *App) movePicker(n *Node) {
	if a.addRefused() {
		return
	}
	w, h := 480, 540
	dlg := widget.NewDialog(Tf("mv.moveTitle", n.Name), w, h)
	dlg.SetResizable(true)
	tree := widget.NewTreeViewWidget()
	tree.Tree.ItemHeight = rowHeight
	from := parentPath(n.Path)
	var start *tv.TreeViewItem
	var mk func(d *Node) *tv.TreeViewItem
	mk = func(d *Node) *tv.TreeViewItem {
		text := d.Name
		if d.Parent == nil {
			text = "/"
		}
		it := tv.NewItem(text)
		it.Tag = d
		it.Icon = Icon(IconFolder, 16, widget.CurrentTheme().TreeText)
		it.IsEnabled = !insideOf(d.Path, n)
		if d.Path == from {
			start = it
		}
		for _, c := range d.Dirs() {
			it.AddChild(mk(c))
		}
		return it
	}
	root := mk(a.doc.Tree)
	root.Expanded = true
	tree.Tree.SetRoots([]*tv.TreeViewItem{root})
	if start != nil {
		for p := start.Parent(); p != nil; p = p.Parent() {
			tree.Tree.ExpandItem(p)
		}
		tree.Tree.SetSelectedItem(start)
	}

	dock := widget.NewDockPanel()
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 60))
	buttons.Padding, buttons.Spacing = 14, 8
	buttons.AddStretch()
	okBtn := widget.NewButton(T("mv.ok"))
	okBtn.SetBounds(image.Rect(0, 0, 120, 32))
	cancel := widget.NewButton(T("dlg.cancel"))
	cancel.SetBounds(image.Rect(0, 0, 120, 32))
	cancel.OnClick = func() { a.eng.CloseModal(dlg) }
	buttons.AddChild(okBtn)
	buttons.AddChild(cancel)
	dock.AddChild(buttons)

	name := widget.NewTextInput("")
	name.SetText(n.Name)
	dock.AddChild(dockInset(name, widget.DockBottom, w, 36, 18, 2, 18, 4))
	nameLbl := widget.NewLabel(T("mv.newName"), widget.CurrentTheme().LabelText)
	dock.AddChild(dockInset(nameLbl, widget.DockBottom, w, 28, 18, 6, 18, 0))
	hint := widget.NewLabel(Tf("mv.pickDir", DisplayPath(n.Path)), widget.CurrentTheme().LabelText)
	hint.Muted = true
	dock.AddChild(dockInset(hint, widget.DockTop, w, 34, 18, 8, 18, 0))
	dock.AddChild(newInset(tree, 18, 4, 18, 4))

	accept := func() {
		it := tree.Tree.SelectedItem()
		dst, _ := func() (*Node, bool) {
			if it == nil {
				return nil, false
			}
			d, ok := it.Tag.(*Node)
			return d, ok
		}()
		nm := strings.TrimSpace(name.GetText())
		switch {
		case dst == nil:
			a.mb.ShowInfo(T("mv.title"), T("mv.noDir"))
			return
		case insideOf(dst.Path, n):
			a.mb.ShowWarning(T("mv.title"), T("mv.invalid"))
			return
		case nameError(nm) != "":
			a.mb.ShowWarning(T("mv.title"), nameError(nm))
			return
		}
		a.eng.CloseModal(dlg)
		a.doMove(n, joinEFS(dst.Path, nm), true)
	}
	okBtn.OnClick = accept
	dlg.DefaultAction = accept
	dlg.SetContent(dock)
	a.showDialog(dlg, okBtn)
	a.movePick = &movePick{tree: tree, name: name, accept: accept}
}

// doMove выполняет перенос и обновляет вид.
func (a *App) doMove(n *Node, newPath string, isMove bool) {
	old := n.Path
	if strings.Trim(newPath, "/") == old {
		a.setMsg(T("mv.same"))
		return
	}
	if a.isEFS() && !a.efsWarned {
		a.confirmEFS("", func() { a.doMove(n, newPath, isMove) })
		return
	}
	if !a.isEFS() && !a.moveChecked {
		a.confirmIFSMove(old, func() {
			a.moveChecked = true
			defer func() { a.moveChecked = false }()
			a.doMove(n, newPath, isMove)
		})
		return
	}
	info, err := a.doc.MoveEntry(n, newPath)
	if err != nil {
		a.log.Error("перенос", "from", old, "to", newPath, "err", err)
		text := moveErrText(err, newPath)
		a.setMsg(strings.SplitN(text, "\n", 2)[0])
		a.mb.ShowWarning(T("mv.title"), text+"\n"+T("efs.unchanged"))
		return
	}
	a.log.Info("перенос", "from", old, "to", newPath, "compacted", info.Compacted)
	a.afterMove(old, strings.Trim(newPath, "/"))
	msg := Tf("msg.moved", DisplayPath(old), DisplayPath(newPath))
	if info.Compacted {
		msg += ", " + T("msg.addedCompact")
	}
	a.setMsg(msg)
}

func moveErrText(err error, dst string) string {
	switch {
	case errors.Is(err, efs.ErrExists), errors.Is(err, qnxifs.ErrExists):
		return Tf("mv.exists", DisplayPath(dst))
	case errors.Is(err, efs.ErrInvalidMove), errors.Is(err, qnxifs.ErrInvalidMove):
		return T("mv.invalid")
	case errors.Is(err, efs.ErrBadName), errors.Is(err, qnxifs.ErrBadName):
		return T("add.badName") + "\n" + err.Error()
	case errors.Is(err, efs.ErrNotDir), errors.Is(err, qnxifs.ErrNotDir):
		return T("add.notDir")
	}
	return editErrText(err)
}

// editErrText — понятный текст ошибки правки любого формата.
func editErrText(err error) string {
	var ns *IFSNoSpace
	switch {
	case errors.As(err, &ns):
		return ns.Error()
	case errors.Is(err, qnxifs.ErrNoSpace):
		return T("nospace.title") + "\n" + err.Error()
	case errors.Is(err, qnxifs.ErrTooLarge):
		return Errf("err.tooLarge", err).Error()
	}
	if t := efsErrText(err); t != Tf("err.efsGeneric", err.Error()) {
		return t
	}
	return Tf("err.editGeneric", err.Error())
}

// confirmIFSMove: разовое предупреждение и строки сценария.
func (a *App) confirmIFSMove(old string, next func()) {
	var parts []string
	if !a.ifsMoveWarned {
		parts = append(parts, T("ifs.moveNote"))
	}
	if lines, total := a.doc.ScriptMentions(old); total > 0 {
		parts = append(parts, Tf("ifs.scriptHits", DisplayPath(old), total)+"\n"+listHead(lines, 5))
		if total > len(lines) {
			parts[len(parts)-1] += "\n" + Tf("list.more", total-len(lines))
		}
	}
	if len(parts) == 0 {
		next()
		return
	}
	a.mb.ShowSeverity(T("ifs.moveTitle"), strings.Join(parts, "\n\n")+"\n\n"+T("efs.proceed"), widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
		if r == widget.MBResultYes {
			a.ifsMoveWarned = true
			next()
		}
	})
}

// afterMove: пути текущего каталога и дерева сдвигаются.
// Перенос: остаёмся в исходном каталоге.
func (a *App) afterMove(old, new string) {
	dir := ""
	if a.cur != nil {
		dir = rebase(a.cur.Path, old, new)
	}
	items := make(map[string]*tv.TreeViewItem, len(a.treeItems))
	for p, it := range a.treeItems {
		items[rebase(p, old, new)] = it
	}
	a.treeItems = items
	sel := rebase(a.selectedPath(), old, new)
	if parentPath(new) == dir {
		sel = new
	}
	a.setDoc(a.doc, dir, sel)
	a.updateSlack(true)
}

// movePick — открытый диалог переноса.
type movePick struct {
	tree   *widget.TreeViewWidget
	name   *widget.TextInput
	accept func()
}

// selectPick выбирает каталог path в диалоге переноса.
func (m *movePick) selectPick(p string) bool {
	var find func(it *tv.TreeViewItem) *tv.TreeViewItem
	find = func(it *tv.TreeViewItem) *tv.TreeViewItem {
		if n, ok := it.Tag.(*Node); ok && n.Path == p {
			return it
		}
		for _, c := range it.Children {
			if f := find(c); f != nil {
				return f
			}
		}
		return nil
	}
	for _, r := range m.tree.Tree.Roots() {
		if it := find(r); it != nil {
			m.tree.Tree.SetSelectedItem(it)
			return true
		}
	}
	return false
}

// setupTreeDrag: перенос узлов дерева мышью в EFS.
func (a *App) setupTreeDrag() {
	t := a.tree.Tree
	t.CanDropNode = func(d, target *tv.TreeViewItem, p tv.DropPosition) bool {
		dn, ok1 := d.Tag.(*Node)
		tn, ok2 := target.Tag.(*Node)
		return ok1 && ok2 && p == tv.DropInside && a.allowed("move") &&
			dn.Parent != nil && dn.Parent != tn && !insideOf(tn.Path, dn)
	}
	t.OnNodeDrop = func(d, target *tv.TreeViewItem, p tv.DropPosition) bool {
		dn, _ := d.Tag.(*Node)
		tn, _ := target.Tag.(*Node)
		if dn != nil && tn != nil {
			a.doMove(dn, joinEFS(tn.Path, dn.Name), true)
		}
		return true
	}
}
