package main

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

func TestDemoContainer(t *testing.T) {
	data := DemoContainer()
	locs := qnxifs.ScanImages(data)
	if len(locs) != 2 {
		t.Fatalf("образов: %d", len(locs))
	}
	if locs[0].Offset != 0 || locs[1].Offset != locs[0].End+DemoPadding || locs[1].End != len(data) {
		t.Errorf("раскладка: %+v", locs)
	}
	d, err := OpenDocument("", "c", data, 1)
	if err != nil {
		t.Fatal(err)
	}
	if d.Active != 1 || d.Tree.Find("etc/version") == nil {
		t.Fatal("открыт не тот образ")
	}
	if d.PaddingAfter(0) != DemoPadding || d.PaddingAfter(1) != 0 {
		t.Errorf("заполнитель: %d %d", d.PaddingAfter(0), d.PaddingAfter(1))
	}
	labels := d.ImageLabels()
	if len(labels) != 2 || !strings.HasPrefix(labels[1], "Образ 2 — 0x") || !strings.Contains(labels[0], "NONE") {
		t.Errorf("подписи: %q", labels)
	}
	if _, bounded := d.ComputeSlack(); bounded {
		t.Error("последний образ ограничен")
	}
	if d, _ := OpenDocument("", "c", data, 9); d.Active != 1 {
		t.Error("номер вне диапазона не прижат")
	}
}

func TestSwitchKeepsEdits(t *testing.T) {
	d, err := OpenDocument("", "c", DemoContainer(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.ReadOnly != nil {
		t.Skip(d.ReadOnly)
	}
	if _, err := d.Replace(d.Tree.Find("etc/motd"), []byte("first\n")); err != nil {
		t.Fatal(err)
	}
	if avail, bounded := d.ComputeSlack(); !bounded || avail <= 0 {
		t.Errorf("запас: %d %v", avail, bounded)
	}
	if err := d.Switch(1); err != nil {
		t.Fatal(err)
	}
	if !d.Dirty() || d.Active != 1 {
		t.Fatal("флаг изменения потерян")
	}
	if _, err := d.Replace(d.Tree.Find("etc/version"), []byte("second\n")); err != nil {
		t.Fatal(err)
	}
	if err := d.Switch(0); err != nil {
		t.Fatal(err)
	}
	if b, _ := d.ReadFile(d.Tree.Find("etc/motd")); string(b) != "first\n" {
		t.Errorf("правка образа 1 потеряна: %q", b)
	}
	data, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != len(DemoContainer()) {
		t.Errorf("размер файла изменился: %d", len(data))
	}
	again, err := OpenDocument("", "c", data, 1)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := again.ReadFile(again.Tree.Find("etc/version")); string(b) != "second\n" {
		t.Errorf("правка образа 2 потеряна: %q", b)
	}
}

func TestNoSpace(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "two.ifs")
	orig := DemoContainer()
	if err := os.WriteFile(src, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, slog.New(slog.NewTextHandler(&logs, nil)))
	eng.SetRoot(a.root)
	a.openPath(src)
	if a.doc == nil || !a.doc.MultiImage() || !a.imgShown {
		t.Fatal("выбор образа не показан")
	}
	if a.doc.ReadOnly != nil {
		t.Skip(a.doc.ReadOnly)
	}
	if got := a.imgDD.Items(); len(got) != 2 || a.imgDD.Selected() != 0 {
		t.Errorf("список: %q, выбран %d", got, a.imgDD.Selected())
	}
	if !strings.Contains(a.infoLbl.Text(), "образ 1/2") || !strings.HasPrefix(a.slackLbl.Text(), "запас: 2") {
		t.Errorf("строка состояния: %q | %q", a.infoLbl.Text(), a.slackLbl.Text())
	}

	n := a.doc.Tree.Find("proc/boot/libc.so.6")
	a.showDir(n.Parent, n.Path)
	a.replaceWith(n, demoBinary(int(n.Entry.Size)+DemoPadding+4096, 3), "big")
	if a.elfPick == nil {
		t.Fatal("нет выбора режима ELF")
	}
	a.elfPick.dlg.DefaultAction()
	if avail, bounded, known := a.doc.Slack(); !known || !bounded || avail >= 0 {
		t.Fatalf("запас после роста: %d %v %v", avail, bounded, known)
	}
	if !strings.Contains(a.slackLbl.Text(), "НЕ ХВАТАЕТ") || a.slackLbl.TextColor != warnColor() {
		t.Errorf("нет предупреждения: %q", a.slackLbl.Text())
	}
	eng.CloseModal(nil)

	a.save(src, nil)
	if !strings.Contains(logs.String(), "нет места") {
		t.Error("отказ сохранения не объяснён")
	}
	if b, _ := os.ReadFile(src); !bytes.Equal(b, orig) {
		t.Error("файл изменён")
	}
	if _, err := os.Stat(BackupPath(src)); err == nil {
		t.Error("резервная копия при отказе")
	}
	eng.CloseModal(nil)

	a.switchImage(1)
	if a.doc.Active != 0 || a.imgDD.Selected() != 0 {
		t.Error("переключение при нехватке места")
	}
	if _, err := a.doc.Bytes(); !errors.Is(err, qnxifs.ErrNoSpace) {
		t.Errorf("ожидалась ErrNoSpace: %v", err)
	}
	eng.CloseModal(nil)

	a.openPath(src) // отмена правок — перечитать файл
	if a.doc.Dirty() {
		t.Fatal("правки не отменены")
	}
	a.replaceWith(a.doc.Tree.Find("etc/motd"), []byte("small"), "s")
	a.switchImage(1)
	if a.doc.Active != 1 || !strings.Contains(a.infoLbl.Text(), "образ 2/2") || a.slackLbl.Text() != "запас: до конца файла" {
		t.Errorf("после переключения: %d %q %q", a.doc.Active, a.infoLbl.Text(), a.slackLbl.Text())
	}
	a.save(src, nil)
	data, _ := os.ReadFile(src)
	if len(data) != len(orig) {
		t.Fatalf("размер файла: %d", len(data))
	}
	d, err := OpenDocument(src, "x", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := d.ReadFile(d.Tree.Find("etc/motd")); string(b) != "small" {
		t.Errorf("правка не сохранена: %d байт", len(b))
	}
	if a.doc.Active != 1 || a.doc.Dirty() {
		t.Error("после сохранения активен не тот образ")
	}
}
