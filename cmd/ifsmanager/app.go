package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/widget/datagrid"
	tv "github.com/oops1/headless-gui/v4/widget/treeview"
	"github.com/oops1/headless-gui/v4/window"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

const appName = "IFS Manager"

// inoMask снимает флаговые биты inode.
const inoMask = 0x0fffffff

const rowHeight = 28

// Row — строка списка записей.
type Row struct {
	Name, Type, Size, Mode, Owner, Mtime, Offset, Inode string
	Const                                               int // ключ сортировки движка
	Icon                                                string
	node                                                *Node
	up                                                  bool
}

// tbItem — кнопка панели инструментов.
type tbItem struct {
	btn             *widget.Button
	icon, text, tip string
	edit            bool // правка: недоступна для EFS
	prio            int  // 0 — подпись всегда, иначе порядок скрытия
}

// colItem — колонка списка.
type colItem struct {
	col     datagrid.Column
	key     string // ключ заголовка
	efsKey  string // заголовок для EFS, если другой
	sortKey string
}

// App — состояние приложения.
type App struct {
	eng  *engine.Engine
	win  *window.Window // nil без окна
	root *widget.Window
	mb   *widget.MessageBox
	log  *slog.Logger
	loc  *time.Location

	tree    *widget.TreeViewWidget
	grid    *widget.DataGridWidget
	rows    *datagrid.ObservableCollection
	crumbs  *crumbBar
	upBtn   *widget.Button
	msgLbl  *widget.Label
	infoLbl *chipBar
	mono    string
	fonts   fontSet
	textCtx widget.DrawContext // на время рисования таблицы
	split   *widget.SplitPanel
	welcome *welcome
	body    *widget.DockPanel
	shown   widget.Widget // дерево или экран приветствия

	doc       *Document
	cur       *Node
	treeItems map[string]*tv.TreeViewItem
	movePick  *movePick // open move dialog, for tests
	markDlg   *markForm // open mark dialog, for tests

	elfPick     *elfPick         // open ELF selector, for tests
	elfLast     []ELFItem        // last ELF reports
	refPick     *refPick         // open refs dialog, for tests
	scriptDlg   *scriptView      // open script viewer, for tests
	bootAsk     *widget.Dialog   // boot replace notice, for tests
	bootMsg     string           // last boot refusal text
	viewDecoded *widget.CheckBox // file viewer toggle, for tests
	refsLast    []qnxifs.PathRef
	moveOpts    qnxifs.RenameOptions // for the confirmed move
	moveChecked bool                 // IFS move confirmed, run it
	propRows    []any                // last properties shown, for tests
	sortKey     string
	sortDesc    bool
	busy        bool
	async       bool // фоновые операции через горутины

	menu       *widget.MenuBar
	tb         *widget.ToolBar
	tbw        *toolBar
	openMB     *widget.MenuButton
	tbSeps     int
	tbLevel    int // уровень уплотнения панели
	tbItems    []tbItem
	cols       []colItem
	imgDD      *widget.Dropdown
	imgBox     *inset // список образов по центру панели
	statusRow  *widget.DockPanel
	imgShown   bool
	slackLbl   *widget.Label
	StartImage int // номер образа (с 0) при следующем открытии

	themeMode ThemeMode
	sysDark   bool // тема ОС тёмная
	cfgPath   string
	cfg       Config
	Format    DocFormat // формат при открытии (-format)
	efsWarned bool      // предупреждение о замене EFS показано
}

// body — содержимое окна; принимает сброс файлов.
type body struct {
	*widget.DockPanel
	app *App
}

// OnFilesDropped — сброс файлов из проводника.
func (b body) OnFilesDropped(x, y int, paths []string) bool {
	b.app.onDrop(x, y, paths)
	return true
}

