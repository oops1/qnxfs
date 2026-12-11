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
func registerFonts(eng *engine.Engine) (mono string) {
	eng.RegisterFont("GoMono", gomono.TTF)
	mono = "GoMono"
	dir := os.Getenv("WINDIR")
	if dir == "" {
		return
	}
	fonts := filepath.Join(dir, "Fonts")
	if eng.RegisterFontFile("Consolas", filepath.Join(fonts, "consola.ttf")) == nil {
		mono = "Consolas"
	}
	if eng.RegisterFontFile("SegoeUI", filepath.Join(fonts, "segoeui.ttf")) == nil {
		eng.SetDefaultFont("SegoeUI")
	}
	return
}

// dialogFrame — тянущийся диалог: шапка, содержимое, кнопка «Закрыть».
func (a *App) dialogFrame(title, header string, content widget.Widget, w, h int) *widget.Dialog {
	dlg := widget.NewDialog(title, w, h)
	dlg.SetResizable(true)
	dlg.SetMinSize(420, 300)

	dock := widget.NewDockPanel()
	for i, line := range strings.SplitN(header, "\n", 2) {
		if line == "" {
			continue
		}
		lbl := widget.NewLabel(line, widget.CurrentTheme().LabelText)
		lbl.Bold = i == 0
		lbl.Muted = i > 0
		lbl.PaddingY = 3
		lbl.SetDock(widget.DockTop)
		lbl.SetBounds(image.Rect(0, 0, w, 24))
		dock.AddChild(lbl)
	}
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 44))
	buttons.Padding = 6
	buttons.AddStretch()
	closeBtn := widget.NewWin10AccentButton(T("dlg.close"))
	closeBtn.SetBounds(image.Rect(0, 0, 110, 32))
	closeBtn.OnClick = func() { a.eng.CloseModal(dlg) }
	buttons.AddChild(closeBtn)
	dock.AddChild(buttons)
	dock.AddChild(content)

	dlg.DefaultAction = func() { a.eng.CloseModal(dlg) }
	dlg.SetContent(dock)
	return dlg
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
	dlg := a.dialogFrame(Tf("view.title", n.Name), header, tb, w, h)
	a.eng.ShowModal(dlg)
	a.eng.SetFocus(tb)
}

type propRow struct{ Name, Value string }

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
	sec := func(s string) { rows = append(rows, &propRow{Name: "▌ " + s}) }
	add := func(k string, v any) { rows = append(rows, &propRow{Name: "    " + k, Value: fmt.Sprint(v)}) }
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
			add(Tf("p.imageN", i+1)+mark, Tf("p.imageLine",
				FormatHex(l.Offset), FormatHex(l.End), strings.ToUpper(l.Startup.Compress.String()),
				FormatSize(l.End-l.Offset), FormatSize(d.PaddingAfter(i))))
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
		add(T("p.startupSum"), sum(img.StartupChecksum()))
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
	g := widget.NewDataGridWidget()
	g.Grid.IsReadOnly = true
	g.Grid.CanUserSortColumns = false
	g.Grid.RowHeight = rowHeight
	c1 := datagrid.NewTextColumn(T("col.param"), "Name")
	c1.SetWidth(datagrid.PixelWidth(280))
	c2 := datagrid.NewTextColumn(T("col.value"), "Value")
	c2.SetWidth(datagrid.StarWidth(1))
	g.Grid.AddColumn(c1)
	g.Grid.AddColumn(c2)
	g.Grid.SetItemsSource(datagrid.NewObservableCollectionFrom(rows))
	dlg := a.dialogFrame(title, "", g, 860, 620)
	a.eng.ShowModal(dlg)
	a.eng.SetFocus(g)
}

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
	sec := func(s string) { rows = append(rows, &propRow{Name: "▌ " + s}) }
	add := func(k string, v any) { rows = append(rows, &propRow{Name: "    " + k, Value: fmt.Sprint(v)}) }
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
		if data, err := a.doc.ReadFile(n); err == nil {
			add(T("p.detected"), DescribeContent(data))
		} else {
			add(T("p.detected"), Tf("p.error", err.Error()))
		}
		if x == nil {
			add(T("p.boot"), yesNo(a.doc.IsBootFile(e)))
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
