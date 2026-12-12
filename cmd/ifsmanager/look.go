package main

import (
	"image"
	"image/color"
	"strings"
	"sync"

	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/widget/datagrid"
)

// Метрики оформления (сетка 8 px).
const (
	tbHeight   = 60
	tbBtnMinW  = 64
	tbIconOnly = 40
	tbIconSize = 22
	tbFontPt   = 9.0 // 12 px
	statusPt   = 9.0
	crumbH     = 40
	statusH    = 52
)

// fontSet — шрифты интерфейса.
type fontSet struct {
	mono, semi string
}

// mix смешивает цвета: k — доля b.
func mix(a, b color.RGBA, k float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x)*(1-k) + float64(y)*k + 0.5) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 255}
}

// palette — цвета оформления из темы движка.
type palette struct {
	bg, panel, border, soft, text, muted, accent, hover, press color.RGBA
}

func (a *App) pal() palette {
	t := widget.CurrentTheme()
	p := palette{bg: t.WindowBG, panel: t.PanelBG, border: t.Border, text: t.LabelText,
		muted: t.SecondaryText, accent: t.Accent}
	if p.muted.A == 0 {
		p.muted = mix(p.text, p.bg, 0.45)
	}
	p.soft = mix(p.border, p.bg, 0.45)
	p.hover = mix(p.bg, p.accent, 0.10)
	p.press = mix(p.bg, p.accent, 0.20)
	return p
}

// flat — кнопка без фона с подсветкой при наведении.
func flat(b *widget.Button, p palette, border bool) {
	b.Background = color.RGBA{}
	b.HoverBG, b.PressedBG = p.hover, p.press
	b.BorderColor = color.RGBA{}
	if border {
		b.BorderColor = p.soft
	}
	b.TextColor = p.text
	b.CornerRadius = 6
}

// accent — основная кнопка цвета акцента.
func accent(b *widget.Button) {
	t := widget.CurrentTheme()
	b.Background = t.Accent
	b.HoverBG = mix(t.Accent, color.RGBA{255, 255, 255, 255}, 0.12)
	b.PressedBG = mix(t.Accent, color.RGBA{0, 0, 0, 255}, 0.15)
	b.BorderColor = b.Background
	b.TextColor = color.RGBA{255, 255, 255, 255}
	if lum(t.Accent) > 0.55 {
		b.TextColor = color.RGBA{0, 0, 0, 255} // светлый акцент тёмной темы
	}
	b.CornerRadius = 6
	b.Invalidate()
}

// lum — относительная яркость 0..1.
func lum(c color.RGBA) float64 {
	return (0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)) / 255
}

// ─── Панель инструментов ────────────────────────────────────────────────────

// toolBar подстраивает подписи под ширину окна.
type toolBar struct {
	*widget.ToolBar
	a *App
}

// SetBounds — сначала уплотнение, потом раскладка движка.
func (t *toolBar) SetBounds(r image.Rectangle) {
	t.a.fitToolbar(r.Dx())
	t.ToolBar.SetBounds(r)
}

// addTool добавляет кнопку; prio — порядок скрытия подписи.
func (a *App) addTool(icon, text, tip string, fn func(), prio int, edit bool) *widget.Button {
	b := widget.NewButton("")
	b.OnClick = fn
	a.tb.AddChild(b)
	a.tbItems = append(a.tbItems, tbItem{btn: b, icon: icon, text: text, tip: tip, edit: edit, prio: prio})
	return b
}

// addOpenTool — «Открыть» с меню недавних файлов.
func (a *App) addOpenTool() {
	mb := widget.NewSplitButton("", a.cmdOpen)
	mb.OnOpening = func() { mb.Items = a.recentMenuItems() }
	a.openMB = mb
	a.tb.AddChild(mb)
	a.tbItems = append(a.tbItems, tbItem{btn: mb.Button, icon: "open", text: "tb.open", tip: "tip.open"})
}

// toolWidth — ширина кнопки с подписью.
func (a *App) toolWidth(it tbItem, captions bool) int {
	if !captions {
		if it.btn == a.openBtn() {
			return tbIconOnly + 14
		}
		return tbIconOnly
	}
	w := widget.MeasureTextFor(it.btn, it.btn.Text, tbFontPt) + 20
	if it.btn == a.openBtn() {
		w += 14
	}
	return max(w, tbBtnMinW)
}

func (a *App) openBtn() *widget.Button {
	if a.openMB == nil {
		return nil
	}
	return a.openMB.Button
}