// NewApp строит интерфейс.
func NewApp(eng *engine.Engine, w, h int, logger *slog.Logger) *App {
	a := &App{eng: eng, log: logger, loc: time.Local, sortKey: "name",
		treeItems: map[string]*tv.TreeViewItem{}, themeMode: ThemeLight}
	a.mb = widget.NewMessageBox(eng)
	a.fonts = registerFonts(eng)
	a.mono = a.fonts.mono

	a.menu = widget.NewMenuBar()
	a.menu.SetDock(widget.DockTop)
	a.menu.SetBounds(image.Rect(0, 0, w, 28))

	tb := widget.NewToolBar()
	a.tb = tb
	a.tbw = &toolBar{ToolBar: tb, a: a}
	tb.SetDock(widget.DockTop)
	tb.Padding, tb.Spacing = 6, 4
	tb.SetBounds(image.Rect(0, 0, w, tbHeight))
	sep := func() { tb.AddSeparator(); a.tbSeps++ }
	a.addOpenTool()
	a.addTool("save", "tb.save", "tip.save", a.cmdSave, 0, true)
	a.addTool("saveas", "tb.saveAs", "tip.saveAs", a.cmdSaveAs, 1, true)
	sep()
	a.addTool("view", "tb.view", "tip.view", a.cmdView, 2, false)
	a.addTool("props", "tb.info", "tip.info", a.cmdEntryProperties, 1, false)
	sep()
	a.addTool("extract", "tb.extract", "tip.extract", a.cmdExtract, 0, false)
	a.addTool("extractall", "tb.extractAll", "tip.extractAll", a.cmdExtractAll, 1, false)
	sep()
	a.addTool("replace", "tb.replace", "tip.replace", a.cmdReplace, 0, true)
	a.addTool("add", "tb.add", "tip.add", a.cmdAddFiles, 2, true)
	a.addTool("delete", "tb.delete", "tip.delete", a.cmdDelete, 2, true)
	tb.AddStretch()
	a.addTool("imgprops", "tb.props", "tip.props", a.cmdProperties, 2, false)
	a.imgDD = widget.NewDropdown()
	a.imgDD.SetBounds(image.Rect(0, 0, 260, 32))
	a.imgDD.SetXAMLSize(260, 0) // панель берёт ширину отсюда
	a.imgDD.OnChange = func(i int, _ string) { a.switchImage(i) }
	a.imgBox = newInset(a.imgDD, 0, 8, 0, 8)

	status := widget.NewDockPanel()
	status.SetBackgroundRole(widget.BackgroundPanel)
	status.SetDock(widget.DockBottom)
	status.SetBounds(image.Rect(0, 0, w, statusH))
	row := widget.NewDockPanel()
	row.SetDock(widget.DockTop)
	row.SetBounds(image.Rect(0, 0, w, 28))
	a.infoLbl = &chipBar{app: a}
	a.slackLbl = widget.NewLabel("", widget.CurrentTheme().LabelText)
	a.slackLbl.PaddingX, a.slackLbl.PaddingY = 12, 6
	a.slackLbl.SetDock(widget.DockRight)
	a.slackLbl.SetBounds(image.Rect(0, 0, 260, 28))
	a.slackLbl.TextAlign = widget.TextAlignRight
	a.slackLbl.FontSize = statusPt
	a.msgLbl = widget.NewLabel("", widget.CurrentTheme().LabelText)
	a.msgLbl.PaddingX, a.msgLbl.PaddingY = 12, 2
	a.msgLbl.FontSize = statusPt
	a.msgLbl.Muted = true
	row.AddChild(a.slackLbl)
	row.AddChild(a.infoLbl)
	a.statusRow = row
	status.AddChild(row)
	status.AddChild(a.msgLbl)

	// дерево каталогов
	a.tree = widget.NewTreeViewWidget()
	a.tree.Tree.ShowIndentGuides = true
	a.tree.Tree.ItemHeight = rowHeight
	a.tree.Tree.IconSize = 16
	a.tree.Tree.OnSelectedItemChanged = func(e tv.SelectedItemChangedEvent) {
		if e.NewItem == nil {
			return
		}
		if n, ok := e.NewItem.Tag.(*Node); ok && n != a.cur {
			a.showDir(n, "")
		}
	}
	a.tree.Tree.OnExpanded = func(tv.ExpandedEvent) { a.refreshTreeIcons() }
	a.setupTreeDrag()
	a.tree.Tree.OnCollapsed = func(tv.CollapsedEvent) { a.refreshTreeIcons() }
	a.tree.NodeContextMenu = func(it *tv.TreeViewItem) []widget.MenuItem {
		n, ok := it.Tag.(*Node)
		if !ok {
			return nil
		}
		items := a.addMenuItems(n)
		if n.Parent == nil {
			return items
		}
		return append(items,
			widget.MenuItem{Separator: true},
			widget.MenuItem{Text: T("cmd.entryProps"), Icon: a.menuIcon("props"), OnClick: func() { a.entryProperties(n) }},
			widget.MenuItem{Separator: true},
			widget.MenuItem{Text: T("cmd.rename"), Shortcut: "F2", Disabled: !a.allowed("rename"), OnClick: func() { a.renameNode(n) }},
			widget.MenuItem{Text: T("cmd.move"), Shortcut: "F6", Disabled: !a.allowed("move"), OnClick: func() { a.movePicker(n) }},
			widget.MenuItem{Text: T("cmd.deleteDir"), Icon: a.menuIcon("delete"), Shortcut: "Del", Disabled: !a.allowed("delete"), OnClick: func() { a.deleteNode(n) }},
		)
	}

	// список записей
	a.crumbs = newCrumbBar(a)
	a.crumbs.SetDock(widget.DockTop)
	a.crumbs.SetBounds(image.Rect(0, 0, w, crumbH))
	a.upBtn = a.crumbs.up

	a.grid = widget.NewDataGridWidget()
	g := a.grid.Grid
	g.IsReadOnly = true
	g.CanUserSortColumns = true
	g.CanUserResizeColumns = true
	g.RowHeight = rowHeight
	g.HeaderHeight = 32
	addCol := func(c datagrid.Column, key, efsKey, sortKey string, width float64) {
		if s, ok := c.(interface{ SetSortPath(string) }); ok {
			s.SetSortPath("Const")
		}
		if width == 0 {
			c.SetWidth(datagrid.StarWidth(1))
			if m, ok := c.(interface{ SetMinWidth(int) }); ok {
				m.SetMinWidth(150)
			}
		} else {
			c.SetWidth(datagrid.PixelWidth(width))
		}
		g.AddColumn(c)
		a.cols = append(a.cols, colItem{col: c, key: key, efsKey: efsKey, sortKey: sortKey})
	}
	addCol(datagrid.NewTemplateColumn("", a.drawNameCell), "col.name", "", "name", 0)
	addCol(datagrid.NewTextColumn("", "Type"), "col.type", "", "type", 120)
	addCol(datagrid.NewTemplateColumn("", rightCell(func(r *Row) string { return r.Size }, 8)), "col.size", "", "size", 92)
	addCol(datagrid.NewTemplateColumn("", a.monoCell(func(r *Row) string { return r.Mode }, false, 0)), "col.mode", "", "mode", 132)
	addCol(datagrid.NewTextColumn("", "Owner"), "col.owner", "", "owner", 72)
	addCol(datagrid.NewTextColumn("", "Mtime"), "col.mtime", "", "mtime", 138)
	addCol(datagrid.NewTemplateColumn("", a.monoCell(func(r *Row) string { return r.Offset }, false, 0)), "col.offset", "col.extents", "offset", 96)
	addCol(datagrid.NewTemplateColumn("", a.monoCell(func(r *Row) string { return r.Inode }, true, 22)), "col.inode", "col.first", "ino", 82)
	g.OnSorting = func(e *datagrid.SortingEvent) {
		for _, c := range a.cols {
			if c.col == e.Column {
				a.sortKey, a.sortDesc = c.sortKey, e.Direction == datagrid.SortDescending
				a.showDir(a.cur, a.selectedPath())
			}
		}
		e.Handled = true
	}
	g.OnRowActivated = func(_ int, item any) {
		if r, ok := item.(*Row); ok {
			a.activate(r)
		}
	}
	g.OnSelectionChanged = func(datagrid.SelectionChangedEvent) { a.updateMsgForSelection() }
	a.grid.RowContextMenu = a.rowMenu
	a.rows = datagrid.NewObservableCollection()
	g.SetItemsSource(a.rows)

	right := widget.NewDockPanel()
	right.AddChild(a.crumbs)
	right.AddChild(&fontGrid{DataGridWidget: a.grid, slot: &a.textCtx})

	split := widget.NewSplitPanel(widget.OrientationHorizontal)
	split.Position = 0.24
	split.SplitterSize = 4
	split.MinFirst, split.MinSecond = 160, 500
	split.AddChild(a.tree)
	split.AddChild(right)
	a.split = split
	a.welcome = newWelcome(a)

	b := body{DockPanel: widget.NewDockPanel(), app: a}
	b.SetBackgroundRole(widget.BackgroundWindow)
	b.AddChild(a.menu)
	b.AddChild(a.tbw)
	b.AddChild(status)
	b.AddChild(a.welcome)
	a.body = b.DockPanel
	a.shown = a.welcome

	a.root = widget.NewWindow(appName, w, h)
	a.root.ShowLocaleIndicator = false
	a.root.MinWidth, a.root.MinHeight = 800, 500
	a.root.AddChild(b)
	a.root.SetBounds(image.Rect(0, 0, w, h))
	cmd := func(fn func()) widget.ICommand { return widget.NewRelayCommand(fn) }
	a.root.InputBindings = []widget.InputBinding{
		{Key: widget.KeyO, Mods: widget.ModCtrl, Command: cmd(a.cmdOpen)},
		{Key: widget.KeyS, Mods: widget.ModCtrl, Command: cmd(a.cmdSave)},
		{Key: widget.KeyS, Mods: widget.ModCtrl | widget.ModShift, Command: cmd(a.cmdSaveAs)},
		{Key: widget.KeyE, Mods: widget.ModCtrl, Command: cmd(a.cmdExtract)},
		{Key: widget.KeyE, Mods: widget.ModCtrl | widget.ModShift, Command: cmd(a.cmdExtractAll)},
		{Key: widget.KeyR, Mods: widget.ModCtrl, Command: cmd(a.cmdReplace)},
		{Key: widget.KeyI, Mods: widget.ModCtrl, Command: cmd(a.cmdProperties)},
		{Key: widget.KeyDelete, Command: cmd(a.cmdDelete)},
		{Key: widget.KeyInsert, Command: cmd(a.cmdAddFiles)},
		{Key: widget.KeyF7, Command: cmd(a.cmdNewFolder)},
		{Key: widget.KeyF2, Command: cmd(a.cmdRename)},
		{Key: widget.KeyF6, Command: cmd(a.cmdMove)},
		{Key: widget.KeyBackspace, Command: cmd(a.goUp)},
		{Key: widget.KeyEnter, Mods: widget.ModAlt, Command: cmd(a.cmdEntryProperties)},
	}
	a.applyTexts()
	a.refreshChrome()
	return a
}

