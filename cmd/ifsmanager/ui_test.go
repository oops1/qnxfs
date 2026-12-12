package main

import (
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// Кадры без окна: файлы есть и не однотонные.
func TestShots(t *testing.T) {
	dir := t.TempDir()
	frames, err := RunShots(dir, "", 0, FormatAuto, ThemeLight, LangRU, image.Point{}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) < 6 {
		t.Fatalf("кадров %d", len(frames))
	}
	for _, p := range frames {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		b := img.Bounds()
		if b.Dx() != winW || b.Dy() != winH {
			t.Errorf("%s: размер %v", p, b)
		}
		colors := map[[4]uint32]bool{}
		for y := b.Min.Y; y < b.Max.Y; y += 7 {
			for x := b.Min.X; x < b.Max.X; x += 7 {
				r, g, bl, a := img.At(x, y).RGBA()
				colors[[4]uint32{r, g, bl, a}] = true
			}
		}
		if len(colors) < 10 {
			t.Errorf("%s: кадр почти пустой (%d цветов)", filepath.Base(p), len(colors))
		}
	}
}

// Открытие файла, замена и сохранение через приложение.
func TestAppOpenEditSave(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "demo.ifs")
	if err := os.WriteFile(src, DemoImage(), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.openPath(src)
	if a.doc == nil || a.doc.Path != src {
		t.Fatal("образ не открыт")
	}
	if a.doc.ReadOnly != nil {
		t.Skipf("редактор недоступен: %v", a.doc.ReadOnly)
	}
	n := a.doc.Tree.Find("etc/motd")
	a.showDir(n.Parent, n.Path)
	if a.selectedNode() != n {
		t.Fatal("строка не выделена")
	}
	a.replaceWith(n, []byte("новый motd\n"), "x")
	if !a.doc.Dirty() || a.root.Title != "IFS Manager — demo.ifs*" {
		t.Errorf("заголовок: %q", a.root.Title)
	}
	a.save(a.doc.Path, nil)
	if a.doc.Dirty() || a.root.Title != "IFS Manager — demo.ifs" {
		t.Errorf("после сохранения: %q", a.root.Title)
	}
	if b, _ := os.ReadFile(BackupPath(src)); len(b) != len(DemoImage()) {
		t.Error("нет резервной копии")
	}
	data, _ := os.ReadFile(src)
	img, err := qnxifs.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Error("КС сохранённого образа")
	}
	if a.cur == nil || a.cur.Path != "etc" {
		t.Error("каталог не сохранился после записи")
	}
	// сброс файла вне списка и дерева открывает его
	other := filepath.Join(dir, "other.ifs")
	if err := os.WriteFile(other, DemoImage(), 0o644); err != nil {
		t.Fatal(err)
	}
	sb := a.msgLbl.Bounds()
	eng.SendFilesDropped(sb.Min.X+40, (sb.Min.Y+sb.Max.Y)/2, []string{other})
	eng.Flush()
	if a.doc.Path != other {
		t.Fatalf("сброс файла не открыл образ: %q", a.doc.Path)
	}
	// удаление каталога рекурсивно
	a.doDelete(a.doc.Tree.Find("etc"), true)
	if a.doc.Tree.Find("etc/motd") != nil {
		t.Error("etc не удалён")
	}
	// каталог с загрузочной программой не удаляется
	a.doDelete(a.doc.Tree.Find("proc"), true)
	eng.CloseModal(nil)
	if a.doc.Tree.Find("proc/boot/procnto-smp-instr") == nil {
		t.Error("proc удалён вместе с загрузочной программой")
	}
	// ошибки показываются окном сообщения
	a.openPath(filepath.Join(dir, "нет-такого.ifs"))
	if eng.Root() == nil || a.doc == nil {
		t.Fatal("документ потерян")
	}
}