// fitToolbar прячет подписи второстепенных кнопок, если тесно.
func (a *App) fitToolbar(width int) {
	if len(a.tbItems) == 0 || width <= 0 {
		return
	}
	pad, gap := a.tb.Padding, a.tb.Spacing
	need := func(level int) int {
		total := 2*pad + a.tbSeps*(9+gap)
		for _, it := range a.tbItems {
			total += a.toolWidth(it, it.prio == 0 || it.prio > level) + gap
		}
		if a.imgShown {
			total += a.ddWidth(level) + gap
		}
		return total
	}
	level := 0
	for level < 3 && need(level) > width {
		level++
	}
	for _, it := range a.tbItems {
		caps := it.prio == 0 || it.prio > level
		it.btn.IconPos = widget.IconTop
		if !caps {
			it.btn.IconPos = widget.IconOnly
		}
		it.btn.SetXAMLSize(a.toolWidth(it, caps), 0)
	}
	a.imgBox.SetXAMLSize(a.ddWidth(level), 0)
	a.tbLevel = level
}

func (a *App) ddWidth(level int) int {
	if level >= 3 {
		return 190
	}
	return 260
}

// styleToolbar — цвета и метрики кнопок под тему.
func (a *App) styleToolbar() {
	p := a.pal()
	a.tb.Background = p.bg
	a.tb.UseAlpha = false
	for _, it := range a.tbItems {
		b := it.btn
		flat(b, p, true)
		b.IconSize = tbIconSize
		b.FontSize = tbFontPt
	}
	if a.openMB != nil {
		a.openMB.Invalidate()
	}
	a.tbw.SetBounds(a.tb.Bounds())
	a.tb.Invalidate()
}

// ─── Строка состояния ───────────────────────────────────────────────────────

// chipBar — сведения об образе через разделители.
type chipBar struct {
	widget.Base
	mu   sync.Mutex
	text string
	app  *App
}

func (c *chipBar) SetText(s string) {
	c.mu.Lock()
	c.text = s
	c.mu.Unlock()
	c.Invalidate()
}

func (c *chipBar) Text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text
}

// Draw: первый сегмент — полужирный, прочие — приглушённые.
func (c *chipBar) Draw(ctx widget.DrawContext) {
	b := c.Bounds()
	if b.Empty() {
		return
	}
	p := c.app.pal()
	x, right := b.Min.X+12, b.Max.X-8
	y := b.Min.Y + (b.Dy()-15)/2
	for i, part := range strings.Split(c.Text(), "  ·  ") {
		if i > 0 {
			ctx.DrawVLine(x+7, b.Min.Y+7, b.Dy()-14, p.border)
			x += 15
		}
		col, font := p.muted, ""
		switch {
		case i == 0 && c.app.doc != nil:
			col, font = p.text, c.app.fonts.semi
		case chipWarn(part):
			col, font = warnColor(), c.app.fonts.semi
		}
		w := ctx.MeasureTextFont(part, statusPt, font)
		if x+w > right {
			part = ellipsize(ctx, part, right-x, statusPt, font)
			w = right - x
		}
		ctx.DrawTextFont(part, x, y, statusPt, font, col)
		x += w
		if x >= right {
			break
		}
	}
}

// ─── Строка пути ────────────────────────────────────────────────────────────

// crumbBar — кнопка «Вверх» и сегменты пути.
type crumbBar struct {
	widget.Base
	app    *App
	up     *widget.Button
	crumbs []*widget.Button
	seps   []image.Rectangle
	path   string
	first  int // первый видимый сегмент
}

func newCrumbBar(a *App) *crumbBar {
	c := &crumbBar{app: a}
	c.up = widget.NewButton("")
	c.up.IconPos = widget.IconOnly
	c.up.IconSize = 18
	c.up.OnClick = a.goUp
	c.AddChild(c.up)
	return c
}

// SetPath перестраивает сегменты.
func (c *crumbBar) SetPath(n *Node) {
	for _, b := range c.crumbs {
		c.RemoveChild(b)
	}
	c.crumbs = nil
	c.path = ""
	if n == nil {
		c.layout()
		return
	}
	c.path = DisplayPath(n.Path)
	var chain []*Node
	for x := n; x != nil; x = x.Parent {
		chain = append([]*Node{x}, chain...)
	}
	p := c.app.pal()
	for i, x := range chain {
		text := x.Name
		if x.Parent == nil {
			text = "/"
			if mp := c.app.doc.Mountpoint(); mp != "" && mp != "/" {
				text = mp
			}
		}
		b := widget.NewButton(text)
		flat(b, p, false)
		if i == len(chain)-1 {
			b.TextColor = p.text
		} else {
			b.TextColor = p.muted
		}
		target := x
		b.OnClick = func() { c.app.showDir(target, "") }
		c.crumbs = append(c.crumbs, b)
		c.AddChild(b)
	}
	c.layout()
	c.Invalidate()
}