// ─── Ячейки ─────────────────────────────────────────────────────────────────

func cellTextY(r image.Rectangle) int { return r.Min.Y + (r.Dy()-14)/2 }

// drawNameCell — значок и имя.
func (a *App) drawNameCell(c datagrid.CellDrawContext) {
	row, ok := c.Item.(*Row)
	if !ok {
		return
	}
	r := c.Rect
	x := r.Min.X + 6
	if row.Icon != "" {
		c.DrawCtx.DrawImage(Icon(row.Icon, 16, c.TextColor), x, r.Min.Y+(r.Dy()-16)/2)
		x += 22
	}
	text := datagrid.EllipsizeText(c.DrawCtx, row.Name, r.Max.X-x-6, c.FontSize)
	c.DrawCtx.DrawTextSize(text, x, cellTextY(r), c.FontSize, c.TextColor)
}

// rightCell — текст по правому краю с отступом pad.
func rightCell(get func(*Row) string, pad int) datagrid.CellRenderer {
	return func(c datagrid.CellDrawContext) {
		row, ok := c.Item.(*Row)
		if !ok {
			return
		}
		s := get(row)
		if s == "" {
			return
		}
		r := c.Rect
		s = datagrid.EllipsizeText(c.DrawCtx, s, r.Dx()-6-pad, c.FontSize)
		w := c.DrawCtx.MeasureText(s, c.FontSize)
		c.DrawCtx.DrawTextSize(s, r.Max.X-pad-w, cellTextY(r), c.FontSize, c.TextColor)
	}
}

// ─── Язык, тема, значки ─────────────────────────────────────────────────────

func (a *App) textColor() color.RGBA { return widget.CurrentTheme().LabelText }

func (a *App) menuIcon(name string) image.Image { return Icon(name, 16, a.textColor()) }

// applyTexts переводит все подписи на текущий язык.
func (a *App) applyTexts() {
	for _, it := range a.tbItems {
		if it.text != "" {
			it.btn.Text = T(it.text)
		}
		it.btn.SetToolTip(T(it.tip))
	}
	a.upBtn.Text = T("tb.up")
	a.upBtn.SetToolTip(T("tip.up"))
	a.imgDD.SetToolTip(T("tip.imageSel"))
	a.applyHeaders()
	a.grid.Grid.EmptyStateText = T("grid.empty")
	a.tbw.SetBounds(a.tb.Bounds())
	a.tb.Invalidate()
	a.grid.Invalidate()
	a.applyIcons()
	a.buildMenus()
}

// applyHeaders — заголовки колонок под формат образа.
func (a *App) applyHeaders() {
	for _, c := range a.cols {
		key := c.key
		if c.efsKey != "" && a.isEFS() {
			key = c.efsKey
		}
		c.col.SetHeader(T(key))
	}
	a.grid.Invalidate()
}

// isEFS — открыт флеш-образ (только чтение).
func (a *App) isEFS() bool { return a.doc != nil && a.doc.IsEFS() }

// allowed — доступна ли правка cmd (save, saveas, replace, delete).
// У EFS: замена при наличии редактора, сохранение после правки.
func (a *App) allowed(cmd string) bool {
	if cmd == "add" || cmd == "rename" || cmd == "move" {
		return a.doc != nil && a.addWhyNot() == ""
	}
	if !a.isEFS() {
		return true
	}
	if cmd != "save" && cmd != "saveas" && cmd != "replace" && cmd != "delete" {
		return true
	}
	if cmd == "save" || cmd == "saveas" {
		return a.doc.Dirty()
	}
	return a.doc.Editable()
}

// applyIcons перерисовывает значки под цвет темы.
func (a *App) applyIcons() {
	fg := a.textColor()
	a.styleToolbar()
	for _, it := range a.tbItems {
		off := !a.allowed(it.icon) || a.doc == nil && it.icon != "open"
		it.btn.SetEnabled(!off)
		if off {
			it.btn.BorderColor = mix(a.pal().soft, a.pal().bg, 0.5)
			it.btn.Icon = DimIcon(it.icon, tbIconSize, fg) // обход ENGINE_ISSUES №9
		} else {
			it.btn.Icon = Icon(it.icon, tbIconSize, fg)
		}
		it.btn.Invalidate()
	}
	if a.openMB != nil {
		a.openMB.SetMenuEnabled(true)
	}
	a.applyUpIcon()
	a.styleViews()
	a.tree.Tree.CanUserDragNodes = a.allowed("move")
	a.root.SetIcon(Icon(IconImage, 16, fg))
	a.refreshTreeIcons()
}

// refreshTreeIcons: открытая папка у раскрытых узлов.
func (a *App) refreshTreeIcons() {
	fg := widget.CurrentTheme().TreeText
	for _, it := range a.treeItems {
		n, _ := it.Tag.(*Node)
		switch {
		case n != nil && n.Parent == nil:
			it.Icon = Icon(IconImage, 16, fg)
		case it.Expanded || n == a.cur:
			it.Icon = Icon(IconFolderOpen, 16, fg)
		default:
			it.Icon = Icon(IconFolder, 16, fg)
		}
	}
	a.tree.Invalidate()
}

