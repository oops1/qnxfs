package main

import (
	"image"
	"path/filepath"

	"github.com/oops1/headless-gui/v4/widget"
)

// welcome — экран без открытого образа.
type welcome struct {
	widget.Base
	app    *App
	open   *widget.Button
	recent []*widget.Button
	files  []string
	logo   image.Rectangle
	head   image.Point
	hint   image.Point
	rhead  image.Point
}

const welcomeW = 440

func newWelcome(a *App) *welcome {
	w := &welcome{app: a}
	w.open = widget.NewButton("")
	w.open.OnClick = a.cmdOpen
	w.AddChild(w.open)
	return w
}

// refresh — подписи и список недавних файлов.
func (w *welcome) refresh() {
	w.open.Text = T("welcome.open")
	for _, b := range w.recent {
		w.RemoveChild(b)
	}
	w.recent = nil
	w.files = w.app.cfg.RecentFiles()
	p := w.app.pal()
	for _, f := range w.files {
		b := widget.NewButton(filepath.Base(f) + "   " + filepath.Dir(f))
		flat(b, p, false)
		b.TextColor = p.accent
		b.SetToolTip(f)
		path := f
		b.OnClick = func() { w.app.openRecent(path) }
		w.recent = append(w.recent, b)
		w.AddChild(b)
	}
	accent(w.open)
	w.layout()
	w.Invalidate()
}

func (w *welcome) SetBounds(r image.Rectangle) {
	w.Base.SetBounds(r)
	w.layout()
}

// layout — колонка по центру.
func (w *welcome) layout() {
	b := w.Bounds()
	if b.Empty() {
		return
	}
	col := min(welcomeW, b.Dx()-32)
	h := 64 + 24 + 24 + 24 + 40 + 16 + 20
	if len(w.recent) > 0 {
		h += 40 + 32*len(w.recent)
	}
	x := b.Min.X + (b.Dx()-col)/2
	y := b.Min.Y + max(16, (b.Dy()-h)/2-24)
	w.logo = image.Rect(b.Min.X+(b.Dx()-64)/2, y, b.Min.X+(b.Dx()+64)/2, y+64)
	y += 64 + 24
	w.head = image.Pt(x, y)
	y += 24 + 24
	bw := 200
	w.open.SetBounds(image.Rect(b.Min.X+(b.Dx()-bw)/2, y, b.Min.X+(b.Dx()+bw)/2, y+40))
	y += 40 + 16
	w.hint = image.Pt(x, y)
	y += 20 + 40
	w.rhead = image.Pt(x, y)
	y += 32
	for _, r := range w.recent {
		r.SetBounds(image.Rect(x, y, x+col, y+28))
		y += 32
	}
}

// Draw — фон, значок, заголовок и подсказки.
func (w *welcome) Draw(ctx widget.DrawContext) {
	b := w.Bounds()
	if b.Empty() {
		return
	}
	p := w.app.pal()
	ctx.FillRect(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), p.bg)
	ctx.DrawImageScaled(Icon(IconImage, 64, p.text), w.logo.Min.X, w.logo.Min.Y, 64, 64)
	col := min(welcomeW, b.Dx()-32)
	head := T("welcome.title")
	hw := ctx.MeasureTextFont(head, 14, w.app.fonts.semi)
	ctx.DrawTextFont(head, b.Min.X+(b.Dx()-hw)/2, w.head.Y, 14, w.app.fonts.semi, p.text)
	hint := T("welcome.hint")
	tw := ctx.MeasureText(hint, 10)
	ctx.DrawTextSize(hint, b.Min.X+(b.Dx()-tw)/2, w.hint.Y, 10, p.muted)
	if len(w.recent) > 0 {
		ctx.DrawTextFont(T("welcome.recent"), w.rhead.X+8, w.rhead.Y, 10, w.app.fonts.semi, p.text)
		ctx.DrawHLine(w.rhead.X, w.rhead.Y+24, col, p.soft)
	}
	w.DrawChildren(ctx)
}
