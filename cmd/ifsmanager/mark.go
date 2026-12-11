package main

import (
	"fmt"
	"image"
	"strconv"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// markKinds — виды в порядке выпадающего списка.
var markKinds = []qnxifs.MarkKind{qnxifs.MarkUnmarked, qnxifs.MarkApplication, qnxifs.MarkEmergency}

// Startup — заголовок startup активного образа или nil.
func (d *Document) Startup() *qnxifs.StartupHeader {
	if d == nil || d.IsEFS() || d.img == nil {
		return nil
	}
	return d.img.Startup
}

// Mark — текущая метка; has=false — нет заголовка startup.
func (d *Document) Mark() (m qnxifs.Mark, has bool) {
	s := d.Startup()
	if s == nil {
		return 0, false
	}
	if d.ed != nil {
		m, _ = d.ed.Mark()
		return m, true
	}
	return qnxifs.Mark(s.MarkRaw), true
}

// SetMark меняет метку; changed=false — та же метка.
func (d *Document) SetMark(m qnxifs.Mark) (changed bool, err error) {
	cur, has := d.Mark()
	switch {
	case !has:
		return false, qnxifs.ErrNoStartupHeader
	case d.ed == nil:
		return false, Errf("err.ro", d.ReadOnly)
	case m == cur:
		return false, nil
	}
	if err := d.ed.SetMark(m); err != nil {
		return false, err
	}
	d.img = d.ed.Image()
	return true, nil
}

// markKindText — вид метки словами.
func markKindText(k qnxifs.MarkKind) string {
	switch k {
	case qnxifs.MarkUnmarked:
		return T("mark.unmarked")
	case qnxifs.MarkApplication:
		return T("mark.application")
	case qnxifs.MarkEmergency:
		return T("mark.emergency")
	}
	return Tf("mark.unknown", uint8(k))
}

// markShort — «аварийный, v26».
func markShort(m qnxifs.Mark) string {
	if m == 0 {
		return T("mark.unmarked")
	}
	return Tf("mark.short", markKindText(m.Kind()), m.Version())
}

// markHex — слово метки в hex.
func markHex(m qnxifs.Mark) string { return fmt.Sprintf("0x%08X", uint32(m)) }

// markChip — часть строки состояния; "" — метки нет.
func (a *App) markChip() string {
	if m, has := a.doc.Mark(); has && m != 0 {
		return Tf("st.mark", markShort(m))
	}
	return ""
}

// markProps — строки метки для свойств образа.
func markProps(s *qnxifs.StartupHeader, m qnxifs.Mark) [][2]string {
	place := Tf("mark.placeNew", qnxifs.MarkNewOffset)
	if s.OldMark() {
		place = Tf("mark.placeOld", qnxifs.MarkOldOffset)
	}
	kind := markKindText(m.Kind())
	if m == 0 {
		kind = T("mark.none")
	}
	return [][2]string{
		{T("p.markKind"), kind},
		{T("p.markVersion"), strconv.FormatUint(uint64(m.Version()), 10)},
		{T("p.markRaw"), markHex(m)},
		{T("p.markPlace"), place},
	}
}

// markWhyNot — почему метку не поменять; "" — можно.
func (a *App) markWhyNot() string {
	switch {
	case a.doc == nil:
		return T("msg.openFirst")
	case a.isEFS():
		return T("mark.onlyIFS")
	case a.doc.Startup() == nil:
		return T("mark.noStartup")
	case a.doc.ed == nil:
		return T("efs.compactRO")
	}
	return ""
}

// markForm — открытый диалог метки (для тестов и кадров).
type markForm struct {
	kind     *widget.Dropdown
	ver, raw *widget.TextInput
	cur      qnxifs.Mark
	next     qnxifs.Mark
	bad      string // текст ошибки ввода
	accept   func()
	kinds    []qnxifs.MarkKind
}

// cmdMark открывает диалог метки образа.
func (a *App) cmdMark() {
	if !a.needDoc() {
		return
	}
	if why := a.markWhyNot(); why != "" {
		a.setMsg(Tf("mark.off", why))
		a.mb.ShowInfo(T("mark.title"), Tf("mark.off", why))
		return
	}
	a.markDialog()
}

// parseMarkRaw читает слово: hex с 0x или без.
func parseMarkRaw(s string) (qnxifs.Mark, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 32)
	if s == "" || err != nil {
		return 0, false
	}
	return qnxifs.Mark(v), true
}

// setKinds — пункты списка; неизвестный вид — четвёртым.
func (f *markForm) setKinds(k qnxifs.MarkKind) {
	f.kinds = append([]qnxifs.MarkKind(nil), markKinds...)
	items := []string{T("mark.unmarked"), T("mark.application"), T("mark.emergency")}
	idx := -1
	for i, x := range f.kinds {
		if x == k {
			idx = i
		}
	}
	if idx < 0 {
		f.kinds = append(f.kinds, k)
		items = append(items, Tf("mark.unknownKeep", uint8(k)))
		idx = len(items) - 1
	}
	f.kind.SetItems(items)
	f.kind.SetSelected(idx)
}

// fromKind — выбран вид: пересчитать слово.
func (f *markForm) fromKind(idx int) {
	if idx < 0 || idx >= len(f.kinds) {
		return
	}
	v := f.next.Version()
	if n, err := strconv.ParseUint(strings.TrimSpace(f.ver.GetText()), 10, 32); err == nil && n <= qnxifs.MarkVersionMask {
		v = uint32(n)
	}
	m, err := qnxifs.NewMark(f.kinds[idx], v)
	if err != nil {
		return
	}
	f.next, f.bad = m, ""
	f.raw.SetText(markHex(m))
	f.ver.SetValidationError("")
	f.raw.SetValidationError("")
}

