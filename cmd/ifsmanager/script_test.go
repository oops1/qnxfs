package main

import (
	"path/filepath"
	"strings"
	"testing"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// savedScript — сценарий и rc.local после сохранения.
func savedScript(t *testing.T, a *App) (string, string) {
	t.Helper()
	img, out := savedIFS(t, a.doc)
	d := openIFS(t, out, 0)
	s, _, err := d.BootScript()
	if err != nil {
		t.Fatal(err)
	}
	return s.String(), ifsContent(t, img)[findRC(img)]
}

func findRC(img *qnxifs.Image) string {
	for _, e := range img.Entries {
		if strings.HasSuffix(e.Path, "rc.local") {
			return e.Path
		}
	}
	return ""
}

func scriptApp(t *testing.T) *App {
	a, _, _ := newIFSApp(t, DemoImage())
	a.cfgPath = filepath.Join(t.TempDir(), "config.json")
	return a
}

// rename переименовывает через диалог ссылок.
func rename(t *testing.T, a *App, from, to string, script, text *bool) *refPick {
	t.Helper()
	n := a.doc.Tree.Find(from)
	a.showDir(n.Parent, n.Path)
	a.doMove(n, to, false)
	p := a.refPick
	if p == nil {
		t.Fatalf("%s: нет диалога ссылок", from)
	}
	if script != nil {
		p.script.SetChecked(*script)
	}
	if text != nil {
		p.text.SetChecked(*text)
	}
	p.dlg.DefaultAction()
	a.eng.CloseModal(nil)
	if a.doc.Tree.Find(to) == nil {
		t.Fatalf("%s не переименован", from)
	}
	return p
}

func TestRenameUpdatesScript(t *testing.T) {
	a := scriptApp(t)
	p := rename(t, a, "proc/boot/devc-con", "proc/boot/devc-con2", nil, nil)
	if !p.script.IsChecked() || p.text == nil || p.text.IsChecked() {
		t.Fatal("флажки по умолчанию")
	}
	if !strings.Contains(p.list.GetText(), "/proc/boot/devc-con → /proc/boot/devc-con2") || !strings.Contains(p.list.GetText(), T("refs.inexact")) {
		t.Errorf("список %q", p.list.GetText())
	}
	done, left := refCounts(a.refsLast)
	if done != 1 || left == 0 || !strings.Contains(a.msgLbl.Text(), Tf("refs.counts", done, left)) {
		t.Errorf("итог %d/%d %q", done, left, a.msgLbl.Text())
	}
	s, rc := savedScript(t, a)
	if !strings.Contains(s, "/proc/boot/devc-con2 #argv0=devc-con -n2") || !strings.Contains(rc, "/proc/boot/devc-con -n4") {
		t.Errorf("сценарий:\n%s\nrc: %q", s, rc)
	}
	cfg, _ := LoadConfig(a.cfgPath)
	if cfg.UpdateScript == nil || !*cfg.UpdateScript || cfg.UpdateTextFiles == nil || *cfg.UpdateTextFiles {
		t.Errorf("настройки %+v", cfg)
	}
	// текстовые скрипты — по флажку, он запоминается
	on := true
	b := scriptApp(t)
	b.cfgPath = a.cfgPath
	rename(t, b, "proc/boot/devc-con", "proc/boot/devc-con3", nil, &on)
	if _, rc := savedScript(t, b); !strings.Contains(rc, "/proc/boot/devc-con3 -n4") {
		t.Errorf("rc: %q", rc)
	}
	n := b.doc.Tree.Find("proc/boot/devc-con3")
	b.doMove(n, "proc/boot/devc-con4", false)
	if b.refPick == nil || b.refPick.text == nil || !b.refPick.text.IsChecked() {
		t.Error("флажок текстовых не запомнен")
	}
	b.eng.CloseModal(nil)
}

func TestRenameScriptOff(t *testing.T) {
	a := scriptApp(t)
	off := false
	rename(t, a, "proc/boot/devc-con", "proc/boot/dc", &off, nil)
	if done, _ := refCounts(a.refsLast); done != 0 {
		t.Error("обновлено при выключенном флажке")
	}
	if s, _ := savedScript(t, a); !strings.Contains(s, "/proc/boot/devc-con -n2") {
		t.Errorf("сценарий изменён:\n%s", s)
	}
	n := a.doc.Tree.Find("proc/boot/ksh")
	a.doMove(n, "proc/boot/ksh2", false)
	if a.refPick == nil || a.refPick.script.IsChecked() {
		t.Error("выбор не запомнен")
	}
	a.eng.CloseModal(nil)
}

func TestRenameDirPATH(t *testing.T) {
	a := scriptApp(t)
	rename(t, a, "proc/boot", "proc/sbin", nil, nil)
	s, _ := savedScript(t, a)
	for _, want := range []string{"PATH=/proc/sbin:/bin", "/proc/sbin/devc-con", "procmgr_symlink /proc/sbin/libc.so.6", "/proc/sbin/ksh"} {
		if !strings.Contains(s, want) {
			t.Errorf("нет %q в\n%s", want, s)
		}
	}
	if strings.Contains(s, "/proc/boot") {
		t.Errorf("остался старый путь:\n%s", s)
	}
}

func TestRenameInexactOnly(t *testing.T) {
	a := scriptApp(t)
	before, _ := savedScript(t, a)
	p := rename(t, a, "proc/boot/logd", "proc/boot/logd2", nil, nil)
	if p.script != nil || p.text != nil {
		t.Fatal("флажки при одних неточных")
	}
	for _, r := range a.refsLast {
		if r.Exact || r.Applied {
			t.Errorf("точная ссылка %+v", r)
		}
	}
	if s, _ := savedScript(t, a); s != before {
		t.Error("сценарий изменён")
	}
}

func TestNoRefsNoDialog(t *testing.T) {
	a := scriptApp(t)
	n := a.doc.Tree.Find("etc/motd")
	a.showDir(n.Parent, n.Path)
	a.doMove(n, "etc/motd2", false)
	if a.refPick != nil || a.doc.Tree.Find("etc/motd2") == nil || len(a.refsLast) != 0 {
		t.Fatal("лишний диалог или нет переименования")
	}
}

func TestBootScriptViewer(t *testing.T) {
	a := scriptApp(t)
	if a.scriptWhyNot() != "" {
		t.Fatal(a.scriptWhyNot())
	}
	a.cmdBootScript()
	v := a.scriptDlg
	s, _, _ := a.doc.BootScript()
	if v == nil || v.tb.GetText() != s.String() || !strings.Contains(v.title, "8") {
		t.Fatalf("просмотр %v", v)
	}
	for _, want := range []string{"display_msg", "waitfor /dev/con1", "procmgr_symlink", "PATH=/proc/boot:/bin", "[+session]"} {
		if !strings.Contains(v.tb.GetText(), want) {
			t.Errorf("нет %q", want)
		}
	}
	v.f.set("/DEV/CON1")
	if !v.f.next() || len(v.f.LineSpans(0, "waitfor /dev/con1 5")) != 1 {
		t.Error("поиск")
	}
	first := v.tb.CaretPosition()
	v.f.next()
	if v.tb.CaretPosition() == first {
		t.Error("поиск далее")
	}
	v.show()
	if a.cur == nil || a.cur.Path != "proc/boot" || a.selectedPath() != "proc/boot/.script" {
		t.Errorf("показ записи: %v %q", a.cur, a.selectedPath())
	}
	// просмотр файла сценария: декодированный вид
	a.viewNode(a.doc.Tree.Find("proc/boot/.script"))
	if a.viewDecoded == nil {
		t.Fatal("нет переключателя")
	}
	a.viewDecoded.SetChecked(true)
	a.viewDecoded.OnChange(true)
	a.eng.CloseModal(nil)
}

func TestScriptUnavailable(t *testing.T) {
	SetLang(LangRU)
	d := openIFS(t, WrapStartup(BuildImagefs(DemoEntries(), "/", 10, 0, 1714557600)), 0)
	a := &App{doc: d}
	if a.scriptWhyNot() != T("script.none") {
		t.Errorf("без сценария: %q", a.scriptWhyNot())
	}
	d2 := openIFS(t, DemoContainer(), 1)
	a.doc = d2
	if a.scriptWhyNot() != T("script.bad") {
		t.Errorf("текст вместо сценария: %q", a.scriptWhyNot())
	}
	a.doc = openDemoEFS(t)
	if a.scriptWhyNot() == "" {
		t.Error("EFS")
	}
}

func TestDeleteWarnsRefs(t *testing.T) {
	a := scriptApp(t)
	if w := a.deleteRefsText(a.doc.Tree.Find("proc/boot/devc-con")); !strings.Contains(w, Tf("refs.delWarn", 3)) {
		t.Errorf("предупреждение %q", w)
	}
	if w := a.deleteRefsText(a.doc.Tree.Find("etc/motd")); w != "" {
		t.Errorf("лишнее %q", w)
	}
	a.deleteNode(a.doc.Tree.Find("proc/boot/devc-con"))
	a.eng.CloseModal(nil)
	if a.doc.Dirty() {
		t.Error("удалено без ответа")
	}
}
