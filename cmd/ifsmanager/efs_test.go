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
	if !d.IsEFS() || !d.Editable() || !errors.Is(d.ReadOnly, ErrEFSReadOnly) {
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
	if a.imgShown || !strings.Contains(a.infoLbl.Text(), "EFS") || !strings.Contains(a.infoLbl.Text(), T("st.sameSize")) {
		t.Errorf("строка состояния: %q", a.infoLbl.Text())
	}
	if a.cols[6].col.Header() != "Экстенты" || a.cols[7].col.Header() != "Первый" {
		t.Errorf("заголовки: %q %q", a.cols[6].col.Header(), a.cols[7].col.Header())
	}
	for _, it := range a.tbItems {
		want := !it.edit || it.icon == "replace"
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
	for cmd, want := range map[string]string{"delete": "msg.efsRO", "save": "msg.noChanges", "saveas": "msg.noChanges"} {
		a.setMsg("")
		map[string]func(){"delete": a.cmdDelete, "save": a.cmdSave, "saveas": a.cmdSaveAs}[cmd]()
		eng.CloseModal(nil)
		if !strings.HasPrefix(T(want), a.msgLbl.Text()) || a.msgLbl.Text() == "" {
			t.Errorf("%s не отклонён: %q", cmd, a.msgLbl.Text())
		}
	}
	// сжатый файл: отказ до библиотеки
	a.efsWarned = true
	a.replaceWith(n, []byte(DemoEFSText()), "same.txt")
	eng.CloseModal(nil)
	if a.doc.Dirty() || a.msgLbl.Text() != T("efs.compressed") {
		t.Errorf("сжатый заменён: %q", a.msgLbl.Text())
	}
	if _, err := a.doc.ReplaceSameSize(n, []byte(DemoEFSText())); err == nil {
		t.Error("библиотека заменила сжатый файл")
	}
	if err := a.doc.Delete(n); !errors.Is(err, ErrEFSReadOnly) {
		t.Errorf("Delete: %v", err)
	}
	if a.doc.Dirty() {
		t.Error("EFS изменён")
	}
	b, _ := os.ReadFile(src)
	if !bytes.Equal(b, DemoEFS()) {
		t.Error("файл на диске изменён")
	}
}

func TestEFSSizeMismatch(t *testing.T) {
	a, eng, _ := newEFSApp(t)
	a.efsWarned = true
	motd := a.doc.Tree.Find("etc/motd")
	tool := a.doc.Tree.Find("bin/tool")
	cases := []struct {
		n    *Node
		data []byte
	}{
		{motd, []byte("коротко\n")},
		{motd, bytes.Repeat([]byte("x"), motd.Entry.Size+1)},
		{tool, demoBinary(tool.Entry.Size-10, 3)},
	}
	for i, c := range cases {
		a.setMsg("")
		a.replaceWith(c.n, c.data, "x")
		eng.CloseModal(nil)
		if a.doc.Dirty() || a.msgLbl.Text() != T("efs.sizeTitle") {
			t.Errorf("случай %d: dirty=%v msg=%q", i, a.doc.Dirty(), a.msgLbl.Text())
		}
	}
	b, _ := a.doc.ReadFile(motd)
	if !strings.HasPrefix(string(b), "Демо-образ") {
		t.Error("содержимое motd изменилось")
	}
}

func TestPadWithSpaces(t *testing.T) {
	orig := []byte("строка один\nстрока два\n")
	got, ok := PadWithSpaces(orig, []byte("новое\n"), len(orig))
	if !ok || len(got) != len(orig) || !strings.HasPrefix(string(got), "новое ") || got[len(got)-1] != '\n' {
		t.Errorf("с переводом строки: %q %v", got, ok)
	}
	if strings.Count(string(got), "\n") != 1 {
		t.Errorf("лишний перевод строки: %q", got)
	}
	noNL := []byte("abc def")
	got, ok = PadWithSpaces(noNL, []byte("ab"), len(noNL))
	if !ok || string(got) != "ab     " {
		t.Errorf("без перевода строки: %q", got)
	}
	got, ok = PadWithSpaces(orig, []byte("без перевода"), len(orig))
	if !ok || len(got) != len(orig) || got[len(got)-1] != '\n' {
		t.Errorf("добавление перевода строки: %q", got)
	}
	if _, ok := PadWithSpaces(orig, bytes.Repeat([]byte("y"), len(orig)+1), len(orig)); ok {
		t.Error("длинный файл дополнен")
	}
	if _, ok := PadWithSpaces(orig, orig, len(orig)); ok {
		t.Error("равный размер дополнен")
	}
	bin := demoBinary(100, 1)
	if _, ok := PadWithSpaces(bin, []byte("ab"), len(bin)); ok {
		t.Error("двоичный файл дополнен")
	}
}

func TestEFSReplaceSaveReopen(t *testing.T) {
	a, eng, src := newEFSApp(t)
	orig := openDemoEFS(t)
	n := a.doc.Tree.Find("etc/motd")
	a.showDir(n.Parent, n.Path)
	old, _ := a.doc.ReadFile(n)
	repl, ok := PadWithSpaces(old, []byte("Новый текст\n"), len(old))
	if !ok {
		t.Fatal("PadWithSpaces")
	}
	// первая замена ждёт подтверждения
	a.replaceWith(n, repl, "new.txt")
	eng.CloseModal(nil)
	if a.doc.Dirty() {
		t.Fatal("замена без подтверждения")
	}
	a.efsWarned = true
	a.replaceWith(n, repl, "new.txt")
	eng.CloseModal(nil)
	if !a.doc.Dirty() {
		t.Fatalf("замена не прошла: %q", a.msgLbl.Text())
	}
	if !strings.HasSuffix(a.root.Title, "*") || !strings.Contains(a.infoLbl.Text(), T("st.modified")) || !strings.Contains(a.msgLbl.Text(), "заменён") {
		t.Errorf("после замены: %q | %q | %q", a.root.Title, a.infoLbl.Text(), a.msgLbl.Text())
	}
	if !a.allowed("save") {
		t.Error("сохранение недоступно после замены")
	}
	if got, _ := a.doc.ReadFile(a.doc.Tree.Find("etc/motd")); !bytes.Equal(got, repl) {
		t.Error("в документе старое содержимое")
	}
	a.save(a.doc.Path, nil)
	if a.doc.Dirty() || strings.HasSuffix(a.root.Title, "*") || !a.isEFS() {
		t.Fatalf("после сохранения: %q", a.root.Title)
	}
	bak, err := os.ReadFile(BackupPath(src))
	if err != nil || !bytes.Equal(bak, DemoEFS()) {
		t.Fatalf("резервная копия: %v", err)
	}
	data, _ := os.ReadFile(src)
	if len(data) != len(DemoEFS()) {
		t.Errorf("размер образа %d", len(data))
	}
	re, err := OpenDocument(src, "r", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range orig.Entries() {
		e := &orig.Entries()[i]
		if e.Kind != qnxifs.KindFile {
			continue
		}
		got, err := re.ReadFile(re.Tree.Find(e.Path))
		want, _ := orig.ReadEntry(e)
		if e.Path == "etc/motd" {
			want = repl
		}
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v", e.Path, err)
		}
	}
	// вторая правка: .bak не перезаписывается
	hosts := a.doc.Tree.Find("etc/hosts")
	h, _ := a.doc.ReadFile(hosts)
	a.replaceWith(hosts, bytes.ToUpper(h), "upper")
	eng.CloseModal(nil)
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
