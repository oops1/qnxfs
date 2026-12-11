package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

const (
	emDemo  = 3  // machine of the demo startup
	emOther = 40 // a different machine
	etExec  = 2
	etDyn   = 3
)

// elfItems — программа, библиотека и текст.
func elfItems() (exe, lib []byte, items []AddItem) {
	exe, lib = demoELF(emDemo, etExec, 1), demoELF(emDemo, etDyn, 2)
	return exe, lib, []AddItem{
		{Rel: "x", Kind: efs.KindDir},
		{Rel: "x/prog", Kind: efs.KindFile, Data: exe},
		{Rel: "x/libdemo.so", Kind: efs.KindFile, Data: lib},
		{Rel: "x/readme", Kind: efs.KindFile, Data: []byte("text\n")},
	}
}

func entryOf(t *testing.T, img *qnxifs.Image, p string) (*qnxifs.Entry, []byte) {
	t.Helper()
	for i := range img.Entries {
		if e := &img.Entries[i]; e.Path == p {
			b, _ := img.FileBytes(e)
			return e, b
		}
	}
	t.Fatalf("%s не найден", p)
	return nil, nil
}

func TestELFAddModes(t *testing.T) {
	for _, mode := range elfModes {
		t.Run(mode.String(), func(t *testing.T) {
			d := openIFS(t, DemoImage(), 0)
			before := ifsContent(t, d.Image())
			exe, lib, items := elfItems()
			res, err := d.AddEntries("", items, AddOptions{ELF: mode}, nil)
			if err != nil || len(res.ELF) != 2 {
				t.Fatalf("%+v %v", res.ELF, err)
			}
			done, raw := elfCounts(res.ELF)
			proc := mode != qnxifs.ELFRaw
			if proc && (done != 2 || raw != 0) || !proc && (done != 0 || raw != 2) {
				t.Fatalf("счёт %d/%d", done, raw)
			}
			if !strings.Contains(fmtAddSummary(res, 0), Tf("elf.counts", done, raw)) {
				t.Errorf("итог %q", fmtAddSummary(res, 0))
			}
			img, _ := savedIFS(t, d)
			got := ifsContent(t, img)
			for p, v := range before {
				if got[p] != v {
					t.Errorf("%s изменён", p)
				}
			}
			if got["x/readme"] != "text\n" {
				t.Error("текст изменён")
			}
			for p, src := range map[string][]byte{"x/prog": exe, "x/libdemo.so": lib} {
				e, b := entryOf(t, img, p)
				if len(b) != len(src) {
					t.Fatalf("%s: длина %d", p, len(b))
				}
				flagged := e.Ino&qnxifs.InoProcessed != 0
				if flagged != proc || !proc && !bytes.Equal(b, src) {
					t.Fatalf("%s: ino %#x", p, e.Ino)
				}
				if !proc {
					continue
				}
				lib := p == "x/libdemo.so"
				if (e.Ino&qnxifs.InoDataInPlace != 0) != lib || (e.Mode&0o1000 != 0) == lib {
					t.Errorf("%s: ino %#x mode %o", p, e.Ino, e.Mode)
				}
				if bytes.Contains(b, []byte(".comment")) || !bytes.Contains(b, []byte("QNX_info")) {
					t.Errorf("%s: разделы не обработаны", p)
				}
			}
		})
	}
}