// buildMenus собирает главное меню на текущем языке.
func (a *App) buildMenus() {
	ic := a.menuIcon
	file := widget.MenuBarItem{Text: T("menu.file"), Items: []widget.MenuItem{
		{Text: T("cmd.open"), Icon: ic("open"), Shortcut: "Ctrl+O", OnClick: a.cmdOpen},
		{Text: T("cmd.save"), Icon: ic("save"), Shortcut: "Ctrl+S", Disabled: !a.allowed("save"), OnClick: a.cmdSave},
		{Text: T("cmd.saveAs"), Icon: ic("saveas"), Shortcut: "Ctrl+Shift+S", Disabled: !a.allowed("saveas"), OnClick: a.cmdSaveAs},
		{Separator: true},
		{Text: T("menu.recent"), SubItems: a.recentMenuItems()},
		{Separator: true},
		{Text: T("cmd.imageProps"), Icon: ic("props"), Shortcut: "Ctrl+I", OnClick: a.cmdProperties},
		{Separator: true},
		{Text: T("cmd.exit"), Shortcut: "Alt+F4", OnClick: a.cmdExit},
	}}
	edit := widget.MenuBarItem{Text: T("menu.edit"), Items: []widget.MenuItem{
		{Text: T("cmd.replace"), Icon: ic("replace"), Shortcut: "Ctrl+R", Disabled: !a.allowed("replace"), OnClick: a.cmdReplace},
		{Text: T("cmd.delete"), Icon: ic("delete"), Shortcut: "Del", Disabled: !a.allowed("delete"), OnClick: a.cmdDelete},
		{Separator: true},
		{Text: a.addLabel("cmd.addFiles"), Icon: ic("add"), Shortcut: "Ins", Disabled: !a.allowed("add"), OnClick: a.cmdAddFiles},
		{Text: a.addLabel("cmd.addFolder"), Disabled: !a.allowed("add"), OnClick: a.cmdAddFolder},
		{Text: a.addLabel("cmd.newFolder"), Shortcut: "F7", Disabled: !a.allowed("add"), OnClick: a.cmdNewFolder},
		{Text: a.addLabel("cmd.newLink"), Disabled: !a.allowed("add"), OnClick: a.cmdNewLink},
		{Separator: true},
		{Text: a.addLabel("cmd.rename"), Shortcut: "F2", Disabled: !a.allowed("rename"), OnClick: a.cmdRename},
		{Text: a.addLabel("cmd.move"), Shortcut: "F6", Disabled: !a.allowed("move"), OnClick: a.cmdMove},
		{Separator: true},
		{Text: T("cmd.entryProps"), Icon: ic("props"), Shortcut: "Alt+Enter", OnClick: a.cmdEntryProperties},
	}}
	extract := widget.MenuBarItem{Text: T("menu.extract"), Items: []widget.MenuItem{
		{Text: T("cmd.view"), Icon: ic("view"), Shortcut: "Enter", OnClick: a.cmdView},
		{Text: T("cmd.extract"), Icon: ic("extract"), Shortcut: "Ctrl+E", OnClick: a.cmdExtract},
		{Text: T("cmd.extractAll"), Icon: ic("extractall"), Shortcut: "Ctrl+Shift+E", OnClick: a.cmdExtractAll},
	}}
	images := widget.MenuBarItem{Text: T("menu.image"), Items: a.imageMenuItems()}
	themeItem := func(key string, m ThemeMode) widget.MenuItem {
		return widget.MenuItem{Text: T(key), Checkable: true, RadioGroup: "theme", Checked: a.themeMode == m,
			OnClick: func() { a.SetThemeMode(m, true) }}
	}
	langItem := func(key string, l Lang) widget.MenuItem {
		return widget.MenuItem{Text: T(key), Checkable: true, RadioGroup: "lang", Checked: CurrentLang() == l,
			OnClick: func() { a.SetLanguage(l, true) }}
	}
	view := widget.MenuBarItem{Text: T("menu.view"), Items: []widget.MenuItem{
		{Text: T("menu.theme"), SubItems: []widget.MenuItem{
			themeItem("theme.system", ThemeSystem), themeItem("theme.light", ThemeLight), themeItem("theme.dark", ThemeDark),
		}},
		{Text: T("menu.lang"), SubItems: []widget.MenuItem{langItem("lang.ru", LangRU), langItem("lang.en", LangEN)}},
	}}
	help := widget.MenuBarItem{Text: T("menu.help"), Items: []widget.MenuItem{
		{Text: T("cmd.about"), OnClick: func() { a.mb.ShowInfo(T("about.title"), T("about.text")) }},
	}}
	a.menu.SetMenus(file, edit, extract, images, view, help)
	a.fixMenuBounds()
	if a.welcome != nil {
		a.welcome.refresh()
	}
}

// fixMenuBounds: обход ENGINE_ISSUES №8 (меню раздувает раскладку).
func (a *App) fixMenuBounds() {
	a.menu.Dismiss()
	if b := a.menu.Bounds(); b.Dy() != 28 {
		a.menu.SetBounds(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+28))
		a.root.SetBounds(a.root.Bounds())
		a.root.Invalidate()
	}
}

// Dark — действующая тема тёмная.
func (a *App) Dark() bool {
	switch a.themeMode {
	case ThemeDark:
		return true
	case ThemeLight:
		return false
	}
	return a.sysDark
}

// SetThemeMode применяет тему; persist — записать в конфиг.
func (a *App) SetThemeMode(m ThemeMode, persist bool) {
	a.themeMode = m
	a.menu.Dismiss()
	t := widget.Win11LightTheme()
	if a.Dark() {
		t = widget.Win11DarkTheme()
	}
	a.eng.SetTheme(t)
	a.imgDD.ApplyTheme(t) // вне дерева, пока скрыт
	a.tree.Tree.Theme.FocusBorderColor = t.Border
	a.applyIcons()
	a.buildMenus()
	a.showSlack()
	a.root.Invalidate()
	if persist {
		a.cfg.Theme = string(m)
		a.saveConfig()
	}
}

// SetSystemDark — тема ОС сменилась.
func (a *App) SetSystemDark(dark bool) {
	a.sysDark = dark
	if a.themeMode == ThemeSystem {
		a.SetThemeMode(ThemeSystem, false)
	}
}

// SetLanguage переключает язык на лету.
func (a *App) SetLanguage(l Lang, persist bool) {
	a.menu.Dismiss()
	SetLang(l)
	a.applyTexts()
	if a.doc != nil {
		sel := a.selectedPath()
		a.rebuildTree()
		a.showDir(a.cur, sel)
		a.updateImageUI()
	}
	a.refreshChrome()
	if persist {
		a.cfg.Lang = l.Code()
		a.saveConfig()
	}
}

func (a *App) saveConfig() {
	if err := SaveConfig(a.cfgPath, a.cfg); err != nil {
		a.log.Warn("настройки не сохранены", "path", a.cfgPath, "err", err)
	}
}

// ─── Показ ──────────────────────────────────────────────────────────────────

func (a *App) setMsg(s string) { a.msgLbl.SetText(s) }

func (a *App) title() string {
	t := appName
	if a.doc != nil {
		t += " — " + a.doc.Name
		if a.doc.Dirty() {
			t += "*"
		}
	}
	return t
}

func (a *App) refreshChrome() {
	if a.win != nil {
		a.win.SetTitle(a.title())
	} else {
		a.root.SetTitle(a.title())
	}
	a.infoLbl.SetText(a.statusInfo())
	a.showSlack()
	a.applyIcons()
}

func checksumText(c qnxifs.Checksums, ok bool) string {
	switch {
	case !ok:
		return T("sum.none")
	case c.Valid():
		return T("sum.ok")
	}
	return T("sum.bad")
}

func (a *App) statusInfo() string {
	if a.doc == nil {
		return T("st.hint")
	}
	if a.isEFS() {
		return a.efsStatus()
	}
	img := a.doc.Image()
	comp := T("st.bare")
	if img.Startup != nil {
		comp = Tf("st.comp", img.Startup.Compress.String())
	}
	parts := []string{
		a.doc.Name,
		comp,
		img.Endian.String() + "-endian",
		Tf("st.entries", len(img.Entries)),
		HumanSize(img.TotalSize() - img.StartupOffset),
		Tf("st.imgSum", checksumText(img.ImageChecksum())),
	}
	if a.doc.Path == "" {
		parts[0] = T("st.demo")
	}
	if n := len(a.doc.Images); n > 1 {
		parts[0] += "  ·  " + Tf("st.imageN", a.doc.Active+1, n)
	}
	if img.Startup != nil {
		parts = append(parts, Tf("st.startupSum", checksumText(img.StartupChecksum())))
	}
	if m := a.markChip(); m != "" {
		parts = append(parts, m)
	}
	if b := a.bootChip(); b != "" {
		parts = append(parts, b)
	}
	if a.doc.ReadOnly != nil {
		parts = append(parts, T("st.readOnly"))
	}
	if a.doc.Dirty() {
		parts = append(parts, T("st.modified"))
	}
	return strings.Join(parts, "  ·  ")
}

