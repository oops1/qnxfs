package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const bootPath = "proc/boot/procnto-smp-instr"

func docBytes(t *testing.T, a *App) []byte {
	t.Helper()
	b, err := a.doc.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func bootApp(t *testing.T) (*App, []byte) {
	t.Helper()
	a, _, _ := newIFSApp(t, DemoImage())
	return a, docBytes(t, a)
}

func TestBootDemoBound(t *testing.T) {
	a, _ := bootApp(t)
	n := a.doc.Tree.Find(bootPath)
	if !a.doc.IsBootFile(n.Entry) || !a.doc.ed.IsBootEntry(n.Entry) {
		t.Fatal("не загрузочная программа")
	}
	slots := a.doc.BootSlots(n.Entry)
	if len(slots) != 2 {
		t.Fatalf("сегментов %d", len(slots))
	}
	for i, s := range slots {
		if !s.Formula {
			t.Errorf("сегмент %d не на своём адресе: %#x", i, s.Paddr)
		}
	}
	if a.classOf(n).Icon != IconBoot {
		t.Error("нет значка загрузочной программы")
	}
}

func TestBootDeleteRefused(t *testing.T) {
	a, orig := bootApp(t)
	for _, p := range []string{bootPath, "proc/boot", "proc", "proc/boot/.script"} {
		a.bootMsg = ""
		n := a.doc.Tree.Find(p)
		if n == nil {
			t.Fatalf("нет %s", p)
		}
		a.deleteNode(n)
		a.eng.CloseModal(nil)
		want := T("boot.isProg")[:6]
		if p == "proc/boot/.script" {
			want = Tf("boot.isScript", "")
		}
		if !strings.Contains(a.bootMsg, Tf("boot.delRefused", DisplayPath(p))) || !strings.Contains(a.bootMsg, strings.TrimPrefix(want, "%s")) {
			t.Errorf("%s: %q", p, a.bootMsg)
		}
		if !strings.Contains(a.bootMsg, T("boot.why")) {
			t.Errorf("%s: нет пояснения", p)
		}
	}
	// В обход проверки: отказ библиотеки, документ цел.
	for _, p := range []string{bootPath, "proc"} {
		a.bootMsg = ""
		a.doDelete(a.doc.Tree.Find(p), p == "proc")
		a.eng.CloseModal(nil)
		if !strings.Contains(a.bootMsg, "boot program cannot be deleted") || !strings.Contains(a.bootMsg, T("boot.why")) {
			t.Errorf("%s: %q", p, a.bootMsg)
		}
	}
	if a.doc.Dirty() || !bytes.Equal(docBytes(t, a), orig) {
		t.Error("документ изменён")
	}
	// Обычное удаление работает.
	a.doDelete(a.doc.Tree.Find("etc/motd"), false)
	if a.doc.Tree.Find("etc/motd") != nil {
		t.Error("обычный файл не удалён")
	}
}

func TestBootReplace(t *testing.T) {
	a, orig := bootApp(t)
	n := a.doc.Tree.Find(bootPath)
	own, err := a.doc.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(data []byte) {
		t.Helper()
		a.bootMsg, a.elfPick = "", nil
		a.replaceWith(a.doc.Tree.Find(bootPath), data, "x")
		if a.elfPick != nil || a.bootAsk == nil {
			t.Fatal("выбор ELF показан или нет предупреждения")
		}
		a.bootAsk.DefaultAction()
		a.eng.CloseModal(nil)
	}
	// Сам собой — принят, байты те же.
	replace(own)
	if a.bootMsg != "" || !bytes.Equal(docBytes(t, a), orig) {
		t.Fatalf("замена собой: %q", a.bootMsg)
	}
	// Больше прежнего — отказ.
	replace(append(append([]byte{}, own...), make([]byte, 64)...))
	if !strings.Contains(a.bootMsg, "would ") {
		t.Errorf("больше: %q", a.bootMsg)
	}
	// Привязан к другим адресам — отказ с адресами.
	other := append([]byte{}, own...)
	bindBoot(other, 0x0200_0000)
	replace(other)
	if !strings.Contains(a.bootMsg, "bound to 0x2") || !strings.Contains(a.bootMsg, T("boot.why")) {
		t.Errorf("чужие адреса: %q", a.bootMsg)
	}
	if !bytes.Equal(docBytes(t, a), orig) {
		t.Error("документ изменён отказами")
	}
}

func TestBootExpert(t *testing.T) {
	a, _ := bootApp(t)
	if a.bootChip() != "" {
		t.Fatal("пометка без режима")
	}
	a.cmdBootEdits()
	a.eng.CloseModal(nil) // отказ от подтверждения
	if a.doc.BootEdits() {
		t.Fatal("включено без подтверждения")
	}
	a.cmdBootEdits()
	a.bootAsk.DefaultAction()
	if !a.doc.BootEdits() || !strings.Contains(a.infoLbl.Text(), T("st.bootEdits")) || !chipWarn(T("st.bootEdits")) {
		t.Fatalf("режим эксперта не виден: %q", a.infoLbl.Text())
	}
	if !a.bootMenuItem().Checked {
		t.Error("пункт меню не отмечен")
	}
	// Сбрасывается при открытии другого документа.
	other := filepath.Join(t.TempDir(), "other.ifs")
	if err := os.WriteFile(other, DemoImage(), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openPath(other)
	a.eng.CloseModal(nil)
	if a.doc.Path != other || a.doc.BootEdits() || a.bootChip() != "" || a.bootMenuItem().Checked {
		t.Fatal("режим пережил открытие другого документа")
	}
	a.cmdBootEdits()
	a.bootAsk.DefaultAction()
	if a.doc.bootBlocked(a.doc.Tree.Find("proc")) != nil {
		t.Error("проверка до удаления не снята")
	}
	n := a.doc.Tree.Find(bootPath)
	own, _ := a.doc.ReadFile(n)
	a.bootMsg = ""
	a.replaceWith(n, append(own, 1, 2, 3, 4), "x")
	a.eng.CloseModal(nil)
	if a.bootMsg != "" {
		t.Fatalf("замена в режиме эксперта: %q", a.bootMsg)
	}
	a.doDelete(a.doc.Tree.Find(bootPath), false)
	a.eng.CloseModal(nil)
	if a.bootMsg != "" || a.doc.Tree.Find(bootPath) != nil {
		t.Fatalf("удаление в режиме эксперта: %q", a.bootMsg)
	}
	cfg, _ := json.Marshal(a.cfg)
	if strings.Contains(strings.ToLower(string(cfg)), "bootedit") {
		t.Errorf("режим в настройках: %s", cfg)
	}
	a.cmdBootEdits()
	if a.doc.BootEdits() || a.bootChip() != "" {
		t.Error("не выключается")
	}
}

func TestBootProps(t *testing.T) {
	a, _ := bootApp(t)
	a.entryProperties(a.doc.Tree.Find(bootPath))
	a.eng.CloseModal(nil)
	if propValue(a, T("p.bootProg")) != "да" || propValue(a, T("p.bootAt")) != "да" ||
		propValue(a, T("p.bootGuard")) != T("boot.guardOn") {
		t.Errorf("свойства: %q %q", propValue(a, T("p.bootProg")), propValue(a, T("p.bootAt")))
	}
	seg := propValue(a, Tf("p.bootSeg", 0))
	if !strings.HasPrefix(seg, "смещение 0x0 → физ. 0x00100") || !strings.Contains(seg, "вирт. 0x08048000") {
		t.Errorf("сегмент: %q", seg)
	}
	a.entryProperties(a.doc.Tree.Find("proc/boot/.script"))
	a.eng.CloseModal(nil)
	if propValue(a, T("p.bootScript")) != "да" || propValue(a, T("p.bootGuard")) != "удаление запрещено" {
		t.Error("свойства сценария")
	}
	a.entryProperties(a.doc.Tree.Find("etc/motd"))
	a.eng.CloseModal(nil)
	if propValue(a, T("p.bootProg")) != "нет" || propValue(a, T("p.bootAt")) != "-" {
		t.Error("свойства обычного файла")
	}
}
