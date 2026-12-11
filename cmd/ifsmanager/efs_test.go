package main

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

func openDemoEFS(t *testing.T) *Document {
	t.Helper()
	d, err := OpenDocument("", "demo.efs", DemoEFS(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEFSOpenAndModel(t *testing.T) {
	d := openDemoEFS(t)
	if !d.IsEFS() || d.Editable() || !errors.Is(d.ReadOnly, ErrEFSReadOnly) {
		t.Fatalf("формат %v, правка %v", d.Format, d.Editable())
	}
	if d.Mountpoint() != "/mnt/flash" || d.MultiImage() {
		t.Errorf("точка монтирования %q", d.Mountpoint())
	}
	if d.Tree.Entry == nil || len(d.Entries()) != len(d.EFS().Entries)+1 {
		t.Errorf("записей %d", len(d.Entries()))
	}
	n := d.Tree.Find("etc/settings.conf")
	if n == nil {
		t.Fatal("нет сжатого файла")
	}
	x := d.EFSEntry(n.Entry)
	if x == nil || !x.Compressed || n.Entry.Size != len(DemoEFSText()) || x.Size >= n.Entry.Size {
		t.Fatalf("сжатый файл: %+v", x)
	}
	data, err := d.ReadFile(n)
	if err != nil || string(data) != DemoEFSText() {
		t.Fatalf("содержимое сжатого файла: %v", err)
	}
	if h := d.Head(n.Entry); !bytes.HasPrefix([]byte(DemoEFSText()), h) || len(h) == 0 {
		t.Errorf("начало сжатого файла: %q", h)
	}
	if h, ok := d.InflatorInfo(x); !ok || h.Type != efs.CompressLZO || h.BlockSize != 1024 {
		t.Errorf("заголовок inflator: %+v %v", h, ok)
	}
	if l := d.Tree.Find("bin/sh"); l == nil || l.Entry.Kind != qnxifs.KindSymlink || l.Entry.Target != "/proc/boot/ksh" {
		t.Error("ссылка bin/sh")
	}
	tool := d.Tree.Find("bin/tool")
	if tool == nil || len(d.EFSEntry(tool.Entry).Extents) < 2 {
		t.Error("bin/tool должен занимать несколько экстентов")
	}
	if cl := Classify(tool, d.Head(tool.Entry), false); cl.TypeKey != "type.exec" {
		t.Errorf("тип bin/tool: %s", cl.TypeKey)
	}
	if tmp := d.Tree.Find("tmp"); tmp == nil || !tmp.IsDir() || len(tmp.Children) != 0 {
		t.Error("пустой каталог tmp")
	}
}

func TestEFSFormatFlag(t *testing.T) {
	for s, want := range map[string]DocFormat{"": FormatAuto, "auto": FormatAuto, "IFS": FormatIFS, "efs": FormatEFS} {
		if f, ok := ParseFormat(s); !ok || f != want {
			t.Errorf("ParseFormat(%q) = %v %v", s, f, ok)
		}
	}
	if _, ok := ParseFormat("ext2"); ok {
		t.Error("ext2 принят")
	}
	if _, err := OpenDocumentAs("", "x", DemoImage(), 0, FormatEFS); err == nil {
		t.Error("IFS открыт как EFS")
	}
	if _, err := OpenDocumentAs("", "x", DemoEFS(), 0, FormatIFS); err == nil {
		t.Error("EFS открыт как IFS")
	}
	if d, err := OpenDocument("", "x", DemoImage(), 0); err != nil || d.IsEFS() {
		t.Errorf("IFS по умолчанию: %v", err)
	}
}

func TestEFSExtractAll(t *testing.T) {
	d := openDemoEFS(t)
	dest := t.TempDir()
	st, err := ExtractAll(d.Entries(), d.ReadEntry, dest)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 5 || st.Skipped != 1 || st.Failed != 0 || st.Rejected != 0 {
		t.Errorf("итог: %+v", st)
	}
	got, err := os.ReadFile(filepath.Join(dest, "etc", "settings.conf"))
	if err != nil || string(got) != DemoEFSText() {
		t.Errorf("settings.conf: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dest, "tmp")); err != nil || !fi.IsDir() {
		t.Error("каталог tmp не создан")
	}
}

func TestEFSAppReadOnly(t *testing.T) {
	SetLang(LangRU)
	src := filepath.Join(t.TempDir(), "flash.bin")
	if err := os.WriteFile(src, DemoEFS(), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.openPath(src)
	if !a.isEFS() {
		t.Fatal("EFS не открыт")
	}
	eng.CloseModal(nil)
	if a.imgShown || !strings.Contains(a.infoLbl.Text(), "EFS") || !strings.Contains(a.infoLbl.Text(), "/mnt/flash") {
		t.Errorf("строка состояния: %q", a.infoLbl.Text())
	}
	if a.cols[6].col.Header() != "Экстенты" || a.cols[7].col.Header() != "Первый" {
		t.Errorf("заголовки: %q %q", a.cols[6].col.Header(), a.cols[7].col.Header())
	}
	for _, it := range a.tbItems {
		if it.btn.IsEnabled() == it.edit {
			t.Errorf("кнопка %s: доступна=%v", it.icon, it.btn.IsEnabled())
		}
	}
	n := a.doc.Tree.Find("etc/settings.conf")
	a.showDir(n.Parent, n.Path)
	r := a.selectedRow()
	if r == nil || r.node != n || !strings.HasSuffix(r.Type, T("row.compressed")) || r.Offset != "1" || r.Inode == "" {
		t.Fatalf("строка: %+v", r)
	}
	before := len(a.doc.Entries())
	for _, cmd := range []func(){a.cmdDelete, a.cmdReplace, a.cmdSave, a.cmdSaveAs} {
		a.setMsg("")
		cmd()
		eng.CloseModal(nil)
		if a.msgLbl.Text() != T("msg.efsRO") {
			t.Errorf("правка не отклонена: %q", a.msgLbl.Text())
		}
	}
	a.setMsg("")
	gb := a.grid.Bounds()
	dropY := -1
	for y := gb.Min.Y; y < gb.Max.Y && dropY < 0; y++ {
		if a.grid.Grid.RowIndexAtY(y) == a.rowIndex(r) {
			dropY = y + 2
		}
	}
	if dropY < 0 {
		t.Fatal("строка не найдена на экране")
	}
	eng.SendFilesDropped(gb.Min.X+60, dropY, []string{src})
	eng.Flush()
	eng.CloseModal(nil)
	if a.doc.Dirty() || len(a.doc.Entries()) != before || a.doc.Tree.Find("etc/settings.conf") == nil {
		t.Error("EFS изменён")
	}
	if err := a.doc.Delete(n); !errors.Is(err, ErrEFSReadOnly) {
		t.Errorf("Delete: %v", err)
	}
	if _, err := a.doc.Replace(n, []byte("x")); !errors.Is(err, ErrEFSReadOnly) {
		t.Errorf("Replace: %v", err)
	}
	b, _ := os.ReadFile(src)
	if !bytes.Equal(b, DemoEFS()) {
		t.Error("файл на диске изменён")
	}
}

func TestEFSShots(t *testing.T) {
	dir := t.TempDir()
	frames, err := RunShots(dir, "", 0, FormatEFS, ThemeDark, LangEN, quiet)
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
		if err != nil || img.Bounds().Dx() != winW {
			t.Fatalf("%s: %v", p, err)
		}
		colors := map[uint32]bool{}
		for y := 0; y < winH; y += 9 {
			for x := 0; x < winW; x += 9 {
				r, g, b, _ := img.At(x, y).RGBA()
				colors[r>>8<<16|g>>8<<8|b>>8] = true
			}
		}
		if len(colors) < 10 {
			t.Errorf("%s: кадр почти пустой", filepath.Base(p))
		}
	}
}