// setDoc показывает документ; dir — каталог, который открыть.
func (a *App) setDoc(d *Document, dir, sel string) {
	a.doc = d
	a.cur = nil
	a.showMain(true)
	a.applyHeaders()
	a.applyIcons()
	a.rebuildTree()
	a.showDir(d.Tree.NearestExisting(dir), sel)
	a.updateImageUI()
	a.refreshChrome()
}

func (a *App) rebuildTree() {
	old := a.treeItems
	a.treeItems = map[string]*tv.TreeViewItem{}
	var mk func(n *Node) *tv.TreeViewItem
	mk = func(n *Node) *tv.TreeViewItem {
		text := n.Name
		if n.Parent == nil {
			text = "/"
			if mp := a.doc.Mountpoint(); mp != "" && mp != "/" {
				text = "/ (" + mp + ")"
			}
		}
		it := tv.NewItem(text)
		it.Tag = n
		if o := old[n.Path]; o != nil {
			it.Expanded = o.Expanded
		}
		for _, c := range n.Dirs() {
			it.AddChild(mk(c))
		}
		a.treeItems[n.Path] = it
		return it
	}
	rootItem := mk(a.doc.Tree)
	rootItem.Expanded = true
	a.tree.Tree.SetRoots([]*tv.TreeViewItem{rootItem})
	a.refreshTreeIcons()
}

func (a *App) selectTree(n *Node) {
	it := a.treeItems[n.Path]
	if it == nil {
		return
	}
	if a.tree.Tree.SelectedItem() != it {
		for p := it.Parent(); p != nil; p = p.Parent() {
			a.tree.Tree.ExpandItem(p)
		}
		a.tree.Tree.SetSelectedItem(it)
	}
	a.refreshTreeIcons()
}

// classOf — вид записи для значка и типа.
func (a *App) classOf(n *Node) FileClass {
	boot := n.Entry != nil && n.Entry.Kind == qnxifs.KindFile && a.doc.IsBootFile(n.Entry)
	return Classify(n, headOf(a.doc, n), boot)
}

func (a *App) rowFor(n *Node) *Row {
	cl := a.classOf(n)
	r := &Row{node: n, Name: n.Name, Icon: cl.Icon, Type: T(cl.TypeKey)}
	e := n.Entry
	if e == nil {
		r.Mode = "—"
		r.Size = Tf("row.items", len(n.Children))
		return r
	}
	r.Mode = FormatMode(e.Mode)
	r.Owner = fmt.Sprintf("%d/%d", e.UID, e.GID)
	r.Mtime = FormatTime(e.Mtime, a.loc)
	r.Inode = fmt.Sprint(e.Ino & inoMask)
	x := a.doc.EFSEntry(e)
	if x == nil && e.Kind == qnxifs.KindFile {
		r.Offset = FormatHex(e.Offset)
	}
	if x != nil {
		r.Inode = ""
		if len(x.Extents) > 0 {
			r.Offset = fmt.Sprint(len(x.Extents))
		}
		if !x.First.IsNull() {
			r.Inode = x.First.String()
		}
		if x.Compressed {
			r.Type += T("row.compressed")
		}
	}
	switch e.Kind {
	case qnxifs.KindFile:
		r.Size = FormatSize(e.Size)
	case qnxifs.KindDir:
		r.Size = Tf("row.items", len(n.Children))
	case qnxifs.KindSymlink:
		r.Name = n.Name + " → " + e.Target
	case qnxifs.KindChar, qnxifs.KindBlock:
		r.Size = fmt.Sprintf("%d, %d", e.Rdev>>8&0xfff, e.Rdev&0xff)
	}
	return r
}

func (a *App) sortNodes(nodes []*Node) {
	key := func(n *Node) (int64, string) {
		e := n.Entry
		switch a.sortKey {
		case "name":
			return 0, strings.ToLower(n.Name)
		case "type":
			return 0, T(a.classOf(n).TypeKey)
		}
		if e == nil {
			return -1, ""
		}
		switch a.sortKey {
		case "size":
			if e.Kind == qnxifs.KindFile {
				return int64(e.Size), ""
			}
			return int64(len(n.Children)), ""
		case "mode":
			return int64(e.Mode & 0o7777), ""
		case "owner":
			return int64(e.UID)<<32 | int64(e.GID), ""
		case "mtime":
			return int64(e.Mtime), ""
		}
		if x := a.doc.EFSEntry(e); x != nil {
			switch a.sortKey {
			case "offset":
				return int64(len(x.Extents)), ""
			case "ino":
				return int64(x.First.Logical)<<16 | int64(x.First.Index), ""
			}
		}
		switch a.sortKey {
		case "offset":
			return int64(e.Offset), ""
		case "ino":
			return int64(e.Ino & inoMask), ""
		}
		return 0, strings.ToLower(n.Name)
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		x, y := nodes[i], nodes[j]
		if x.IsDir() != y.IsDir() {
			return x.IsDir()
		}
		xn, xs := key(x)
		yn, ys := key(y)
		less, more := xn < yn || xn == yn && xs < ys, xn > yn || xn == yn && xs > ys
		if !less && !more {
			return strings.ToLower(x.Name) < strings.ToLower(y.Name)
		}
		if a.sortDesc {
			return more
		}
		return less
	})
}

// showDir показывает каталог; sel — путь строки для выделения.
func (a *App) showDir(n *Node, sel string) {
	if n == nil || a.doc == nil {
		return
	}
	a.cur = n
	nodes := append([]*Node(nil), n.Children...)
	a.sortNodes(nodes)
	items := make([]any, 0, len(nodes)+1)
	selIdx := -1
	if n.Parent != nil {
		items = append(items, &Row{Name: "..", Type: T("row.up"), Icon: IconFolderOpen, node: n.Parent, up: true})
	}
	for _, c := range nodes {
		if selIdx < 0 && c.Path == sel {
			selIdx = len(items)
		}
		items = append(items, a.rowFor(c))
	}
	a.rows.SetItems(items)
	if selIdx >= 0 {
		a.grid.Grid.SetSelectedIndex(selIdx)
	}
	a.upBtn.SetEnabled(n.Parent != nil)
	a.crumbs.SetPath(n)
	a.applyUpIcon()
	a.selectTree(n)
	// обход ENGINE_ISSUES №1: модель не будит перерисовку
	a.grid.Invalidate()
	a.tree.Invalidate()
	a.log.Debug("каталог", "path", DisplayPath(n.Path), "entries", len(nodes))
}

func (a *App) selectedRow() *Row {
	r, _ := a.grid.Grid.SelectedItem().(*Row)
	return r
}

// selectedNode — выбранная запись (не «..»).
func (a *App) selectedNode() *Node {
	if r := a.selectedRow(); r != nil && !r.up {
		return r.node
	}
	return nil
}

func (a *App) selectedPath() string {
	if n := a.selectedNode(); n != nil {
		return n.Path
	}
	return ""
}

