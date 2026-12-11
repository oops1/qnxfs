package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

const demoStartupSize = 256

// demoNewPlacement — демо с меткой на смещении 68.
func demoNewPlacement(m qnxifs.Mark) []byte {
	b := DemoImage()
	le := binary.LittleEndian
	le.PutUint16(b[8:], 72)
	le.PutUint16(b[qnxifs.MarkTagOffset:], qnxifs.MarkTag)
	le.PutUint16(b[qnxifs.MarkTagOffset+2:], 0)
	le.PutUint32(b[qnxifs.MarkNewOffset:], uint32(m))
	le.PutUint32(b[demoStartupSize-4:], qnxifs.ChecksumRegion(b[:demoStartupSize-4], qnxifs.LittleEndian))
	return b
}

// onlyWords: отличаются лишь байты внутри разрешённых слов.
func onlyWords(t *testing.T, a, b []byte, words ...int) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("размер %d → %d", len(a), len(b))
	}
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		ok := false
		for _, w := range words {
			ok = ok || i >= w && i < w+4
		}
		if !ok {
			t.Fatalf("байт %#x изменён вне метки и КС", i)
		}
	}
}

// checkSaved: метка, КС и файлы сохранённого образа.
func checkSaved(t *testing.T, data []byte, want qnxifs.Mark, files map[string][]byte) {
	t.Helper()
	img, err := qnxifs.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := img.Startup.Mark(); m != want {
		t.Errorf("метка %v, ждали %v", m, want)
	}
	if c, ok := img.StartupChecksum(); !ok || !c.Valid() {
		t.Error("КС startup")
	}
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Error("КС образа")
	}
	got := demoFiles(t, data)
	if len(got) != len(files) {
		t.Fatalf("файлов %d, было %d", len(got), len(files))
	}
	for p, w := range files {
		if string(got[p]) != string(w) {
			t.Errorf("%s изменён", p)
		}
	}
}

func demoFiles(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	img, err := qnxifs.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for i := range img.Entries {
		e := &img.Entries[i]
		if e.Kind == qnxifs.KindFile {
			b, ok := img.FileBytes(e)
			if !ok {
				t.Fatalf("не прочитан %s", e.Path)
			}
			out[e.Path] = b
		}
	}
	return out
}

func TestMarkDocument(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
		off  int
	}{{"old", DemoImage(), qnxifs.MarkOldOffset}, {"new", demoNewPlacement(0x10000005), qnxifs.MarkNewOffset}} {
		t.Run(c.name, func(t *testing.T) {
			d, err := OpenDocument("", "demo.ifs", c.data, 0)
			if err != nil || d.ed == nil {
				t.Fatal(err, d.ReadOnly)
			}
			cur, has := d.Mark()
			if !has {
				t.Fatal("нет заголовка startup")
			}
			if changed, err := d.SetMark(cur); changed || err != nil || d.Dirty() {
				t.Fatal("та же метка пометила документ")
			}
			m, _ := qnxifs.NewMark(qnxifs.MarkEmergency, 26)
			if changed, err := d.SetMark(m); !changed || err != nil || !d.Dirty() {
				t.Fatal(err)
			}
			if got, _ := d.Mark(); got != m {
				t.Fatalf("метка %v", got)
			}
			out, err := d.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			onlyWords(t, c.data, out, c.off, demoStartupSize-4)
			checkSaved(t, out, m, demoFiles(t, c.data))
			img, _ := qnxifs.Parse(out)
			if img.Startup.OldMark() != (c.off == qnxifs.MarkOldOffset) {
				t.Error("размещение метки")
			}
		})
	}
}

