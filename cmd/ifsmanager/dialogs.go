package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/widget/datagrid"
	qnxifs "github.com/oops1/qnxfs/ifs"
	"golang.org/x/image/font/gofont/gomono"
)

// registerFonts подключает системные шрифты, если есть.
func registerFonts(eng *engine.Engine) (f fontSet) {
	eng.RegisterFont("GoMono", gomono.TTF)
	f.mono = "GoMono"
	dir := os.Getenv("WINDIR")
	if dir == "" {
		return
	}
	fonts := filepath.Join(dir, "Fonts")
	reg := func(name, file string) bool { return eng.RegisterFontFile(name, filepath.Join(fonts, file)) == nil }
	// Consolas раньше Cascadia: та переменная, движок берёт базовое начертание.
	switch {
	case reg("Consolas", "consola.ttf"):
		f.mono = "Consolas"
	case reg("CascadiaMono", "CascadiaMono.ttf"):
		f.mono = "CascadiaMono"
	}
	if reg("SegoeUI", "segoeui.ttf") {
		eng.SetDefaultFont("SegoeUI")
		reg("SegoeUI-Bold", "segoeuib.ttf")
		if reg("SegoeUI-Semibold", "seguisb.ttf") {
			f.semi = "SegoeUI-Semibold"
		}
	}
	return
}

// dialogFrame — тянущийся диалог: шапка, содержимое, кнопка «Закрыть».
func (a *App) dialogFrame(title, header string, content widget.Widget, w, h int) (*widget.Dialog, *widget.Button) {
	dlg := widget.NewDialog(title, w, h)
	dlg.SetResizable(true)
	dlg.SetMinSize(420, 300)

	dock := widget.NewDockPanel()
	for i, line := range strings.SplitN(header, "\n", 2) {
		if line == "" {
			continue
		}
		lbl := widget.NewLabel(line, widget.CurrentTheme().LabelText)
		if i == 0 {
			lbl.FontName = a.fonts.semi
			lbl.Bold = a.fonts.semi == ""
		}
		lbl.Muted = i > 0
		lbl.PaddingX, lbl.PaddingY = 16, 4
		lbl.SetDock(widget.DockTop)
		lbl.SetBounds(image.Rect(0, 0, w, 26))
		dock.AddChild(lbl)
	}
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 64))
	buttons.Padding = 16
	buttons.AddStretch()
	closeBtn := widget.NewButton(T("dlg.close"))
	closeBtn.SetBounds(image.Rect(0, 0, 120, 32))
	closeBtn.OnClick = func() { a.eng.CloseModal(dlg) }
	buttons.AddChild(closeBtn)
	dock.AddChild(buttons)
	dock.AddChild(newInset(content, 16, 8, 16, 0))

	dlg.DefaultAction = func() { a.eng.CloseModal(dlg) }
	dlg.SetContent(dock)
	return dlg, closeBtn
}

// showDialog показывает диалог; primary — основная кнопка.
func (a *App) showDialog(dlg *widget.Dialog, primary *widget.Button) {
	a.eng.ShowModal(dlg)
	if primary != nil {
		accent(primary) // тема модального окна сбрасывает цвета
	}
}

// viewNode открывает просмотр файла.
func (a *App) viewNode(n *Node) {
	if n.Entry == nil || n.Entry.Kind != qnxifs.KindFile {
		return
	}
	data, err := a.doc.ReadFile(n)
	if err != nil {
		a.showErr(T("err.read"), err)
		return
	}
	body, isText, note := Preview(data)
	kind := T("view.text")
	if !isText {
		kind = T("view.hex")
	}
	where := Tf("view.offset", FormatHex(n.Entry.Offset))
	if x := a.doc.EFSEntry(n.Entry); x != nil {
		where = Tf("view.extents", len(x.Extents), x.First)
		if x.Compressed {
			where += Tf("view.packed", FormatSize(x.Size))
		}
	}
	header := DisplayPath(n.Path) + "\n" + Tf("view.header", FormatSize(len(data)), FormatMode(n.Entry.Mode), where, kind)
	if note != "" {
		header += ". " + note
	}
	tb := widget.NewTextBox("")
	tb.ReadOnly = true
	tb.Wrap = false
	tb.FontName = a.mono
	tb.SetText(body)
	w, h := 940, 640
	if cw, ch := a.eng.CanvasSize(); cw < w+40 || ch < h+40 {
		w, h = min(w, cw-40), min(h, ch-40)
	}
	var content widget.Widget = tb
	if s, _, err := a.doc.BootScript(); err == nil && a.doc.isScriptEntry(n.Entry) {
		cb := widget.NewCheckBox(T("view.decoded"))
		decoded := s.String()
		cb.OnChange = func(on bool) {
			if on {
				tb.SetText(decoded)
			} else {
				tb.SetText(body)
			}
		}
		dock := widget.NewDockPanel()
		dock.AddChild(dockInset(cb, widget.DockTop, w, 34, 0, 0, 0, 4))
		dock.AddChild(tb)
		content = dock
		a.viewDecoded = cb
	}
	dlg, primary := a.dialogFrame(Tf("view.title", n.Name), header, content, w, h)
	a.showDialog(dlg, primary)
	a.eng.SetFocus(tb)
}

