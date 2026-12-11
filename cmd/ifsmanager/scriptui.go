package main

import (
	"image"
	"image/color"
	"strings"
	"unicode"

	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/widget/text"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// refPick — открытый диалог ссылок.
type refPick struct {
	script, text *widget.CheckBox // nil when not shown
	list         *widget.TextBox
	dlg          *widget.Dialog
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// refKinds — есть ли точные ссылки сценария и текстовые.
func refKinds(refs []qnxifs.PathRef) (script, text bool) {
	for _, r := range refs {
		switch {
		case r.Field == "line":
			text = true
		case r.Exact:
			script = true
		}
	}
	return script, text
}

// refList — список ссылок только для чтения.
func (a *App) refList(lines []string) *widget.TextBox {
	tb := widget.NewTextBox("")
	tb.ReadOnly = true
	tb.Wrap = false
	tb.FontName = a.mono
	tb.SetText(strings.Join(lines, "\n"))
	return tb
}

// confirmRefs — ссылки на путь и флажки обновления.
func (a *App) confirmRefs(old, newPath string, refs []qnxifs.PathRef, next func(qnxifs.RenameOptions)) {
	hasScript, hasText := refKinds(refs)
	w := a.fitW(860)
	p := &refPick{}
	p.list = a.refList(refLines(refs))
	extras := []widget.Widget{dockInset(p.list, widget.DockBottom, w, 190, 18, 4, 18, 4)}
	if hasScript {
		p.script = widget.NewCheckBox(T("refs.updScript"))
		p.script.SetChecked(boolOr(a.cfg.UpdateScript, true))
		extras = append(extras, dockInset(p.script, widget.DockBottom, w, 30, 18, 2, 18, 0))
	}
	if hasText {
		p.text = widget.NewCheckBox(T("refs.updText"))
		p.text.SetChecked(boolOr(a.cfg.UpdateTextFiles, false))
		extras = append(extras, dockInset(p.text, widget.DockBottom, w, 30, 18, 2, 18, 0))
	}
	msg := Tf("refs.ask", DisplayPath(old), DisplayPath(newPath), len(refs))
	if !hasScript && !hasText {
		msg += "\n" + T("refs.onlyInexact")
	}
	a.refPick = p
	p.dlg = a.askButtonsW(w, T("refs.title"), msg, extras, []string{T("refs.go"), T("dlg.cancel")}, func(i int) {
		a.refPick = nil
		if i != 0 {
			return
		}
		var o qnxifs.RenameOptions
		if p.script != nil {
			o.UpdateScript = p.script.IsChecked()
			a.cfg.UpdateScript = &o.UpdateScript
		}
		if p.text != nil {
			o.UpdateTextFiles = p.text.IsChecked()
			a.cfg.UpdateTextFiles = &o.UpdateTextFiles
		}
		if p.script != nil || p.text != nil {
			a.saveConfig()
		}
		next(o)
	})
}

// showRefsResult — итог по ссылкам с подробностями.
func (a *App) showRefsResult(refs []qnxifs.PathRef) {
	done, left := refCounts(refs)
	a.askButtons(T("refs.title"), Tf("refs.counts", done, left), nil, []string{T("dlg.ok"), T("elf.details")}, func(i int) {
		if i == 1 {
			a.showRefsDetails(refs)
		}
	})
}

func (a *App) showRefsDetails(refs []qnxifs.PathRef) {
	tb := a.refList(refLines(refs))
	done, left := refCounts(refs)
	dlg, primary := a.dialogFrame(T("refs.title"), Tf("refs.counts", done, left), tb, a.fitW(900), a.fitH(480))
	a.showDialog(dlg, primary)
}

func (a *App) fitW(w int) int {
	if cw, _ := a.eng.CanvasSize(); cw < w+40 {
		return cw - 40
	}
	return w
}

func (a *App) fitH(h int) int {
	if _, ch := a.eng.CanvasSize(); ch < h+40 {
		return ch - 40
	}
	return h
}

// deleteRefsText — предупреждение о ссылках перед удалением.
func (a *App) deleteRefsText(n *Node) string {
	refs := a.doc.PathRefs(n)
	if len(refs) == 0 {
		return ""
	}
	return "\n\n" + Tf("refs.delWarn", len(refs)) + "\n" + listHead(refLines(refs), 6)
}

// ─── просмотр сценария ─────────────────────────────────────────────────────

// scriptWhyNot — почему просмотр сценария недоступен.
func (a *App) scriptWhyNot() string {
	if a.doc == nil || a.doc.IsEFS() {
		return T("mark.onlyIFS")
	}
	if _, e, err := a.doc.BootScript(); e == nil {
		return T("script.none")
	} else if err != nil {
		return T("script.bad")
	}
	return ""
}

// finder подсвечивает и ищет текст в TextBox.
type finder struct {
	tb *widget.TextBox
	q  []rune
	bg color.RGBA
}

func lowerRunes(s string) []rune {
	r := []rune(s)
	for i, c := range r {
		r[i] = unicode.ToLower(c)
	}
	return r
}

// matchAt — q совпадает с s с позиции i.
func matchAt(s, q []rune, i int) bool {
	if i+len(q) > len(s) {
		return false
	}
	for k, c := range q {
		if s[i+k] != c {
			return false
		}
	}
	return true
}

func (f *finder) LineSpans(_ int, line string) []text.Span {
	if len(f.q) == 0 {
		return nil
	}
	s := lowerRunes(line)
	var out []text.Span
	for i := 0; i+len(f.q) <= len(s); i++ {
		if matchAt(s, f.q, i) {
			out = append(out, text.Span{From: i, To: i + len(f.q), Style: text.Style{BG: f.bg}})
			i += len(f.q) - 1
		}
	}
	return out
}

func (f *finder) set(q string) {
	f.q = lowerRunes(q)
	f.tb.InvalidateStyles()
}

// next ставит каретку на следующее совпадение.
func (f *finder) next() bool {
	if len(f.q) == 0 {
		return false
	}
	s := lowerRunes(f.tb.GetText())
	from := f.tb.CaretPosition() + 1
	for k := 0; k < len(s); k++ {
		i := (from + k) % len(s)
		if matchAt(s, f.q, i) {
			f.tb.SetCaretPosition(i)
			return true
		}
	}
	return false
}

// scriptView — открытый просмотр сценария, для тестов.
type scriptView struct {
	tb    *widget.TextBox
	find  *widget.TextInput
	f     *finder
	title string
	show  func()
}

func (a *App) cmdBootScript() {
	if !a.needDoc() {
		return
	}
	if why := a.scriptWhyNot(); why != "" {
		a.mb.ShowInfo(T("script.titleShort"), Tf("script.off", why))
		return
	}
	s, e, _ := a.doc.BootScript()
	tb := widget.NewTextBox("")
	tb.ReadOnly = true
	tb.Wrap = false
	tb.FontName = a.mono
	tb.SetText(s.String())
	f := &finder{tb: tb, bg: color.RGBA{0xff, 0xd8, 0x4d, 0xff}}
	tb.SetStyler(f)

	w, h := a.fitW(940), a.fitH(620)
	in := widget.NewTextInput("")
	in.SetPlaceholder(T("script.findHint"))
	in.OnChange = f.set
	in.OnEnter = func() { f.next() }
	findBtn := widget.NewButton(T("script.findNext"))
	findBtn.SetBounds(image.Rect(0, 0, 130, 32))
	findBtn.OnClick = func() { f.next() }
	showBtn := widget.NewButton(T("script.showEntry"))
	showBtn.SetBounds(image.Rect(0, 0, 220, 32))
	in.SetBounds(image.Rect(0, 0, 280, 32))
	bar := widget.NewStackPanel(widget.OrientationHorizontal)
	bar.Spacing = 8
	bar.AddChild(in)
	bar.AddChild(findBtn)
	bar.AddStretch()
	bar.AddChild(showBtn)
	content := widget.NewDockPanel()
	content.AddChild(dockInset(bar, widget.DockTop, w, 40, 0, 0, 0, 8))
	content.AddChild(tb)

	title := Tf("script.title", len(s.Records))
	header := DisplayPath(e.Path) + "\n" + Tf("script.header", FormatSize(e.Size), len(s.Records))
	dlg, primary := a.dialogFrame(title, header, content, w, h)
	entry := e.Path
	show := func() {
		a.eng.CloseModal(dlg)
		a.scriptDlg = nil
		if n := a.doc.Tree.Find(entry); n != nil && n.Parent != nil {
			a.showDir(n.Parent, n.Path)
		}
	}
	showBtn.OnClick = show
	a.scriptDlg = &scriptView{tb: tb, find: in, f: f, title: title, show: show}
	a.showDialog(dlg, primary)
	a.eng.SetFocus(in)
}