// fromVersion — введена версия.
func (f *markForm) fromVersion(s string) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	if err != nil || n > qnxifs.MarkVersionMask {
		f.bad = Tf("mark.badVersion", qnxifs.MarkVersionMask)
		f.ver.SetValidationError(f.bad)
		return
	}
	m, _ := qnxifs.NewMark(f.next.Kind(), uint32(n))
	f.next, f.bad = m, ""
	f.ver.SetValidationError("")
	f.raw.SetValidationError("")
	f.raw.SetText(markHex(m))
}

// fromRaw — введено слово целиком.
func (f *markForm) fromRaw(s string) {
	m, ok := parseMarkRaw(s)
	if !ok {
		f.bad = T("mark.badRaw")
		f.raw.SetValidationError(f.bad)
		return
	}
	f.next, f.bad = m, ""
	f.raw.SetValidationError("")
	f.ver.SetValidationError("")
	f.ver.SetText(strconv.FormatUint(uint64(m.Version()), 10))
	f.setKinds(m.Kind())
}

// markDialog — вид, версия, слово и предупреждение.
func (a *App) markDialog() {
	cur, _ := a.doc.Mark()
	w, h := 560, 450
	title := T("mark.title")
	if a.doc.MultiImage() {
		title = Tf("mark.titleN", a.doc.Active+1)
	}
	dlg := widget.NewDialog(title, w, h)
	dlg.SetResizable(true)
	f := &markForm{cur: cur, next: cur, kind: widget.NewDropdown()}
	f.ver, f.raw = widget.NewTextInput(""), widget.NewTextInput("0x00000000")
	f.setKinds(cur.Kind())
	f.ver.SetText(strconv.FormatUint(uint64(cur.Version()), 10))
	f.raw.SetText(markHex(cur))
	f.kind.OnChange = func(idx int, _ string) { f.fromKind(idx) }
	f.ver.OnChange = f.fromVersion
	f.raw.OnChange = f.fromRaw

	dock := widget.NewDockPanel()
	buttons := widget.NewStackPanel(widget.OrientationHorizontal)
	buttons.SetDock(widget.DockBottom)
	buttons.SetBounds(image.Rect(0, 0, w, 60))
	buttons.Padding, buttons.Spacing = 14, 8
	buttons.AddStretch()
	okBtn := widget.NewButton(T("mark.apply"))
	okBtn.SetBounds(image.Rect(0, 0, 120, 32))
	cancel := widget.NewButton(T("dlg.cancel"))
	cancel.SetBounds(image.Rect(0, 0, 120, 32))
	cancel.OnClick = func() { a.eng.CloseModal(dlg) }
	buttons.AddChild(okBtn)
	buttons.AddChild(cancel)
	dock.AddChild(buttons)

	lc := widget.CurrentTheme().LabelText
	warn := widget.NewLabel(T("mark.warn"), warnColor())
	warn.WrapText = true
	dock.AddChild(dockInset(warn, widget.DockTop, w, 96, 18, 10, 18, 0))
	cur0 := widget.NewLabel(Tf("mark.current", markShort(cur), markHex(cur)), lc)
	cur0.Muted = true
	dock.AddChild(dockInset(cur0, widget.DockTop, w, 30, 18, 4, 18, 0))
	for _, r := range []struct {
		label string
		w     widget.Widget
	}{{T("mark.kind"), f.kind}, {T("mark.version"), f.ver}, {T("mark.raw"), f.raw}} {
		dock.AddChild(dockInset(widget.NewLabel(r.label, lc), widget.DockTop, w, 28, 18, 8, 18, 0))
		dock.AddChild(dockInset(r.w, widget.DockTop, w, 36, 18, 2, 18, 2))
	}
	dock.AddChild(widget.NewLabel("", lc)) // fills the rest

	f.accept = func() {
		if f.bad != "" {
			a.mb.ShowWarning(T("mark.title"), f.bad)
			return
		}
		a.eng.CloseModal(dlg)
		next := f.next
		if next == f.cur {
			a.setMsg(T("mark.same"))
			return
		}
		if next.Kind() == f.cur.Kind() {
			a.applyMark(next)
			return
		}
		ask := Tf("mark.askKind", markKindText(f.cur.Kind()), markKindText(next.Kind())) + "\n\n" + T("mark.warn")
		a.mb.ShowSeverity(T("mark.title"), ask, widget.SeverityWarning, widget.MBYesNo, func(r widget.MessageBoxResult) {
			if r == widget.MBResultYes {
				a.applyMark(next)
			}
		})
	}
	okBtn.OnClick = f.accept
	dlg.DefaultAction = f.accept
	dlg.SetContent(dock)
	a.showDialog(dlg, okBtn)
	a.markDlg = f
}

// applyMark пишет метку в документ и обновляет вид.
func (a *App) applyMark(m qnxifs.Mark) {
	old, _ := a.doc.Mark()
	changed, err := a.doc.SetMark(m)
	if err != nil {
		a.log.Error("метка образа", "err", err)
		a.showErr(T("mark.title"), err)
		return
	}
	if !changed {
		a.setMsg(T("mark.same"))
		return
	}
	a.log.Info("метка образа", "from", markHex(old), "to", markHex(m))
	a.refreshChrome()
	a.buildMenus()
	a.setMsg(Tf("msg.mark", markShort(old), markShort(m)))
}