type propRow struct {
	Name, Value string
	Sec         bool // заголовок раздела
}

// cmdProperties показывает свойства образа.
func (a *App) cmdProperties() {
	if !a.needDoc() {
		return
	}
	if a.isEFS() {
		a.efsProperties()
		return
	}
	img := a.doc.Image()
	var rows []any
	sec := func(s string) { rows = append(rows, &propRow{Name: s, Sec: true}) }
	add := func(k string, v any) { rows = append(rows, &propRow{Name: k, Value: fmt.Sprint(v)}) }
	hex := func(v uint32) string { return fmt.Sprintf("0x%08X", v) }
	sum := func(c qnxifs.Checksums, ok bool) string {
		if !ok {
			return T("sum.noData")
		}
		state := T("sum.ok")
		if !c.Valid() {
			state = T("sum.bad")
		}
		return Tf("sum.detail", c.Stored, c.Computed, state)
	}

	sec(T("sec.file"))
	path := a.doc.Path
	if path == "" {
		path = T("p.builtinDemo")
	}
	add(T("p.path"), path)
	add(T("p.fileSize"), Tf("bytes", FormatSize(len(a.doc.container))))
	add(T("p.entries"), len(img.Entries))
	add(T("p.omitted"), len(img.Omitted))
	if a.doc.Dirty() {
		add(T("p.state"), T("p.dirty"))
	}

	if d := a.doc; len(d.Images) > 0 {
		sec(Tf("sec.images", len(d.Images)))
		for i, l := range d.Images {
			mark := ""
			if i == d.Active {
				mark = T("p.current")
			}
			line := Tf("p.imageLine",
				FormatHex(l.Offset), FormatHex(l.End), strings.ToUpper(l.Startup.Compress.String()),
				FormatSize(l.End-l.Offset), FormatSize(d.PaddingAfter(i)))
			im := qnxifs.Mark(l.Startup.MarkRaw)
			if i == d.Active {
				im, _ = d.Mark()
			}
			if im != 0 {
				line += ", " + Tf("st.mark", markShort(im))
			}
			add(Tf("p.imageN", i+1)+mark, line)
		}
	}
	if ed := a.doc.ed; ed != nil && img.Startup != nil {
		sec(T("sec.size"))
		orig := img.Startup.StoredSize
		if d := a.doc; d.Active >= 0 {
			orig = d.Images[d.Active].End - d.Images[d.Active].Offset
		}
		add(T("p.storedOrig"), Tf("bytes", FormatSize(orig)))
		if n, err := ed.StoredSize(); err == nil {
			add(T("p.storedNow"), Tf("p.storedDelta", FormatSize(n), n-orig))
		} else {
			add(T("p.storedNow"), Tf("p.error", err.Error()))
		}
		avail, bounded, known := a.doc.Slack()
		if !known {
			avail, bounded = a.doc.ComputeSlack()
		}
		switch {
		case !bounded:
			add(T("p.slack"), T("p.slackEOF"))
		case avail < 0:
			add(T("p.slack"), Tf("p.slackShort", FormatSize(-avail)))
		default:
			add(T("p.slack"), Tf("bytes", FormatSize(avail)))
		}
		if ed.Dirty() {
			if r, t := ed.ReusedChunks(); t > 0 {
				add(T("p.reused"), Tf("p.reusedN", r, t))
			} else {
				add(T("p.reused"), T("p.na"))
			}
		}
	}

	sec(T("sec.startup"))
	if s := img.Startup; s == nil {
		add(T("p.present"), T("p.noStartup"))
	} else {
		add(T("p.offset"), FormatHex(img.StartupOffset))
		m, _ := a.doc.Mark()
		for _, r := range markProps(s, m) {
			add(r[0], r[1])
		}
		add(T("p.machine"), s.Machine)
		add(T("p.endian"), s.Endian.String()+"-endian")
		add(T("p.comp"), s.Compress.String())
		add(T("p.flags1"), fmt.Sprintf("0x%02X", s.Flags1))
		add(T("p.hdrSize"), s.HeaderSize)
		add("startup_vaddr", hex(s.StartupVaddr))
		add("paddr_bias", hex(s.PaddrBias))
		add("image_paddr", hex(s.ImagePaddr))
		add("ram_paddr / ram_size", hex(s.RamPaddr)+" / "+FormatSize(int(s.RamSize)))
		add("startup_size", FormatSize(s.StartupSize))
		add("stored_size", FormatSize(s.StoredSize))
		add("imagefs_paddr", hex(s.ImagefsPaddr))
		add("imagefs_size", FormatSize(int(s.ImagefsSize)))
		add("preboot_size", s.PrebootSize)
		if s.Zero0 != 0 || s.Reserved != [3]uint32{} {
			add(T("p.reserved"), fmt.Sprintf("%#x %#x %#x %#x", s.Zero0, s.Reserved[0], s.Reserved[1], s.Reserved[2]))
		}
		add(T("p.startupSum"), sum(img.StartupChecksum()))
		if c, ok := img.StoredChecksum(); ok {
			add(T("p.storedSum"), sum(c, ok))
		}
	}

	sec(T("sec.imagefs"))
	h := img.Header
	add(T("p.hdrOffset"), FormatHex(img.HeaderOffset))
	add(T("p.mount"), h.Mountpoint)
	add(T("p.endian"), img.Endian.String()+"-endian")
	add(T("p.flags"), fmt.Sprintf("0x%02X%s", h.Flags, imageFlags(h.Flags)))
	add("mount_flags", hex(h.MountFlags))
	add("image_size", FormatSize(h.ImageSize))
	add("hdr_dir_size", FormatSize(h.HdrDirSize))
	add("dir_offset", FormatHex(h.DirOffset))
	add("boot_ino", fmt.Sprintf("%d, %d, %d, %d%s", h.BootIno[0], h.BootIno[1], h.BootIno[2], h.BootIno[3], a.inoNames(h.BootIno[:]...)))
	add("script_ino", fmt.Sprintf("%d%s", h.ScriptIno, a.inoNames(h.ScriptIno)))
	add("chain_paddr", hex(h.ChainPaddr))
	add(T("p.gzip"), yesNo(img.GzipFramed))
	add(T("p.imageSum"), sum(img.ImageChecksum()))

	a.showProps(Tf("props.title", a.doc.Name), rows)
}

