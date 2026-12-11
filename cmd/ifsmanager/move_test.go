package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/qnxfs/efs"
)

// moved — содержимое после переноса old→new.
func moved(m map[string][]byte, old, new string) map[string][]byte {
	out := map[string][]byte{}
	for p, b := range m {
		out[rebase(p, old, new)] = b
	}
	return out
}

func sameAs(t *testing.T, want map[string][]byte, d *Document) {
	t.Helper()
	got := liveFilesOf(t, d)
	if len(got) != len(want) {
		t.Errorf("файлов %d, ждали %d", len(got), len(want))
	}
	for p, b := range want {
		if !bytes.Equal(got[p], b) {
			t.Errorf("%s: содержимое или путь", p)
		}
	}
}

func liveFilesOf(t *testing.T, d *Document) map[string][]byte {
	return snapshot(t, d)
}

func TestEFSMoveDocument(t *testing.T) {
	for name, img := range demoVariants() {
		t.Run(name, func(t *testing.T) {
			d, err := OpenDocument("", "x.efs", img, 0)
			if err != nil {
				t.Fatal(err)
			}
			hasECC := d.efs.HasECC
			want := snapshot(t, d)
			// тот же путь: ничего не меняется
			if _, err := d.MoveEFS(d.Tree.Find("etc/hosts"), "etc/hosts"); err != nil || d.Dirty() {
				t.Errorf("тот же путь: %v, dirty=%v", err, d.Dirty())
			}
			steps := []struct{ from, to string }{
				{"etc/hosts", "etc/hosts.bak"},
				{"lib", "lib2"},
				{"etc/motd", "bin/motd"},
				{"bin/tool", "tool"},
				{"etc", "bin/etc"},
			}
			for _, s := range steps {
				if _, err := d.MoveEFS(d.Tree.Find(s.from), s.to); err != nil {
					t.Fatalf("%s → %s: %v", s.from, s.to, err)
				}
				want = moved(want, s.from, s.to)
				if d.Tree.Find(s.from) != nil || d.Tree.Find(s.to) == nil || d.efsCheck != nil {
					t.Fatalf("%s → %s: дерево или проверка %v", s.from, s.to, d.efsCheck)
				}
			}
			sameAs(t, want, d)
			if d.efs.HasECC != hasECC || d.efsBadECC != 0 || !d.Dirty() {
				t.Errorf("ECC %v→%v, неверных %d", hasECC, d.efs.HasECC, d.efsBadECC)
			}
			snap := d.eed.Bytes()
			for _, c := range []struct {
				from, to string
				want     error
			}{
				{"tool", "bin/sh", efs.ErrExists},
				{"tool", "bin/..", efs.ErrBadName},
				{"bin", "bin/etc/bin", efs.ErrInvalidMove},
				{"tmp", "tmp", nil},
			} {
				if _, err := d.MoveEFS(d.Tree.Find(c.from), c.to); !errors.Is(err, c.want) && !(c.want == nil && err == nil) {
					t.Errorf("%s → %s: %v, ждали %v", c.from, c.to, err, c.want)
				}
			}
			if !bytes.Equal(d.eed.Bytes(), snap) {
				t.Error("отказы изменили образ")
			}
			if !strings.Contains(moveErrText(efs.ErrExists, "bin/sh"), "/bin/sh") || moveErrText(efs.ErrInvalidMove, "") != T("mv.invalid") {
				t.Error("тексты ошибок")
			}
		})
	}
}