func (a *App) updateMsgForSelection() {
	n := a.selectedNode()
	if n == nil {
		return
	}
	if n.Entry == nil {
		a.setMsg(Tf("msg.synthetic", n.Name))
		return
	}
	switch n.Entry.Kind {
	case qnxifs.KindFile:
		a.setMsg(fmt.Sprintf("%s — %s", n.Name, HumanSize(n.Entry.Size)))
	case qnxifs.KindSymlink:
		a.setMsg(fmt.Sprintf("%s → %s", n.Name, n.Entry.Target))
	default:
		a.setMsg("")
	}
}

func (a *App) activate(r *Row) {
	switch {
	case r.up:
		a.goUp()
	case r.node.IsDir():
		a.showDir(r.node, "")
	default:
		a.viewNode(r.node)
	}
}

func (a *App) goUp() {
	if a.cur != nil && a.cur.Parent != nil {
		from := a.cur.Path
		a.showDir(a.cur.Parent, from)
	}
}

func (a *App) rowMenu(item any, _ int) []widget.MenuItem {
	r, ok := item.(*Row)
	if !ok || r.up {
		return nil
	}
	a.grid.Grid.SetSelectedIndex(a.rowIndex(r))
	n := r.node
	isFile := n.Entry != nil && n.Entry.Kind == qnxifs.KindFile
	open, openIcon := T("cmd.openDir"), IconFolderOpen
	if isFile {
		open, openIcon = T("cmd.view"), "view"
	}
	ic := a.menuIcon
	return []widget.MenuItem{
		{Text: open, Icon: ic(openIcon), Shortcut: "Enter", OnClick: func() { a.activate(r) }},
		{Text: T("cmd.extract"), Icon: ic("extract"), Shortcut: "Ctrl+E", Disabled: !isFile, OnClick: a.cmdExtract},
		{Text: T("cmd.replace"), Icon: ic("replace"), Shortcut: "Ctrl+R", Disabled: !isFile || !a.allowed("replace"), OnClick: a.cmdReplace},
		{Separator: true},
		{Text: T("cmd.rename"), Shortcut: "F2", Disabled: !a.allowed("rename"), OnClick: func() { a.renameNode(n) }},
		{Text: T("cmd.move"), Shortcut: "F6", Disabled: !a.allowed("move"), OnClick: func() { a.movePicker(n) }},
		{Text: T("cmd.delete"), Icon: ic("delete"), Shortcut: "Del", Disabled: !a.allowed("delete"), OnClick: a.cmdDelete},
		{Separator: true},
		{Text: T("cmd.addHere"), SubItems: a.addMenuItems(rowDir(a, n))},
		{Separator: true},
		{Text: T("cmd.entryProps"), Icon: ic("props"), Shortcut: "Alt+Enter", OnClick: func() { a.entryProperties(n) }},
	}
}

// rowDir — каталог строки или текущий.
func rowDir(a *App, n *Node) *Node {
	if n.IsDir() {
		return n
	}
	return a.addTarget()
}

// addMenuItems — команды добавления в каталог dir.
func (a *App) addMenuItems(dir *Node) []widget.MenuItem {
	off := !a.allowed("add")
	ic := a.menuIcon
	return []widget.MenuItem{
		{Text: T("cmd.addFiles"), Icon: ic("add"), Shortcut: "Ins", Disabled: off, OnClick: func() { a.addFilesTo(dir) }},
		{Text: T("cmd.addFolder"), Disabled: off, OnClick: func() { a.addFolderTo(dir) }},
		{Text: T("cmd.newFolder"), Shortcut: "F7", Disabled: off, OnClick: func() { a.newFolderIn(dir) }},
	}
}

func (a *App) rowIndex(r *Row) int {
	for i, it := range a.rows.Items() {
		if it == r {
			return i
		}
	}
	return -1
}

// ─── Фоновые операции ───────────────────────────────────────────────────────

// background выполняет work вне UI; done — на горутине движка.
func (a *App) background(status string, work func() func()) {
	a.busy = true
	a.setMsg("⏳ " + status)
	finish := func(done func()) {
		a.busy = false
		a.setMsg("")
		done()
		a.refreshChrome()
	}
	if !a.async {
		finish(work())
		return
	}
	go func() {
		done := work()
		a.eng.Post(func() { finish(done) })
	}()
}

func (a *App) guard() bool {
	if a.busy {
		a.setMsg(T("msg.wait"))
		return false
	}
	return true
}

func (a *App) needDoc() bool {
	if !a.guard() {
		return false
	}
	if a.doc == nil {
		a.mb.ShowInfo(appName, T("msg.openFirst"))
		return false
	}
	return true
}

// refuse: правка cmd недоступна — сообщить и отказать.
func (a *App) refuse(cmd string) bool {
	if a.allowed(cmd) {
		return false
	}
	msg := T("msg.efsLocked")
	if a.doc.eedErr != nil {
		msg += "\n" + a.doc.eedErr.Error()
	}
	if cmd == "save" || cmd == "saveas" {
		msg = T("msg.noChanges")
	}
	a.setMsg(strings.SplitN(msg, "\n", 2)[0])
	a.mb.ShowInfo(appName, msg)
	return true
}

func (a *App) showErr(what string, err error) {
	if a.showBootErr(what, err) {
		return
	}
	a.log.Error(what, "err", err)
	a.mb.ShowError(appName, what+"\n"+err.Error())
}

// ─── Открытие и сохранение ──────────────────────────────────────────────────

// askSave спрашивает про несохранённое и вызывает next.
func (a *App) askSave(next func()) {
	if a.doc == nil || !a.doc.Dirty() {
		next()
		return
	}
	a.mb.ShowSeverity(appName, Tf("ask.save", a.doc.Name), widget.SeverityWarning, widget.MBYesNoCancel, func(r widget.MessageBoxResult) {
		switch r {
		case widget.MBResultYes:
			a.save(a.doc.Path, next)
		case widget.MBResultNo:
			next()
		}
	})
}

func (a *App) cmdOpen() {
	if !a.guard() {
		return
	}
	a.askSave(func() {
		opts := widget.FileDialogOptions{
			Title:    T("dlg.openTitle"),
			Filters:  openFilters(),
			StartDir: a.startDir(DirImage),
		}
		a.mb.ShowOpenFile(opts, func(path string, ok bool) {
			if ok {
				a.openPath(path)
			}
		})
	})
}

// openPath читает и разбирает образ в фоне.
func (a *App) openPath(path string) {
	idx := a.StartImage
	a.StartImage = 0
	format := a.Format
	a.background(Tf("msg.opening", filepath.Base(path)), func() func() {
		start := time.Now()
		data, err := os.ReadFile(path)
		var d *Document
		if err == nil {
			d, err = OpenDocumentAs(path, filepath.Base(path), data, idx, format)
		}
		return func() {
			if err != nil {
				a.showErr(Tf("err.open", filepath.Base(path)), err)
				return
			}
			a.log.Info("образ открыт", "path", path, "format", d.Format, "images", len(d.Images), "active", d.Active+1,
				"entries", len(d.Entries()), "took", time.Since(start))
			a.setDoc(d, "", "")
			a.rememberFile(path)
			switch {
			case d.ReadOnly != nil && d.IsEFS():
				a.mb.ShowWarning(appName, T("msg.efsLocked")+"\n"+d.ReadOnly.Error())
			case d.ReadOnly != nil:
				a.mb.ShowWarning(appName, Tf("err.readOnly", d.ReadOnly.Error()))
			}
			a.setMsg(Tf("msg.opened", d.Name))
		}
	})
}