// showProps — диалог «параметр — значение».
func (a *App) showProps(title string, rows []any) {
	a.propRows = rows
	g := widget.NewDataGridWidget()
	g.Grid.IsReadOnly = true
	g.Grid.CanUserSortColumns = false
	g.Grid.RowHeight = rowHeight
	g.Grid.HeaderHeight = 32
	c1 := datagrid.NewTemplateColumn(T("col.param"), a.drawPropName)
	c1.SetWidth(datagrid.PixelWidth(260))
	c2 := datagrid.NewTemplateColumn(T("col.value"), a.drawPropValue)
	c2.SetWidth(datagrid.StarWidth(1))
	g.Grid.AddColumn(c1)
	g.Grid.AddColumn(c2)
	g.Grid.SetItemsSource(datagrid.NewObservableCollectionFrom(rows))
	g.Grid.GridLineColor = mix(a.pal().border, g.Grid.Background, 0.55)
	h := 16 + 32 + rowHeight*len(rows) + 2 + 16 + 56 + 40
	if _, ch := a.eng.CanvasSize(); h > ch-40 {
		h = ch - 40
	}
	dlg, primary := a.dialogFrame(title, "", &fontGrid{DataGridWidget: g, slot: &a.textCtx}, 860, max(h, 300))
	a.showDialog(dlg, primary)
	a.eng.SetFocus(g)
}

// drawPropName — раздел полужирным с акцентной чертой.
func (a *App) drawPropName(c datagrid.CellDrawContext) {
	row, ok := c.Item.(*propRow)
	if !ok {
		return
	}
	r := c.Rect
	if row.Sec {
		c.DrawCtx.FillRect(r.Min.X+6, r.Min.Y+7, 3, r.Dy()-14, widget.CurrentTheme().Accent)
		drawFont(a.cellCtx(c.DrawCtx), row.Name, r.Min.X+16, cellTextY(r), c.FontSize, a.fonts.semi, c.TextColor)
		return
	}
	text := datagrid.EllipsizeText(c.DrawCtx, row.Name, r.Dx()-32, c.FontSize)
	c.DrawCtx.DrawTextSize(text, r.Min.X+24, cellTextY(r), c.FontSize, c.TextColor)
}