// Метка во втором образе контейнера не трогает первый.
func TestMarkMultiImage(t *testing.T) {
	data := DemoContainer()
	d, err := OpenDocument("", "two.bin", data, 1)
	if err != nil || d.ed == nil {
		t.Fatal(err)
	}
	m, _ := qnxifs.NewMark(qnxifs.MarkApplication, 3)
	if _, err := d.SetMark(m); err != nil {
		t.Fatal(err)
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	locs := qnxifs.ScanImages(out)
	if len(locs) != 2 || locs[0].Startup.MarkRaw != 0 || qnxifs.Mark(locs[1].Startup.MarkRaw) != m {
		t.Fatalf("метки образов: %+v", locs)
	}
	off := locs[1].Offset
	onlyWords(t, data, out, off+qnxifs.MarkOldOffset, off+demoStartupSize-4)
}

func newIFSApp(t *testing.T, data []byte) (*App, *engine.Engine, string) {
	t.Helper()
	SetLang(LangRU)
	src := filepath.Join(t.TempDir(), "demo.ifs")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.openPath(src)
	if a.doc == nil || a.isEFS() {
		t.Fatal("IFS не открыт")
	}
	eng.CloseModal(nil)
	return a, eng, src
}

func propValue(a *App, name string) string {
	for _, r := range a.propRows {
		if p, ok := r.(*propRow); ok && p.Name == name {
			return p.Value
		}
	}
	return "-"
}

func TestMarkApp(t *testing.T) {
	data := DemoImage()
	a, eng, src := newIFSApp(t, data)
	if a.markWhyNot() != "" || a.markChip() != "" {
		t.Fatal("метка недоступна или показана без метки")
	}
	// Диалог: вид, версия, слово в обе стороны.
	a.cmdMark()
	f := a.markDlg
	if f == nil || f.kind.Selected() != 0 || f.raw.GetText() != "0x00000000" {
		t.Fatal("диалог метки")
	}
	f.kind.SetSelected(2)
	f.fromKind(2)
	f.ver.SetText("26")
	f.fromVersion("26")
	if f.raw.GetText() != "0x3000001A" {
		t.Fatalf("слово %q", f.raw.GetText())
	}
	f.fromRaw("0x1000001b")
	if f.kind.Selected() != 1 || f.ver.GetText() != "27" {
		t.Fatalf("из слова: вид %d версия %q", f.kind.Selected(), f.ver.GetText())
	}
	f.fromRaw("0x5000000A")
	if len(f.kind.Items()) != 4 || f.kind.Selected() != 3 {
		t.Fatal("неизвестный вид не показан")
	}
	f.fromVersion("11")
	if f.next != 0x5000000B {
		t.Fatalf("неизвестный вид не сохранён: %v", f.next)
	}
	f.fromVersion("x")
	f.accept()
	if a.doc.Dirty() {
		t.Fatal("ошибка ввода применена")
	}
	f.fromRaw("zz")
	if f.bad == "" {
		t.Fatal("плохое слово принято")
	}
	f.fromRaw("3000001A")
	eng.CloseModal(nil)
	f.accept() // смена вида — сначала подтверждение
	if a.doc.Dirty() {
		t.Fatal("вид сменён без подтверждения")
	}
	eng.CloseModal(nil)
	a.applyMark(f.next)
	if !a.doc.Dirty() || !strings.HasSuffix(a.root.Title, "*") {
		t.Fatal("не помечено изменённым")
	}
	if want := Tf("msg.mark", T("mark.unmarked"), "аварийный, v26"); a.msgLbl.Text() != want {
		t.Errorf("сообщение %q", a.msgLbl.Text())
	}
	chip := Tf("st.mark", "аварийный, v26")
	if !strings.Contains(a.infoLbl.Text(), chip) || chipWarn(chip) {
		t.Errorf("строка состояния %q", a.infoLbl.Text())
	}
	a.cmdProperties()
	eng.CloseModal(nil)
	if propValue(a, T("p.markKind")) != "аварийный" || propValue(a, T("p.markVersion")) != "26" ||
		propValue(a, T("p.markRaw")) != "0x3000001A" || propValue(a, T("p.markPlace")) != Tf("mark.placeOld", 52) {
		t.Errorf("свойства: %q %q %q", propValue(a, T("p.markKind")), propValue(a, T("p.markRaw")), propValue(a, T("p.markPlace")))
	}
	// Тот же вид — без подтверждения; та же метка — без изменений.
	a.cmdMark()
	f = a.markDlg
	f.fromVersion("27")
	f.accept()
	m27, _ := qnxifs.NewMark(qnxifs.MarkEmergency, 27)
	if got, _ := a.doc.Mark(); got != m27 {
		t.Fatalf("метка %v", got)
	}
	a.cmdMark()
	a.markDlg.accept()
	if a.msgLbl.Text() != T("mark.same") {
		t.Errorf("та же метка: %q", a.msgLbl.Text())
	}
	// Сохранение и повторное открытие.
	a.save(src, nil)
	if a.doc.Dirty() || strings.HasSuffix(a.root.Title, "*") {
		t.Fatal("после сохранения")
	}
	saved, _ := os.ReadFile(src)
	onlyWords(t, data, saved, qnxifs.MarkOldOffset, demoStartupSize-4)
	checkSaved(t, saved, m27, demoFiles(t, data))
	a.openPath(src)
	eng.CloseModal(nil)
	if got, _ := a.doc.Mark(); got != m27 || !strings.Contains(a.infoLbl.Text(), Tf("st.mark", "аварийный, v27")) {
		t.Errorf("после открытия: %v %q", got, a.infoLbl.Text())
	}
}

func TestMarkUnchangedClean(t *testing.T) {
	a, _, _ := newIFSApp(t, DemoImage())
	a.cmdMark()
	a.markDlg.accept()
	if a.doc.Dirty() || a.msgLbl.Text() != T("mark.same") {
		t.Fatal("без изменений документ помечен")
	}
}

func TestMarkDisabled(t *testing.T) {
	a, _, _ := newEFSApp(t)
	if a.markWhyNot() != T("mark.onlyIFS") || a.markChip() != "" {
		t.Error("EFS: метка доступна")
	}
	a.markDlg = nil
	a.cmdMark()
	if a.markDlg != nil {
		t.Error("EFS: диалог открыт")
	}
	for _, it := range a.imageMenuItems() {
		if strings.HasPrefix(it.Text, strings.TrimSuffix(T("cmd.mark"), "…")) && !it.Disabled {
			t.Error("EFS: пункт меню включён")
		}
	}
	bare := BuildImagefs(DemoEntries(), "/", 10, 11, 1714557600)
	b, _, _ := newIFSApp(t, bare)
	if b.markWhyNot() != T("mark.noStartup") {
		t.Errorf("голый imagefs: %q", b.markWhyNot())
	}
	if _, err := b.doc.SetMark(0x10000001); err == nil || b.doc.Dirty() {
		t.Error("голый imagefs: метка записана")
	}
}