// OpenDemo открывает встроенный образ.
func (a *App) OpenDemo() error {
	name, data := "demo.ifs", DemoContainer()
	if a.Format == FormatEFS {
		name, data = "demo.efs", DemoEFS()
	}
	d, err := OpenDocument("", name, data, a.StartImage)
	if err != nil {
		return err
	}
	a.setDoc(d, "", "")
	return nil
}

func (a *App) cmdSave() {
	if !a.needDoc() || a.refuse("save") {
		return
	}
	a.save(a.doc.Path, nil)
}

func (a *App) cmdSaveAs() {
	if !a.needDoc() || a.refuse("saveas") {
		return
	}
	a.saveAs(nil)
}

func (a *App) saveAs(next func()) {
	ext := a.doc.DefaultExt()
	opts := widget.FileDialogOptions{Title: T("dlg.saveAs"), InitialName: a.doc.Name,
		StartDir: a.startDir(DirImage), Filters: saveFilters(a.doc.IsEFS(), ext)}
	a.mb.ShowSaveFile(opts, func(path string, ok bool) {
		if ok {
			if filepath.Ext(path) == "" {
				path += ext
			}
			a.save(path, next)
		}
	})
}

// save пишет образ в path; поверх оригинала — с разовой .bak.
func (a *App) save(path string, next func()) {
	if path == "" {
		a.saveAs(next)
		return
	}
	doc := a.doc
	same := doc.Path != "" && sameFile(doc.Path, path)
	dir, sel := a.cur.Path, a.selectedPath()
	a.background(Tf("msg.saving", filepath.Base(path)), func() func() {
		start := time.Now()
		data, err := doc.Bytes()
		took := time.Since(start)
		var made bool
		var nd *Document
		if err == nil {
			made, err = SaveImage(path, data, same)
		}
		if err == nil {
			nd, err = OpenDocumentAs(path, filepath.Base(path), data, doc.Active, doc.Format)
			if err != nil {
				err = Errf("err.readBack", err)
			}
		}
		return func() {
			if errors.Is(err, qnxifs.ErrNoSpace) {
				a.showNoSpace(T("err.saveRefused"), err)
				return
			}
			if err != nil {
				a.showErr(Tf("err.save", filepath.Base(path)), err)
				return
			}
			a.log.Info("образ сохранён", "path", path, "bytes", len(data), "backup", made, "encode", took)
			a.setDoc(nd, dir, sel)
			a.rememberFile(path)
			msg := Tf("msg.saved", filepath.Base(path))
			if made {
				msg += Tf("msg.backup", filepath.Base(BackupPath(path)))
			}
			a.setMsg(msg)
			if next != nil {
				next()
			}
		}
	})
}

func sameFile(a, b string) bool {
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && strings.EqualFold(x, y)
}

func (a *App) cmdExit() {
	if !a.guard() {
		return
	}
	a.askSave(func() {
		if a.win != nil {
			a.rememberSize()
			a.win.Close()
		}
	})
}

// rememberSize сохраняет размер окна в конфиг.
func (a *App) rememberSize() {
	w, h := a.eng.CanvasSize()
	if w < 800 || h < 500 || w == a.cfg.Width && h == a.cfg.Height {
		return
	}
	a.cfg.Width, a.cfg.Height = w, h
	a.saveConfig()
}

// ─── Извлечение ─────────────────────────────────────────────────────────────

func (a *App) selectedFile() *Node {
	n := a.selectedNode()
	if n == nil || n.Entry == nil || n.Entry.Kind != qnxifs.KindFile {
		a.mb.ShowInfo(appName, T("msg.selectFile"))
		return nil
	}
	return n
}

func (a *App) cmdView() {
	if !a.needDoc() {
		return
	}
	if r := a.selectedRow(); r != nil {
		a.activate(r)
		return
	}
	a.mb.ShowInfo(appName, T("msg.selectFile"))
}

func (a *App) cmdExtract() {
	if !a.needDoc() {
		return
	}
	n := a.selectedFile()
	if n == nil {
		return
	}
	data, err := a.doc.ReadFile(n)
	if err != nil {
		a.showErr(T("err.read"), err)
		return
	}
	opts := widget.FileDialogOptions{Title: T("dlg.extract"), InitialName: SanitizeComponent(n.Name), StartDir: a.startDir(DirExtract)}
	a.mb.ShowSaveFile(opts, func(path string, ok bool) {
		if !ok {
			return
		}
		a.rememberDir(DirExtract, filepath.Dir(path))
		if err := WriteAtomic(path, data); err != nil {
			a.showErr(T("err.write"), err)
			return
		}
		a.log.Info("файл извлечён", "entry", n.Path, "to", path)
		a.setMsg(Tf("msg.extracted", n.Name, HumanSize(len(data))))
	})
}

func (a *App) cmdExtractAll() {
	if !a.needDoc() {
		return
	}
	a.mb.ShowPickFolder(widget.FileDialogOptions{Title: T("dlg.extractDir"), StartDir: a.startDir(DirExtract)}, func(dir string, ok bool) {
		if ok {
			a.rememberDir(DirExtract, dir)
			a.extractAllTo(dir)
		}
	})
}

func (a *App) extractAllTo(dir string) {
	doc := a.doc
	a.background(Tf("msg.extracting", dir), func() func() {
		st, err := ExtractAll(doc.Entries(), doc.ReadEntry, dir)
		return func() {
			if err != nil {
				a.showErr(T("err.extract"), err)
				return
			}
			a.log.Info("извлечение", "dir", dir, "files", st.Files, "skipped", st.Skipped, "rejected", st.Rejected, "failed", st.Failed)
			msg := Tf("extract.summary", st.Files, HumanSize(int(st.Bytes)), st.Dirs, st.Skipped)
			if st.Renamed > 0 {
				msg += Tf("extract.renamed", st.Renamed)
			}
			if st.Rejected > 0 {
				msg += Tf("extract.rejected", st.Rejected, strings.Join(st.RejectedExamples, ", "))
			}
			if st.Failed > 0 {
				msg += Tf("extract.failed", st.Failed, st.FirstErr)
				a.mb.ShowWarning(T("extract.doneErr"), msg)
			} else {
				a.mb.ShowInfo(T("extract.done"), msg)
			}
			a.setMsg(Tf("msg.extractedN", st.Files, dir))
		}
	})
}

// ─── Правка ─────────────────────────────────────────────────────────────────

func (a *App) afterEdit(sel string) {
	dir := ""
	if a.cur != nil {
		dir = a.cur.Path
	}
	a.setDoc(a.doc, dir, sel)
	a.updateSlack(true)
}

func (a *App) cmdDelete() {
	if !a.needDoc() || a.refuse("delete") {
		return
	}
	n := a.selectedNode()
	if n == nil {
		a.mb.ShowInfo(appName, T("msg.selectEntry"))
		return
	}
	a.deleteNode(n)
}