// drawPropValue — числа и коды моноширинным шрифтом.
func (a *App) drawPropValue(c datagrid.CellDrawContext) {
	row, ok := c.Item.(*propRow)
	if !ok || row.Value == "" {
		return
	}
	r := c.Rect
	font, pt := "", c.FontSize
	if numericText(row.Value) {
		font, pt = a.mono, pt-1
	}
	ctx := a.cellCtx(c.DrawCtx)
	text := ellipsize(ctx, row.Value, r.Dx()-16, pt, font)
	y := cellTextY(r)
	if font != "" {
		y += 2 // моноширинный мельче на пункт
	}
	drawFont(ctx, text, r.Min.X+8, y, pt, font, c.TextColor)
}

// numericText — значение начинается с цифры.
func numericText(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

func yesNo(v bool) string {
	if v {
		return T("yes")
	}
	return T("no")
}

// cmdEntryProperties — свойства выбранной записи, иначе образа.
func (a *App) cmdEntryProperties() {
	if !a.needDoc() {
		return
	}
	if n := a.selectedNode(); n != nil {
		a.entryProperties(n)
		return
	}
	a.cmdProperties()
}

// entryProperties показывает свойства записи.
func (a *App) entryProperties(n *Node) {
	var rows []any
	sec := func(s string) { rows = append(rows, &propRow{Name: s, Sec: true}) }
	add := func(k string, v any) { rows = append(rows, &propRow{Name: k, Value: fmt.Sprint(v)}) }
	cl := a.classOf(n)
	sec(T("sec.entry"))
	add(T("p.path"), DisplayPath(n.Path))
	add(T("p.type"), T(cl.TypeKey))
	e := n.Entry
	if e == nil {
		add(T("p.ownEntry"), T("p.noOwnEntry"))
		add(T("p.children"), len(n.Children))
		a.showProps(Tf("eprops.title", n.Name), rows)
		return
	}
	x := a.doc.EFSEntry(e)
	switch e.Kind {
	case qnxifs.KindFile:
		add(T("p.size"), Tf("bytes", FormatSize(e.Size))+" ("+HumanSize(e.Size)+")")
		if x == nil {
			add(T("p.dataOffset"), FormatHex(e.Offset))
		}
	case qnxifs.KindDir:
		add(T("p.children"), len(n.Children))
	case qnxifs.KindSymlink:
		add(T("p.target"), e.Target)
	case qnxifs.KindChar, qnxifs.KindBlock:
		add(T("p.device"), fmt.Sprintf("%d, %d", e.Rdev>>8&0xfff, e.Rdev&0xff))
	}
	add(T("p.mode"), FormatMode(e.Mode))
	add(T("p.owner"), fmt.Sprintf("%d/%d", e.UID, e.GID))
	add(T("p.mtime"), FormatTime(e.Mtime, a.loc))
	if x != nil {
		add(T("p.ctime"), FormatTime(x.Ctime, a.loc))
		sec(T("sec.efsStore"))
		a.efsEntryRows(x, add)
	} else {
		add(T("p.inode"), Tf("p.inodeLine", e.Ino&inoMask, e.Ino, e.Ino>>28))
	}
	if e.Kind == qnxifs.KindFile {
		sec(T("sec.content"))
		data, err := a.doc.ReadFile(n)
		if err == nil {
			add(T("p.detected"), DescribeContent(data))
		} else {
			add(T("p.detected"), Tf("p.error", err.Error()))
		}
		if x == nil {
			add(T("p.bootProg"), yesNo(a.doc.IsBootFile(e)))
			a.bootRows(e, sec, add)
			if err == nil {
				a.elfRows(e, data, sec, add)
			}
		}
	}
	a.showProps(Tf("eprops.title", n.Name), rows)
}
func imageFlags(f uint8) string {
	s := ""
	if f&qnxifs.ImageFlagBigEndian != 0 {
		s += " big-endian"
	}
	if f&qnxifs.ImageFlagReadOnly != 0 {
		s += " read-only"
	}
	if f&qnxifs.ImageFlagInoBits != 0 {
		s += " ino-bits"
	}
	if s != "" {
		s = " (" + s[1:] + ")"
	}
	return s
}

// inoNames подписывает inode именами файлов.
func (a *App) inoNames(inos ...uint32) string {
	var names []string
	for _, ino := range inos {
		if ino == 0 {
			continue
		}
		for i := range a.doc.Image().Entries {
			e := &a.doc.Image().Entries[i]
			if e.Ino&0x0fffffff == ino&0x0fffffff {
				names = append(names, "/"+e.Path)
				break
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf(" (%s)", strings.Join(names, ", "))
}
