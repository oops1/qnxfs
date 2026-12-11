package main

import (
	"bytes"
	"debug/elf"
	"fmt"
	"strings"

	"github.com/oops1/headless-gui/v4/widget"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// elfModes — порядок пунктов выбора.
var elfModes = []qnxifs.ELFMode{qnxifs.ELFRaw, qnxifs.ELFProcess, qnxifs.ELFAuto}

// parseELFMode — режим из настроек; по умолчанию как есть.
func parseELFMode(s string) qnxifs.ELFMode {
	for _, m := range elfModes {
		if m.String() == s {
			return m
		}
	}
	return qnxifs.ELFRaw
}

func elfModeKey(m qnxifs.ELFMode) string { return "elf.mode." + m.String() }

// elfPick — выбор режима ELF в диалоге.
type elfPick struct {
	dd    *widget.Dropdown
	note  *widget.Label
	parts []widget.Widget // top to bottom
	dlg   *widget.Dialog  // for tests
}

func (p *elfPick) mode() qnxifs.ELFMode {
	if i := p.dd.Selected(); i >= 0 && i < len(elfModes) {
		return elfModes[i]
	}
	return qnxifs.ELFRaw
}

// elfSelector — подпись, список режимов и пояснение.
func (a *App) elfSelector(w int) *elfPick {
	p := &elfPick{dd: widget.NewDropdown()}
	var items []string
	for _, m := range elfModes {
		items = append(items, T(elfModeKey(m)))
	}
	p.dd.SetItems(items)
	cur := parseELFMode(a.cfg.ELFMode)
	for i, m := range elfModes {
		if m == cur {
			p.dd.SetSelected(i)
		}
	}
	lc := widget.CurrentTheme().LabelText
	p.note = widget.NewLabel("", lc)
	p.note.WrapText = true
	p.note.Muted = true
	setNote := func() { p.note.SetText(T(elfModeKey(p.mode())+".note") + " " + T("elf.unverified")) }
	setNote()
	p.dd.OnChange = func(int, string) { setNote() }
	p.parts = []widget.Widget{
		dockInset(widget.NewLabel(T("elf.label"), lc), widget.DockBottom, w, 26, 18, 4, 18, 0),
		dockInset(p.dd, widget.DockBottom, w, 36, 18, 2, 18, 2),
		dockInset(p.note, widget.DockBottom, w, 92, 18, 4, 18, 0),
	}
	return p
}

// keepELFMode запоминает выбор в настройках.
func (a *App) keepELFMode(m qnxifs.ELFMode) {
	if a.cfg.ELFMode == m.String() {
		return
	}
	a.cfg.ELFMode = m.String()
	a.saveConfig()
}

// elfReportText — одна строка отчёта по программе.
func elfReportText(x ELFItem) string {
	r := x.Report
	p := DisplayPath(x.Path)
	if !r.Processed {
		why := r.Reason
		if why == "" || why == "raw mode" {
			why = T("elf.rawChosen")
		}
		return Tf("elf.itemRaw", p, why)
	}
	removed := T("elf.none")
	if len(r.Removed) > 0 {
		removed = strings.Join(r.Removed, ", ")
	}
	kept := T("elf.none")
	if len(r.Kept) > 0 {
		kept = strings.Join(r.Kept, ", ")
	}
	return Tf("elf.itemDone", p, removed, kept, FormatSize(r.ZeroedBytes), elfDataText(r.DataInPlace), FormatHex32(r.TextPaddr))
}

func elfDataText(inPlace bool) string {
	if inPlace {
		return T("elf.dataInPlace")
	}
	return T("elf.dataCopy")
}

// FormatHex32 — адрес в шестнадцатеричном виде.
func FormatHex32(v uint32) string { return fmt.Sprintf("0x%08X", v) }

// showELFResult — итог по программам с кнопкой подробностей.
func (a *App) showELFResult(list []ELFItem, mode qnxifs.ELFMode) {
	a.elfLast = list
	if len(list) == 0 || mode == qnxifs.ELFRaw {
		return
	}
	done, raw := elfCounts(list)
	lines := []string{Tf("elf.counts", done, raw)}
	var rawList []string
	for _, x := range list {
		if !x.Report.Processed {
			rawList = append(rawList, DisplayPath(x.Path))
		}
	}
	if len(rawList) > 0 {
		lines = append(lines, T("elf.rawListed"))
		lines = append(lines, strings.Split(listHead(rawList, 5), "\n")...)
	}
	a.askButtons(T("elf.title"), strings.Join(lines, "\n"), nil, []string{T("dlg.ok"), T("elf.details")}, func(i int) {
		if i == 1 {
			a.showELFDetails(list)
		}
	})
}

// showELFDetails — построчный отчёт по программам.
func (a *App) showELFDetails(list []ELFItem) {
	var b strings.Builder
	for i, x := range list {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(elfReportText(x))
	}
	tb := widget.NewTextBox("")
	tb.ReadOnly = true
	tb.Wrap = true
	tb.SetText(b.String())
	done, raw := elfCounts(list)
	w, h := 820, 520
	if cw, ch := a.eng.CanvasSize(); cw < w+40 || ch < h+40 {
		w, h = min(w, cw-40), min(h, ch-40)
	}
	dlg, primary := a.dialogFrame(T("elf.title"), Tf("elf.counts", done, raw), tb, w, h)
	a.showDialog(dlg, primary)
}

// elfRows — свойства программы в образе IFS.
func (a *App) elfRows(e *qnxifs.Entry, data []byte, sec func(string), add func(string, any)) {
	if !isELF(data) {
		return
	}
	sec(T("sec.elf"))
	if f, err := elf.NewFile(bytes.NewReader(data)); err == nil {
		add(T("p.elfMachine"), fmt.Sprintf("%d (%s)", uint16(f.Machine), strings.TrimPrefix(f.Machine.String(), "EM_")))
		kind := T("elf.typeOther")
		switch f.Type {
		case elf.ET_EXEC:
			kind = T("elf.typeExec")
		case elf.ET_DYN:
			kind = T("elf.typeDyn")
		}
		add(T("p.elfType"), fmt.Sprintf("%s, %s", kind, strings.TrimPrefix(f.Class.String(), "ELFCLASS")))
		f.Close()
	} else {
		add(T("p.elfType"), Tf("p.error", err.Error()))
	}
	processed := e.Ino&qnxifs.InoProcessed != 0
	add(T("p.elfProcessed"), yesNo(processed))
	if processed {
		add(T("p.elfData"), elfDataText(e.Ino&qnxifs.InoDataInPlace != 0))
	}
	add(T("p.elfAlign"), a.elfAlignText(e, data, processed))
}

// elfAlignText — соблюдено ли правило страницы.
func (a *App) elfAlignText(e *qnxifs.Entry, data []byte, processed bool) string {
	phase, err := qnxifs.ELFPhase(data)
	if err != nil {
		return T("elf.alignNA")
	}
	img := a.doc.Image()
	if img.Startup == nil {
		return T("elf.alignNoBase")
	}
	addr := img.Startup.ImagePaddr + uint32(img.Startup.StartupSize) + uint32(e.Offset)
	have := int(addr % 4096)
	if have != phase {
		return Tf("elf.alignBad", FormatHex32(addr), phase, have)
	}
	s := Tf("elf.alignOK", FormatHex32(addr), phase)
	if processed {
		d := qnxifs.ELFDataCopy
		if e.Ino&qnxifs.InoDataInPlace != 0 {
			d = qnxifs.ELFDataInPlace
		}
		again, _, err := qnxifs.ProcessELF(data, qnxifs.ELFOptions{Endian: img.Endian, Addr: addr, Data: d})
		if err != nil || !bytes.Equal(again, data) {
			s += "; " + T("elf.paddrOff")
		}
	}
	return s
}