func (a *App) deleteNode(n *Node) {
	if !a.needDoc() || a.refuse("delete") {
		return
	}
	name := DisplayPath(n.Path)
	ask := func(title, msg string, tree bool) {
		a.mb.ShowSeverity(title, msg, widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
			if r != widget.MBResultYes {
				return
			}
			if a.isEFS() {
				a.confirmEFS("", func() { a.doDelete(n, tree) })
				return
			}
			a.doDelete(n, tree)
		})
	}
	if !a.isEFS() && a.refuseBootDelete(n) {
		return
	}
	warn := a.deleteRefsText(n)
	switch cnt := n.CountDescendants(); {
	case !n.IsDir():
		ask(T("del.title"), Tf("del.file", name)+warn, false)
	case cnt == 0:
		ask(T("del.title"), Tf("del.emptyDir", name)+warn, false)
	default:
		ask(T("del.treeTitle"), Tf("del.tree", name, cnt)+warn, true)
	}
}

func (a *App) doDelete(n *Node, tree bool) {
	var err error
	cnt := 1
	if tree {
		cnt, err = a.doc.DeleteTree(n)
	} else {
		err = a.doc.Delete(n)
	}
	a.afterEdit("")
	if err != nil && a.isEFS() {
		a.log.Error("удаление EFS", "path", n.Path, "err", err)
		text := efsErrText(err)
		a.setMsg(strings.SplitN(text, "\n", 2)[0])
		a.mb.ShowError(Tf("err.delete", DisplayPath(n.Path)), text)
		return
	}
	if err != nil {
		a.showErr(Tf("err.delete", DisplayPath(n.Path)), err)
		return
	}
	a.log.Info("удалено", "path", n.Path, "count", cnt)
	a.setMsg(Tf("msg.deleted", cnt, DisplayPath(n.Path)))
}

func (a *App) cmdReplace() {
	if !a.needDoc() || a.refuse("replace") {
		return
	}
	n := a.selectedFile()
	if n == nil {
		return
	}
	opts := widget.FileDialogOptions{Title: Tf("dlg.replace", n.Name), StartDir: a.startDir(DirReplace),
		Filters: []widget.FileFilter{{Label: T("filter.all"), Exts: []string{"*"}}}}
	a.mb.ShowOpenFile(opts, func(path string, ok bool) {
		if ok {
			a.rememberDir(DirReplace, filepath.Dir(path))
			a.replaceFromFile(n, path)
		}
	})
}

func (a *App) replaceFromFile(n *Node, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		a.showErr(T("err.read"), err)
		return
	}
	a.replaceWith(n, data, filepath.Base(path))
}

// replaceWith заменяет содержимое и сообщает итог.
func (a *App) replaceWith(n *Node, data []byte, src string) {
	if a.isEFS() {
		a.replaceEFS(n, data, src)
		return
	}
	if n.Entry != nil && a.doc.IsBootFile(n.Entry) {
		a.confirmBootReplace(n, src, func() { a.replaceIFS(n, data, src, qnxifs.ELFRaw) })
		return
	}
	if !isELF(data) {
		a.replaceIFS(n, data, src, qnxifs.ELFRaw)
		return
	}
	pick := a.elfSelector(askWidth)
	a.elfPick = pick
	msg := Tf("rep.elfAsk", DisplayPath(n.Path), src)
	pick.dlg = a.askButtons(T("rep.elfTitle"), msg, pick.parts, []string{T("rep.ok"), T("dlg.cancel")}, func(i int) {
		a.elfPick = nil
		if i == 0 {
			a.keepELFMode(pick.mode())
			a.replaceIFS(n, data, src, pick.mode())
		}
	})
}

// replaceIFS заменяет файл IFS в выбранном режиме ELF.
func (a *App) replaceIFS(n *Node, data []byte, src string, mode qnxifs.ELFMode) {
	info, err := a.doc.ReplaceELF(n, data, mode)
	a.afterEdit(n.Path)
	if err != nil {
		switch {
		case errors.Is(err, qnxifs.ErrTooLarge):
			err = Errf("err.tooLarge", err)
		case errors.Is(err, qnxifs.ErrELFUnsupported), errors.Is(err, qnxifs.ErrNotELF):
			err = fmt.Errorf("%s\n%w", T("elf.failed"), err)
		}
		a.showErr(Tf("err.replace", DisplayPath(n.Path)), err)
		return
	}
	var note string
	if info.InPlace {
		note = Tf("rep.inPlace", n.Name, FormatSize(info.OldSize), FormatSize(info.NewSize), FormatHex(info.NewOffset))
	} else {
		note = Tf("rep.moved", n.Name, FormatHex(info.OldOffset), FormatHex(info.NewOffset), FormatSize(info.OldSize), FormatSize(info.NewSize))
	}
	var list []ELFItem
	if isELF(data) {
		list = []ELFItem{{n.Path, info.ELF}}
		done, raw := elfCounts(list)
		note += "; " + Tf("elf.counts", done, raw)
	}
	a.log.Info("файл заменён", "entry", n.Path, "src", src, "inPlace", info.InPlace, "boot", info.BootFile, "elf", info.ELF.Processed)
	a.setMsg(note)
	if info.BootFile {
		a.mb.ShowWarning(T("rep.bootTitle"), Tf("rep.boot", DisplayPath(n.Path), note))
		return
	}
	a.showELFResult(list, mode)
}

// onDrop: файл на файловую строку — замена, иначе открытие.
func (a *App) onDrop(x, y int, paths []string) {
	if len(paths) == 0 || !a.guard() {
		return
	}
	if a.doc != nil && len(paths) == 1 && image.Pt(x, y).In(a.grid.Bounds()) {
		if row := a.grid.Grid.RowIndexAtY(y); row >= 0 {
			if r, ok := a.grid.Grid.ItemAtRow(row).(*Row); ok && !r.up && r.node.Entry != nil && r.node.Entry.Kind == qnxifs.KindFile {
				n, src := r.node, paths[0]
				a.grid.Grid.SetSelectedIndex(row)
				if a.refuse("replace") {
					return
				}
				a.mb.ShowQuestion(T("drop.title"), Tf("drop.ask", DisplayPath(n.Path), filepath.Base(src)), func(res widget.MessageBoxResult) {
					if res == widget.MBResultYes {
						a.replaceFromFile(n, src)
					}
				})
				return
			}
		}
	}
	if dir := a.dropDir(x, y); dir != nil {
		a.addLocal(dir, paths)
		return
	}
	path := paths[0]
	a.askSave(func() { a.openPath(path) })
}

// dropDir — каталог под точкой сброса; nil — не добавление.
func (a *App) dropDir(x, y int) *Node {
	if a.doc == nil || a.addWhyNot() != "" {
		return nil
	}
	pt := image.Pt(x, y)
	switch {
	case pt.In(a.grid.Bounds()):
		if row := a.grid.Grid.RowIndexAtY(y); row >= 0 {
			if r, ok := a.grid.Grid.ItemAtRow(row).(*Row); ok && !r.up && r.node.IsDir() {
				return r.node
			}
		}
		return a.addTarget()
	case pt.In(a.tree.Bounds()):
		if it := a.tree.Tree.ItemAtY(y); it != nil {
			if n, ok := it.Tag.(*Node); ok {
				return n
			}
		}
		return a.addTarget()
	}
	return nil
}