func (c *crumbBar) SetBounds(r image.Rectangle) {
	c.Base.SetBounds(r)
	c.layout()
}

// layout: при нехватке места начало пути сворачивается.
func (c *crumbBar) layout() {
	b := c.Bounds()
	if b.Empty() {
		return
	}
	h := 32
	y := b.Min.Y + (b.Dy()-h)/2
	c.up.SetBounds(image.Rect(b.Min.X+8, y, b.Min.X+8+h, y+h))
	x0 := b.Min.X + 8 + h + 8
	widths := make([]int, len(c.crumbs))
	total := 0
	for i, cr := range c.crumbs {
		widths[i] = widget.MeasureTextFor(cr, cr.Text, widget.DefaultFontSize()) + 20
		total += widths[i] + 16
	}
	first := 0
	for first < len(c.crumbs)-1 && x0+total > b.Max.X-8 {
		if first == 0 {
			total += 20 // место под «…»
		}
		total -= widths[first] + 16
		first++
	}
	if first > 0 {
		x0 += 20
	}
	c.seps = c.seps[:0]
	x := x0
	for i, cr := range c.crumbs {
		if i < first {
			cr.SetBounds(image.Rectangle{})
			cr.SetVisible(false)
			continue
		}
		cr.SetVisible(true)
		w := min(widths[i], b.Max.X-8-x)
		cr.SetBounds(image.Rect(x, y, x+w, y+h))
		x += w
		if i < len(c.crumbs)-1 {
			c.seps = append(c.seps, image.Rect(x, y, x+16, y+h))
			x += 16
		}
	}
	c.first = first
}

// Draw — фон, линия снизу, разделители «›».
func (c *crumbBar) Draw(ctx widget.DrawContext) {
	b := c.Bounds()
	if b.Empty() {
		return
	}
	p := c.app.pal()
	ctx.FillRect(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), p.bg)
	ctx.DrawHLine(b.Min.X, b.Max.Y-1, b.Dx(), p.soft)
	if c.first > 0 && len(c.crumbs) > 0 {
		x := b.Min.X + 8 + 32 + 10
		ctx.DrawTextSize("…", x, b.Min.Y+(b.Dy()-15)/2, 0, p.muted)
	}
	for _, s := range c.seps {
		cx, cy := s.Min.X+s.Dx()/2, s.Min.Y+s.Dy()/2
		if aa, ok := ctx.(lineAA); ok {
			aa.DrawLineAA(cx-2, cy-4, cx+2, cy, 1.4, p.muted)
			aa.DrawLineAA(cx+2, cy, cx-2, cy+4, 1.4, p.muted)
		}
	}
	c.DrawChildren(ctx)
}

// applyUpIcon — значок «Вверх» по доступности.
func (a *App) applyUpIcon() {
	fg := a.textColor()
	flat(a.upBtn, a.pal(), false)
	if a.upBtn.IsEnabled() {
		a.upBtn.Icon = Icon("up", 18, fg)
	} else {
		a.upBtn.Icon = DimIcon("up", 18, fg)
	}
	a.upBtn.Invalidate()
}

// styleViews — списки, разделитель, строка состояния под тему.
func (a *App) styleViews() {
	p := a.pal()
	g := a.grid.Grid
	g.GridLineColor = mix(p.border, g.Background, 0.55)
	g.HeaderBG = g.Background
	a.split.Background = p.soft
	a.split.HoverColor = p.accent
	a.slackLbl.FontName = a.fonts.semi
	if a.cur != nil {
		a.crumbs.SetPath(a.cur)
	}
	a.grid.Invalidate()
}

// showMain переключает дерево и экран приветствия.
func (a *App) showMain(on bool) {
	want := widget.Widget(a.welcome)
	if on {
		want = a.split
	}
	if a.shown == want {
		return
	}
	a.body.RemoveChild(a.shown)
	a.body.AddChild(want)
	themeTree(want, widget.CurrentTheme())
	a.shown = want
	a.body.SetBounds(a.body.Bounds())
	a.body.Invalidate()
}

type lineAA interface {
	DrawLineAA(x1, y1, x2, y2 int, thickness float64, col color.RGBA)
}