func TestELFWrongMachine(t *testing.T) {
	d := openIFS(t, DemoImage(), 0)
	snap, _ := d.Bytes()
	other := demoELF(emOther, etExec, 3)
	_, _, items := elfItems()
	items = append(items, AddItem{Rel: "x/other", Kind: efs.KindFile, Data: other})
	_, err := d.AddEntries("", items, AddOptions{ELF: qnxifs.ELFProcess}, nil)
	var ae *AddError
	if !errors.Is(err, qnxifs.ErrELFUnsupported) || !errors.As(err, &ae) || ae.Item != "x/other" {
		t.Fatalf("обработка: %v", err)
	}
	if !strings.Contains(addErrText(err), T("elf.failed")) {
		t.Errorf("текст %q", addErrText(err))
	}
	if now, _ := d.Bytes(); !bytes.Equal(now, snap) || d.Dirty() || d.Tree.Find("x") != nil {
		t.Fatal("отказ изменил документ")
	}
	// авто: чужая и неразборчивая записаны как есть
	items = append(items, AddItem{Rel: "x/odd", Kind: efs.KindFile, Data: demoBinary(2000, 4)})
	res, err := d.AddEntries("", items, AddOptions{ELF: qnxifs.ELFAuto}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done, raw := elfCounts(res.ELF); done != 2 || raw != 2 {
		t.Fatalf("счёт %d/%d", done, raw)
	}
	for _, x := range res.ELF {
		if x.Path == "x/other" && (x.Report.Processed || !strings.Contains(x.Report.Reason, "machine")) {
			t.Errorf("причина %+v", x.Report)
		}
		if x.Path == "x/other" && !strings.Contains(elfReportText(x), x.Report.Reason) {
			t.Errorf("отчёт %q", elfReportText(x))
		}
	}
	img, _ := savedIFS(t, d)
	if e, b := entryOf(t, img, "x/other"); !bytes.Equal(b, other) || e.Ino&qnxifs.InoProcessed != 0 {
		t.Error("чужая программа изменена")
	}
}

func TestELFReplaceAndProps(t *testing.T) {
	a, eng, _ := newIFSApp(t, DemoImage())
	a.cfgPath = filepath.Join(t.TempDir(), "config.json")
	exe := demoELF(emDemo, etExec, 5)
	n := a.doc.Tree.Find("etc/motd")
	a.showDir(n.Parent, n.Path)
	a.replaceWith(n, exe, "prog")
	p := a.elfPick
	if p == nil || p.mode() != qnxifs.ELFRaw {
		t.Fatal("выбор режима при замене")
	}
	p.dd.SetSelected(1)
	p.dlg.DefaultAction()
	if !strings.Contains(a.msgLbl.Text(), Tf("elf.counts", 1, 0)) || len(a.elfLast) != 1 {
		t.Fatalf("итог замены %q", a.msgLbl.Text())
	}
	eng.CloseModal(nil)
	if cfg, _ := LoadConfig(a.cfgPath); cfg.ELFMode != "process" {
		t.Errorf("настройка %q", cfg.ELFMode)
	}
	if a.elfSelector(askWidth).mode() != qnxifs.ELFProcess {
		t.Error("выбор не запомнен")
	}
	a.entryProperties(a.doc.Tree.Find("etc/motd"))
	eng.CloseModal(nil)
	for k, want := range map[string]string{
		"p.elfMachine":   "3 (386)",
		"p.elfType":      T("elf.typeExec") + ", 32",
		"p.elfProcessed": T("yes"),
		"p.elfData":      T("elf.dataCopy"),
	} {
		if got := propValue(a, T(k)); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	if got := propValue(a, T("p.elfAlign")); !strings.HasPrefix(got, strings.SplitN(T("elf.alignOK"), ":", 2)[0]) || strings.Contains(got, T("elf.paddrOff")) {
		t.Errorf("размещение %q", got)
	}
	// как есть: флага нет, правило не обязано выполняться
	raw := demoELF(emDemo, etDyn, 6)
	a.replaceIFS(a.doc.Tree.Find("etc/hosts"), raw, "lib", qnxifs.ELFRaw)
	eng.CloseModal(nil)
	a.entryProperties(a.doc.Tree.Find("etc/hosts"))
	eng.CloseModal(nil)
	if propValue(a, T("p.elfProcessed")) != T("no") || propValue(a, T("p.elfType")) != T("elf.typeDyn")+", 32" {
		t.Error("свойства необработанной")
	}
	// не ELF — раздела нет
	a.entryProperties(a.doc.Tree.Find("etc/passwd"))
	eng.CloseModal(nil)
	if propValue(a, T("p.elfProcessed")) != "-" {
		t.Error("раздел ELF у текста")
	}
}

func TestELFAddDialog(t *testing.T) {
	a, eng, _ := newIFSApp(t, DemoImage())
	a.cfgPath = filepath.Join(t.TempDir(), "config.json")
	_, _, items := elfItems()
	a.confirmAdd(a.doc.Tree, items, AddOptions{}, 0)
	p := a.elfPick
	if p == nil || p.mode() != qnxifs.ELFRaw {
		t.Fatal("выбор режима")
	}
	p.dd.SetSelected(2)
	p.dlg.DefaultAction()
	if a.doc.Tree.Find("x/prog") == nil || !strings.Contains(a.msgLbl.Text(), Tf("elf.counts", 2, 0)) || len(a.elfLast) != 2 {
		t.Fatalf("добавление %q", a.msgLbl.Text())
	}
	eng.CloseModal(nil)
	if cfg, _ := LoadConfig(a.cfgPath); cfg.ELFMode != "auto" {
		t.Errorf("настройка %q", cfg.ELFMode)
	}
	// без программ выбора нет
	a.confirmAdd(a.doc.Tree, []AddItem{{Rel: "t.txt", Kind: efs.KindFile, Data: []byte("t")}}, AddOptions{}, 0)
	if a.elfPick != nil {
		t.Error("выбор без программ")
	}
	eng.CloseModal(nil)
}

func TestParseELFMode(t *testing.T) {
	for _, m := range elfModes {
		if parseELFMode(m.String()) != m {
			t.Error(m)
		}
	}
	if parseELFMode("") != qnxifs.ELFRaw || parseELFMode("bogus") != qnxifs.ELFRaw {
		t.Error("по умолчанию — как есть")
	}
}