func TestEFSRenameShownDir(t *testing.T) {
	a, _, src := newEFSApp(t)
	a.efsWarned = true
	want := snapshot(t, a.doc)
	etc := a.doc.Tree.Find("etc")
	a.treeItems["etc"].Expanded = true
	a.showDir(etc, "etc/motd")
	a.doMove(a.cur, "conf", false)
	if a.cur == nil || a.cur.Path != "conf" || a.selectedRow() == nil {
		t.Fatalf("текущий каталог: %+v", a.cur)
	}
	if it := a.treeItems["conf"]; it == nil || !it.Expanded {
		t.Error("раскрытие дерева не сохранилось")
	}
	if a.msgLbl.Text() != Tf("msg.moved", "/etc", "/conf") {
		t.Errorf("сообщение: %q", a.msgLbl.Text())
	}
	want = moved(want, "etc", "conf")
	// перенос файла: остаёмся в исходном каталоге
	a.showDir(a.doc.Tree.Find("conf"), "conf/motd")
	a.doMove(a.doc.Tree.Find("conf/motd"), "bin/motd", true)
	want = moved(want, "conf/motd", "bin/motd")
	if a.cur.Path != "conf" || a.doc.Tree.Find("bin/motd") == nil {
		t.Errorf("после переноса: %s", a.cur.Path)
	}
	// перенос предка показанного каталога
	a.showDir(a.doc.Tree.Find("conf"), "")
	a.doMove(a.doc.Tree.Find("conf"), "lib/conf", true)
	want = moved(want, "conf", "lib/conf")
	if a.cur.Path != "lib/conf" {
		t.Errorf("текущий после переноса предка: %s", a.cur.Path)
	}
	a.save(a.doc.Path, nil)
	data, _ := os.ReadFile(src)
	re, err := OpenDocument(src, "r", data, 0)
	if err != nil || re.efsCheck != nil {
		t.Fatalf("повторное открытие: %v %v", err, re.efsCheck)
	}
	sameAs(t, want, re)
}

func TestEFSMovePicker(t *testing.T) {
	a, eng, _ := newEFSApp(t)
	a.efsWarned = true
	n := a.doc.Tree.Find("lib")
	a.movePicker(n)
	if a.movePick == nil || !a.movePick.selectPick("") {
		t.Fatal("нет диалога")
	}
	// внутрь себя — отказ, документ не меняется
	a.movePick.selectPick("lib")
	a.movePick.accept()
	eng.CloseModal(nil)
	if a.doc.Dirty() {
		t.Fatal("перенос в себя")
	}
	a.movePick.selectPick("bin")
	a.movePick.name.SetText("libs")
	a.movePick.accept()
	if a.doc.Tree.Find("bin/libs/libdemo.so.1") == nil || !a.doc.Dirty() {
		t.Errorf("перенос через диалог: %q", a.msgLbl.Text())
	}
}

func TestMoveDisabled(t *testing.T) {
	SetLang(LangRU)
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	if err := a.OpenDemo(); err != nil {
		t.Fatal(err)
	}
	if a.allowed("rename") || a.allowed("move") || a.tree.Tree.CanUserDragNodes {
		t.Error("IFS: перенос доступен")
	}
	a.cmdRename()
	eng.CloseModal(nil)
	if a.msgLbl.Text() != Tf("add.off", T("add.onlyEFS")) {
		t.Errorf("IFS: %q", a.msgLbl.Text())
	}
	data := DemoEFS()
	data[1<<efsPow2-efs.HeadSize+12] ^= 0xff
	d, _ := OpenDocument("", "bad.efs", data, 0)
	a.setDoc(d, "", "")
	if a.allowed("move") || a.tree.Tree.CanUserDragNodes {
		t.Error("EFS только для чтения: перенос доступен")
	}
	if _, err := d.MoveEFS(d.Tree.Find("etc/hosts"), "etc/x"); err == nil {
		t.Error("перенос в образе только для чтения")
	}
	a2, _, _ := newEFSApp(t)
	if !a2.tree.Tree.CanUserDragNodes {
		t.Error("EFS: перетаскивание в дереве выключено")
	}
}

// Перенос в пустой каталог: успех или чистый отказ.
func TestEFSMoveIntoEmptyDir(t *testing.T) {
	d := openDemoEFS(t)
	want := snapshot(t, d)
	snap := d.eed.Bytes()
	_, err := d.MoveEFS(d.Tree.Find("etc/hosts"), "tmp/hosts")
	if err != nil {
		t.Logf("библиотека отказала: %v", err)
		if !bytes.Equal(d.eed.Bytes(), snap) || d.Dirty() {
			t.Error("отказ изменил образ")
		}
		return
	}
	sameAs(t, moved(want, "etc/hosts", "tmp/hosts"), d)
}
