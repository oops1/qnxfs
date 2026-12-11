package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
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
	if !d.IsEFS() || !d.Editable() || d.ReadOnly != nil || d.efsCheck != nil || d.efsBadECC != 0 || d.efsFree <= 0 {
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

// newEFSApp открывает копию демо-образа EFS в приложении.
func newEFSApp(t *testing.T) (*App, *engine.Engine, string) {
	t.Helper()
	SetLang(LangRU)
	src := filepath.Join(t.TempDir(), "flash.efs")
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
	return a, eng, src
}

func TestEFSAppEditRules(t *testing.T) {
	a, eng, src := newEFSApp(t)
	info := a.infoLbl.Text()
	for _, want := range []string{"EFS", Tf("st.efsFree", HumanSize(a.doc.efsFree)), T("st.eccOK"), T("st.checkOK")} {
		if !strings.Contains(info, want) {
			t.Errorf("строка состояния без %q: %q", want, info)
		}
	}
	if a.cols[6].col.Header() != "Экстенты" || a.cols[7].col.Header() != "Первый" {
		t.Errorf("заголовки: %q %q", a.cols[6].col.Header(), a.cols[7].col.Header())
	}
	for _, it := range a.tbItems {
		want := it.icon != "save" && it.icon != "saveas"
		if it.btn.IsEnabled() != want {
			t.Errorf("кнопка %s: доступна=%v", it.icon, it.btn.IsEnabled())
		}
	}
	n := a.doc.Tree.Find("etc/settings.conf")
	a.showDir(n.Parent, n.Path)
	r := a.selectedRow()
	if r == nil || r.node != n || !strings.HasSuffix(r.Type, T("row.compressed")) || r.Offset != "1" || r.Inode == "" {
		t.Fatalf("строка: %+v", r)
	}
	for _, cmd := range []func(){a.cmdSave, a.cmdSaveAs} {
		a.setMsg("")
		cmd()
		eng.CloseModal(nil)
		if a.msgLbl.Text() != T("msg.noChanges") {
			t.Errorf("сохранение без правок: %q", a.msgLbl.Text())
		}
	}
	// сжатый файл: предупреждение каждый раз
	a.efsWarned = true
	a.replaceWith(n, []byte("x"), "x")
	eng.CloseModal(nil)
	if a.doc.Dirty() {
		t.Error("сжатый заменён без подтверждения")
	}
	a.doReplaceEFS(n, []byte("plain\n"), "x")
	x := a.doc.EFSEntry(a.doc.Tree.Find("etc/settings.conf").Entry)
	if !a.doc.Dirty() || x == nil || x.Compressed || x.Size != 6 {
		t.Errorf("сжатый после замены: %+v", x)
	}
	if b, _ := os.ReadFile(src); !bytes.Equal(b, DemoEFS()) {
		t.Error("файл на диске изменён")
	}
}

// Удаление и замена на уровне документа.
func TestEFSDocumentEdits(t *testing.T) {
	d := openDemoEFS(t)
	read := func(p string) string {
		b, err := d.ReadFile(d.Tree.Find(p))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		return string(b)
	}
	check := func(what string) {
		t.Helper()
		if d.efsCheck != nil || d.efsBadECC != 0 {
			t.Fatalf("%s: проверка %v, ECC %d", what, d.efsCheck, d.efsBadECC)
		}
	}
	for _, c := range []struct {
		name string
		data string
	}{
		{"меньше", "коротко\n"},
		{"больше", strings.Repeat("длинная строка\n", 200)},
		{"тот же", strings.Repeat("y", len(strings.Repeat("длинная строка\n", 200)))},
	} {
		free := d.efsFree
		info, err := d.ReplaceEFS(d.Tree.Find("etc/motd"), []byte(c.data))
		if err != nil || read("etc/motd") != c.data || info.NewSize != len(c.data) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.name == "тот же" && !info.InPlace || c.name == "больше" && (info.NewExtents == 0 || d.efsFree >= free) {
			t.Errorf("%s: %+v, свободно %d → %d", c.name, info, free, d.efsFree)
		}
		check(c.name)
	}
	if err := d.Delete(d.Tree.Find("etc/hosts")); err != nil || d.Tree.Find("etc/hosts") != nil {
		t.Fatalf("удаление файла: %v", err)
	}
	if err := d.Delete(d.Tree.Find("tmp")); err != nil || d.Tree.Find("tmp") != nil {
		t.Fatalf("удаление пустого каталога: %v", err)
	}
	if err := d.Delete(d.Tree.Find("bin")); !errors.Is(err, efs.ErrDirNotEmpty) {
		t.Errorf("непустой каталог: %v", err)
	}
	if n, err := d.DeleteTree(d.Tree.Find("bin")); err != nil || n != 3 || d.Tree.Find("bin/tool") != nil {
		t.Fatalf("удаление дерева: %d %v", n, err)
	}
	check("удаления")
	if !d.Dirty() || read("lib/libdemo.so.1") != string(demoBinary(1200, 6)) {
		t.Error("соседний файл повреждён")
	}
}

// Нехватка места: отказ до библиотеки, документ не тронут.
func TestEFSNoSpace(t *testing.T) {
	a, eng, _ := newEFSApp(t)
	a.efsWarned = true
	n := a.doc.Tree.Find("bin/tool")
	before := a.doc.eed.Bytes()
	a.replaceWith(n, demoBinary(n.Entry.Size+a.doc.efsFree+1, 2), "big")
	eng.CloseModal(nil)
	if a.doc.Dirty() || a.msgLbl.Text() != T("efs.noSpaceTitle") || !bytes.Equal(a.doc.eed.Bytes(), before) {
		t.Errorf("нехватка места: dirty=%v msg=%q", a.doc.Dirty(), a.msgLbl.Text())
	}
	// и ошибка библиотеки, минуя предпроверку
	if _, err := a.doc.ReplaceEFS(n, demoBinary(n.Entry.Size+a.doc.efsFree+1, 2)); !errors.Is(err, efs.ErrNoSpace) || a.doc.Dirty() {
		t.Errorf("библиотека: %v", err)
	}
}

// Битый ECC: только чтение, просмотр работает.
func TestEFSBadECCReadOnly(t *testing.T) {
	data := DemoEFS()
	data[1<<efsPow2-efs.HeadSize+12] ^= 0xff
	d, err := OpenDocument("", "bad.efs", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Editable() || d.ReadOnly == nil || d.efsBadECC == 0 {
		t.Fatalf("правка: %v, ECC %d", d.Editable(), d.efsBadECC)
	}
	if b, err := d.ReadFile(d.Tree.Find("etc/motd")); err != nil || len(b) == 0 {
		t.Errorf("просмотр: %v", err)
	}
	if err := d.Delete(d.Tree.Find("etc/motd")); err == nil {
		t.Error("удаление в образе только для чтения")
	}
	SetLang(LangRU)
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.setDoc(d, "etc", "etc/motd")
	if !strings.Contains(a.infoLbl.Text(), T("st.readOnly")) || !strings.Contains(a.infoLbl.Text(), Tf("st.eccBad", d.efsBadECC)) {
		t.Errorf("строка состояния: %q", a.infoLbl.Text())
	}
	a.cmdDelete()
	eng.CloseModal(nil)
	if a.msgLbl.Text() != T("msg.efsLocked") || a.doc.Dirty() {
		t.Errorf("удаление: %q", a.msgLbl.Text())
	}
}

func TestEFSEditSaveReopen(t *testing.T) {
	a, eng, src := newEFSApp(t)
	orig := openDemoEFS(t)
	n := a.doc.Tree.Find("etc/motd")
	a.showDir(n.Parent, n.Path)
	repl := []byte(strings.Repeat("Новый, более длинный текст motd.\n", 40))
	// первая правка ждёт подтверждения
	a.replaceWith(n, repl, "new.txt")
	eng.CloseModal(nil)
	if a.doc.Dirty() {
		t.Fatal("замена без подтверждения")
	}
	a.efsWarned = true
	a.replaceWith(n, repl, "new.txt")
	eng.CloseModal(nil)
	if !a.doc.Dirty() || !strings.Contains(a.msgLbl.Text(), "→") {
		t.Fatalf("замена не прошла: %q", a.msgLbl.Text())
	}
	if !strings.HasSuffix(a.root.Title, "*") || !strings.Contains(a.infoLbl.Text(), T("st.modified")) {
		t.Errorf("после замены: %q | %q", a.root.Title, a.infoLbl.Text())
	}
	a.doDelete(a.doc.Tree.Find("etc/hosts"), false)
	if a.msgLbl.Text() != Tf("msg.deleted", 1, "/etc/hosts") {
		t.Errorf("сообщение удаления: %q", a.msgLbl.Text())
	}
	a.doDelete(a.doc.Tree.Find("bin"), true)
	a.save(a.doc.Path, nil)
	if a.doc.Dirty() || strings.HasSuffix(a.root.Title, "*") || !a.isEFS() || !a.doc.Editable() || a.doc.efsCheck != nil {
		t.Fatalf("после сохранения: %q, проверка %v", a.root.Title, a.doc.efsCheck)
	}
	bak, err := os.ReadFile(BackupPath(src))
	if err != nil || !bytes.Equal(bak, DemoEFS()) {
		t.Fatalf("резервная копия: %v", err)
	}
	data, _ := os.ReadFile(src)
	re, err := OpenDocument(src, "r", data, 0)
	if err != nil || re.efsCheck != nil || !re.Editable() {
		t.Fatalf("повторное открытие: %v %v", err, re.efsCheck)
	}
	for i := range orig.Entries() {
		e := &orig.Entries()[i]
		got := re.Tree.Find(e.Path)
		gone := e.Path == "etc/hosts" || strings.HasPrefix(e.Path, "bin")
		if gone != (got == nil) {
			t.Errorf("%s: есть=%v", e.Path, got != nil)
		}
		if gone || e.Kind != qnxifs.KindFile {
			continue
		}
		b, err := re.ReadFile(got)
		want, _ := orig.ReadEntry(e)
		if e.Path == "etc/motd" {
			want = repl
		}
		if err != nil || !bytes.Equal(b, want) {
			t.Errorf("%s: %v", e.Path, err)
		}
	}
	// вторая правка: .bak не перезаписывается
	a.doDelete(a.doc.Tree.Find("tmp"), false)
	a.save(a.doc.Path, nil)
	if bak2, _ := os.ReadFile(BackupPath(src)); !bytes.Equal(bak2, DemoEFS()) {
		t.Error(".bak перезаписан")
	}
}
func TestLastDirsAndRecent(t *testing.T) {
	root := t.TempDir()
	d1, d2, d3 := filepath.Join(root, "img"), filepath.Join(root, "out"), filepath.Join(root, "src")
	for _, d := range []string{d1, d2, d3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfgPath := filepath.Join(root, "cfg", "config.json")
	var c Config
	if c.StartDir(DirReplace, "") != "" {
		t.Error("пустой конфиг дал каталог")
	}
	doc := filepath.Join(d3, "x.efs")
	if c.StartDir(DirImage, doc) != d3 {
		t.Error("нет отката к каталогу образа")
	}
	c.RememberDir(DirExtract, d2)
	if c.StartDir(DirImage, doc) != d2 || c.StartDir(DirReplace, "") != d2 {
		t.Error("откат к другому виду")
	}
	c.RememberDir(DirImage, d1)
	if c.StartDir(DirImage, "") != d1 || c.StartDir(DirExtract, "") != d2 {
		t.Error("свой каталог")
	}
	c.RememberDir(DirReplace, filepath.Join(root, "gone"))
	if c.StartDir(DirReplace, "") != d1 {
		t.Error("несуществующий каталог не пропущен")
	}
	var files []string
	for i := 0; i < 10; i++ {
		p := filepath.Join(d1, fmt.Sprintf("f%d.ifs", i))
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
		c.AddRecent(p)
	}
	c.AddRecent(files[3])
	if runtime.GOOS == "windows" {
		c.AddRecent(strings.ToUpper(files[5]))
	} else {
		c.AddRecent(files[5])
	}
	r := c.RecentFiles()
	if len(r) != maxRecent || !samePath(r[0], files[5]) || !samePath(r[1], files[3]) || !samePath(r[2], files[9]) {
		t.Errorf("недавние: %v", r)
	}
	for i := range r {
		for j := i + 1; j < len(r); j++ {
			if samePath(r[i], r[j]) {
				t.Errorf("дубль %s", r[i])
			}
		}
	}
	os.Remove(files[9])
	if len(c.RecentFiles()) != maxRecent-1 {
		t.Error("удалённый файл в списке")
	}
	if err := SaveConfig(cfgPath, c); err != nil {
		t.Fatal(err)
	}
	back, err := LoadConfig(cfgPath)
	if err != nil || back.LastImageDir != d1 || back.LastExtractDir != d2 || len(back.Recent) != maxRecent {
		t.Errorf("круг через файл: %+v %v", back, err)
	}
	// приложение пишет в свой config.json
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.cfgPath, a.cfg = cfgPath, back
	img := filepath.Join(d2, "demo.efs")
	if err := os.WriteFile(img, DemoEFS(), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openPath(img)
	eng.CloseModal(nil)
	got, _ := LoadConfig(cfgPath)
	if !samePath(got.Recent[0], img) || !samePath(got.LastImageDir, d2) {
		t.Errorf("после открытия: %+v", got)
	}
}
func TestEFSShots(t *testing.T) {
	dir := t.TempDir()
	frames, err := RunShots(dir, "", 0, FormatEFS, ThemeDark, LangEN, image.Point{}, quiet)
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
