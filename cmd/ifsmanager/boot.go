package main

import (
	"errors"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// SetBootEdits снимает защиту загрузочной программы; не сохраняется.
func (d *Document) SetBootEdits(on bool) {
	d.bootEdits = on
	if d.ed != nil {
		d.ed.AllowBootEdits(on)
	}
}

// BootEdits — защита снята экспертом.
func (d *Document) BootEdits() bool { return d.bootEdits }

// BootSlots — привязанные сегменты загрузочной программы.
func (d *Document) BootSlots(e *qnxifs.Entry) []qnxifs.BootSlot {
	if d.ed == nil || e == nil {
		return nil
	}
	return d.ed.BootSlots(e)
}

// bootBlocked — защищённые записи в n или под ним.
func (d *Document) bootBlocked(n *Node) []string {
	if d.IsEFS() || d.bootEdits || n == nil {
		return nil
	}
	var out []string
	n.Walk(func(c *Node) {
		if c.Entry == nil || c.Entry.Kind != qnxifs.KindFile {
			return
		}
		switch {
		case d.IsBootFile(c.Entry):
			out = append(out, Tf("boot.isProg", DisplayPath(c.Path)))
		case d.isScriptEntry(c.Entry):
			out = append(out, Tf("boot.isScript", DisplayPath(c.Path)))
		}
	})
	return out
}

// bootReason — причина отказа из библиотеки без префикса.
func bootReason(err error) string {
	s := err.Error()
	if i := strings.Index(s, qnxifs.ErrBootEntry.Error()+": "); i >= 0 {
		s = s[:i] + s[i+len(qnxifs.ErrBootEntry.Error())+2:]
	}
	return s
}

// bootErrText — что запрещено, причина и почему.
func bootErrText(what string, err error) string {
	return what + "\n" + Tf("boot.reason", bootReason(err)) + "\n\n" + T("boot.why")
}

// showBootErr показывает отказ защиты; true — это он.
func (a *App) showBootErr(what string, err error) bool {
	if !errors.Is(err, qnxifs.ErrBootEntry) {
		return false
	}
	a.log.Warn("защита загрузочной программы", "what", what, "err", err)
	a.bootMsg = bootErrText(what, err)
	a.setMsg(T("boot.title"))
	a.mb.ShowError(T("boot.title"), a.bootMsg)
	return true
}

// bootChip — пометка снятой защиты в строке состояния.
func (a *App) bootChip() string {
	if a.doc != nil && a.doc.BootEdits() {
		return T("st.bootEdits")
	}
	return ""
}

// cmdBootEdits включает или выключает правку загрузочной программы.
func (a *App) cmdBootEdits() {
	if a.doc == nil || a.doc.IsEFS() || a.doc.ed == nil {
		return
	}
	if a.doc.BootEdits() {
		a.doc.SetBootEdits(false)
		a.setMsg(T("boot.offMsg"))
		a.refreshChrome()
		a.buildMenus()
		return
	}
	labels := []string{T("boot.expertOn"), T("dlg.cancel")}
	a.bootAsk = a.askButtons(T("boot.expertTitle"), T("boot.expertAsk"), nil, labels, func(i int) {
		a.bootAsk = nil
		if i != 0 {
			return
		}
		a.doc.SetBootEdits(true)
		a.log.Warn("защита загрузочной программы снята")
		a.setMsg(T("boot.onMsg"))
		a.refreshChrome()
		a.buildMenus()
	})
}

// bootMenuItem — пункт эксперта в меню «Образ».
func (a *App) bootMenuItem() widget.MenuItem {
	it := widget.MenuItem{Text: T("cmd.bootEdits"), Checkable: true, OnClick: a.cmdBootEdits}
	it.Checked = a.doc != nil && a.doc.BootEdits()
	it.Disabled = a.doc == nil || a.doc.IsEFS() || a.doc.ed == nil
	return it
}

// bootRows — свойства загрузочной программы и сценария.
func (a *App) bootRows(e *qnxifs.Entry, sec func(string), add func(string, any)) {
	d := a.doc
	switch {
	case d.IsBootFile(e):
		sec(T("sec.boot"))
		slots := d.BootSlots(e)
		if len(slots) == 0 {
			add(T("p.bootAt"), T("boot.notELF"))
			break
		}
		all := true
		for i, s := range slots {
			add(Tf("p.bootSeg", i), Tf("boot.seg", s.Offset, s.Paddr, s.Vaddr, s.Filesz, s.Memsz))
			all = all && s.Formula
		}
		add(T("p.bootAt"), yesNo(all))
		add(T("p.bootGuard"), a.guardText())
	case d.isScriptEntry(e):
		sec(T("sec.boot"))
		add(T("p.bootScript"), T("yes"))
		g := T("boot.guardScript")
		if a.doc.BootEdits() {
			g = T("boot.guardOff")
		}
		add(T("p.bootGuard"), g)
	}
}

func (a *App) guardText() string {
	if a.doc.BootEdits() {
		return T("boot.guardOff")
	}
	return T("boot.guardOn")
}

// confirmBootReplace — замена загрузочной программы: условие.
func (a *App) confirmBootReplace(n *Node, src string, next func()) {
	if a.doc.BootEdits() {
		next()
		return
	}
	msg := Tf("boot.replaceAsk", DisplayPath(n.Path), src) + "\n\n" + T("boot.replaceNote")
	a.bootAsk = a.askButtons(T("boot.replaceTitle"), msg, nil, []string{T("rep.ok"), T("dlg.cancel")}, func(i int) {
		a.bootAsk = nil
		if i == 0 {
			next()
		}
	})
}

// refuseBootDelete — отказ до подтверждения удаления.
func (a *App) refuseBootDelete(n *Node) bool {
	blocked := a.doc.bootBlocked(n)
	if len(blocked) == 0 {
		return false
	}
	msg := Tf("boot.delRefused", DisplayPath(n.Path)) + "\n" + listHead(blocked, 5) + "\n\n" + T("boot.why")
	a.bootMsg = msg
	a.setMsg(T("boot.title"))
	a.mb.ShowError(T("boot.title"), msg)
	return true
}