// fontCtx — контекст с именованными шрифтами.
type fontCtx interface {
	DrawTextFont(text string, x, y int, sizePt float64, fontName string, col color.RGBA)
	MeasureTextFont(text string, sizePt float64, fontName string) int
}

type plainCtx interface {
	DrawTextSize(text string, x, y int, sizePt float64, col color.RGBA)
	MeasureText(text string, sizePt float64) int
}

// measureFont — ширина текста шрифтом font.
func measureFont(ctx plainCtx, s string, pt float64, font string) int {
	if f, ok := ctx.(fontCtx); ok && font != "" {
		return f.MeasureTextFont(s, pt, font)
	}
	return ctx.MeasureText(s, pt)
}

// drawFont — текст шрифтом font, иначе обычным.
func drawFont(ctx plainCtx, s string, x, y int, pt float64, font string, col color.RGBA) {
	if f, ok := ctx.(fontCtx); ok && font != "" {
		f.DrawTextFont(s, x, y, pt, font, col)
		return
	}
	ctx.DrawTextSize(s, x, y, pt, col)
}

// ellipsize усекает текст многоточием до ширины w.
func ellipsize(ctx plainCtx, s string, w int, pt float64, font string) string {
	if measureFont(ctx, s, pt, font) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && measureFont(ctx, string(r)+"…", pt, font) > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// themeTree применяет тему к поддереву вне корня.
func themeTree(w widget.Widget, t *widget.Theme) {
	if th, ok := w.(interface{ ApplyTheme(*widget.Theme) }); ok {
		th.ApplyTheme(t)
	}
	for _, c := range w.Children() {
		themeTree(c, t)
	}
}

// monoCell — текст ячейки моноширинным шрифтом.
func (a *App) monoCell(get func(*Row) string, right bool, pad int) datagrid.CellRenderer {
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
		pt := c.FontSize
		if pt <= 0 {
			pt = widget.DefaultFontSize()
		}
		pt--
		ctx := a.cellCtx(c.DrawCtx)
		s = ellipsize(ctx, s, r.Dx()-12-pad, pt, a.mono)
		x := r.Min.X + 6
		if right {
			x = r.Max.X - pad - measureFont(ctx, s, pt, a.mono)
		}
		drawFont(ctx, s, x, cellTextY(r)+2, pt, a.mono, c.TextColor)
	}
}

// inset — контейнер с полями вокруг единственного потомка.
type inset struct {
	widget.Base
	pad   image.Rectangle // поля: слева, сверху, справа, снизу
	child widget.Widget
}

func newInset(child widget.Widget, l, t, r, b int) *inset {
	in := &inset{pad: image.Rect(l, t, r, b), child: child}
	in.AddChild(child)
	return in
}

func (in *inset) SetBounds(r image.Rectangle) {
	in.Base.SetBounds(r)
	in.child.SetBounds(image.Rect(r.Min.X+in.pad.Min.X, r.Min.Y+in.pad.Min.Y, r.Max.X-in.pad.Max.X, r.Max.Y-in.pad.Max.Y))
}

func (in *inset) Draw(ctx widget.DrawContext) { in.DrawChildren(ctx) }

// fontGrid отдаёт ячейкам полный контекст: у моста нет шрифтов (ENGINE_ISSUES №14).
type fontGrid struct {
	*widget.DataGridWidget
	slot *widget.DrawContext
}

func (g *fontGrid) Draw(ctx widget.DrawContext) {
	prev := *g.slot
	*g.slot = ctx
	g.DataGridWidget.Draw(ctx)
	*g.slot = prev
}

// cellCtx — контекст со шрифтами, если таблица в inset со slot.
func (a *App) cellCtx(bridge plainCtx) plainCtx {
	if a.textCtx != nil {
		return a.textCtx
	}
	return bridge
}

// chipWarn: chips drawn in the warning colour.
func chipWarn(part string) bool {
	ecc := strings.HasPrefix(part, "ECC") && part != T("st.eccOK") && part != T("st.eccNone")
	return part == T("st.bootEdits") || part == T("st.modified") || part == T("st.checkBad") || part == T("st.readOnly") || ecc
}

// dockInset — inset fixed height h, docked at d.
func dockInset(child widget.Widget, d widget.DockSide, w, h, l, t, r, b int) *inset {
	in := newInset(child, l, t, r, b)
	in.SetDock(d)
	in.SetBounds(image.Rect(0, 0, w, h))
	return in
}
