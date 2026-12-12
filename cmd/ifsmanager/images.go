package main

import (
	"errors"
	"image"
	"image/color"
	"strings"
	"time"

	"github.com/oops1/headless-gui/v4/widget"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// ImageLabel — подпись образа для списка выбора.
func ImageLabel(i int, loc qnxifs.ImageLocation) string {
	return Tf("image.label", i+1, FormatHex(loc.Offset),
		strings.ToUpper(loc.Startup.Compress.String()), HumanSize(loc.End-loc.Offset))
}

// ImageLabels — подписи всех образов документа.
func (d *Document) ImageLabels() []string {
	out := make([]string, len(d.Images))
	for i, l := range d.Images {
		out[i] = ImageLabel(i, l)
	}
	return out
}

// PaddingAfter — заполнитель после образа i до следующих данных.
func (d *Document) PaddingAfter(i int) int {
	end := d.Images[i].End
	limit := len(d.container)
	if i+1 < len(d.Images) {
		limit = d.Images[i+1].Offset
	}
	if end >= limit {
		return 0
	}
	s := d.container[end:limit]
	n := 0
	for n < len(s) && (s[n] == 0xFF || s[n] == 0x00) && s[n] == s[0] {
		n++
	}
	return n
}

// updateImageUI перестраивает выбор образа в панели и меню.
func (a *App) updateImageUI() {
	d := a.doc
	multi := d != nil && d.MultiImage()
	if multi {
		a.imgDD.SetItems(d.ImageLabels())
		a.imgDD.SetSelected(d.Active)
	}
	if multi != a.imgShown {
		if multi {
			a.imgDD.ApplyTheme(widget.CurrentTheme()) // добавлен после SetTheme
			a.tb.AddChild(a.imgBox)
		} else {
			a.tb.RemoveChild(a.imgBox)
		}
		a.imgShown = multi
		a.tbw.SetBounds(a.tb.Bounds())
		a.tb.Invalidate()
	}
	a.buildMenus()
}

// imageMenuItems — пункты меню «Образ».
func (a *App) imageMenuItems() []widget.MenuItem {
	d := a.doc
	if d == nil {
		return []widget.MenuItem{{Text: T("menu.noImage"), Disabled: true}}
	}
	compact := widget.MenuItem{Text: T("cmd.compact"), Icon: a.menuIcon("compact"), OnClick: a.cmdCompact}
	if why := a.compactWhyNot(); why != "" {
		compact.Text, compact.Disabled = Tf("cmd.compactOff", why), true
	}
	mark := widget.MenuItem{Text: T("cmd.mark"), Icon: a.menuIcon("mark"), OnClick: a.cmdMark}
	if why := a.markWhyNot(); why != "" {
		mark.Text, mark.Disabled = Tf("cmd.markOff", why), true
	}
	script := widget.MenuItem{Text: T("cmd.script"), Icon: a.menuIcon("script"), OnClick: a.cmdBootScript}
	if why := a.scriptWhyNot(); why != "" {
		script.Text, script.Disabled = Tf("cmd.scriptOff", why), true
	}
	boot := a.bootMenuItem()
	if d.IsEFS() {
		return []widget.MenuItem{{Text: T("menu.efsImage"), Disabled: true}, {Separator: true}, mark, compact}
	}
	if len(d.Images) == 0 {
		return []widget.MenuItem{{Text: T("menu.bareImage"), Disabled: true}, {Separator: true}, mark, script, boot, compact}
	}
	var items []widget.MenuItem
	for i, l := range d.ImageLabels() {
		items = append(items, widget.MenuItem{
			Text: l, Checkable: true, Checked: i == d.Active, RadioGroup: "img",
			Disabled: len(d.Images) == 1, OnClick: func() { a.switchImage(i) },
		})
	}
	return append(items, widget.MenuItem{Separator: true}, mark, script, boot, compact)
}

// switchImage делает активным другой образ файла.
func (a *App) switchImage(i int) {
	if a.doc == nil || i == a.doc.Active || !a.guard() {
		a.syncSelector()
		return
	}
	doc := a.doc
	a.background(Tf("msg.switching", i+1), func() func() {
		start := time.Now()
		err := doc.Switch(i)
		took := time.Since(start)
		return func() {
			a.log.Info("переключение образа", "to", i+1, "took", took, "err", err)
			if err != nil {
				a.setDoc(doc, a.curPath(), "")
				if errors.Is(err, qnxifs.ErrNoSpace) {
					a.showNoSpace(T("err.switchNoSpace"), err)
				} else {
					a.showErr(Tf("err.switch", i+1), err)
				}
				return
			}
			a.setDoc(doc, "", "")
			a.setMsg(Tf("msg.imageOpened", i+1, len(doc.Images)))
		}
	})
}

func (a *App) syncSelector() {
	if a.doc != nil && a.doc.Active >= 0 {
		a.imgDD.SetSelected(a.doc.Active)
	}
}

func (a *App) curPath() string {
	if a.cur == nil {
		return ""
	}
	return a.cur.Path
}

// warnColor — цвет предупреждения в текущей теме.
func warnColor() color.RGBA { return widget.CurrentTheme().DiffDelText }

// showSlack выводит запас в строке состояния.
func (a *App) showSlack() {
	d := a.doc
	text := ""
	col := widget.CurrentTheme().LabelText
	if d != nil && d.ed != nil {
		avail, bounded, known := d.Slack()
		if !known && !d.ed.Dirty() {
			avail, bounded = d.ComputeSlack()
			known = true
		}
		switch {
		case !known:
			text = T("slack.computing")
		case !bounded:
			text = T("slack.eof")
		case avail < 0:
			text = Tf("slack.short", HumanSize(-avail))
			col = warnColor()
		default:
			text = Tf("slack.free", HumanSize(avail))
		}
	}
	a.slackLbl.TextColor = col
	a.slackLbl.SetText(text)
	w := 0
	if text != "" {
		w = widget.MeasureTextFontFor(a.slackLbl, text, statusPt, a.fonts.semi) + 32
	}
	if b := a.slackLbl.Bounds(); b.Dx() != w {
		a.slackLbl.SetBounds(image.Rect(b.Min.X, b.Min.Y, b.Min.X+w, b.Max.Y))
		a.statusRow.SetBounds(a.statusRow.Bounds())
		a.statusRow.Invalidate()
	}
	a.slackLbl.Invalidate()
}

// updateSlack пересчитывает запас после правки; долгий расчёт — в фоне.
func (a *App) updateSlack(warn bool) {
	d := a.doc
	if d == nil || d.ed == nil {
		return
	}
	done := func(took time.Duration) {
		a.log.Info("запас пересчитан", "took", took)
		a.showSlack()
		if avail, bounded, _ := d.Slack(); warn && bounded && avail < 0 && d == a.doc {
			a.mb.ShowWarning(T("nospace.title"), Tf("nospace.after", d.Active+1, FormatSize(-avail)))
		}
	}
	if !a.async || !d.ed.Dirty() {
		start := time.Now()
		d.ComputeSlack()
		done(time.Since(start))
		return
	}
	a.busy = true
	d.slackKnown = false
	a.showSlack()
	ed := d.ed
	go func() {
		start := time.Now()
		avail, bounded := ed.Slack() // может сжимать
		took := time.Since(start)
		a.eng.Post(func() {
			a.busy = false
			if d.ed == ed {
				d.slack, d.slackBounded, d.slackKnown = avail, bounded, true
			}
			done(took)
		})
	}()
}

// showNoSpace объясняет ErrNoSpace.
func (a *App) showNoSpace(what string, err error) {
	a.log.Warn("нет места", "err", err)
	msg := what + T("nospace.body")
	if d := a.doc; d != nil {
		if avail, bounded, known := d.Slack(); known && bounded && avail < 0 {
			msg += Tf("nospace.short", FormatSize(-avail))
		}
	}
	msg += Tf("nospace.detail", err.Error()) + T("nospace.undo")
	a.mb.ShowError(T("nospace.title"), msg)
}
