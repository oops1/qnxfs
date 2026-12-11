package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

func demoImage(t *testing.T) *qnxifs.Image {
	t.Helper()
	img, err := qnxifs.Parse(DemoImage())
	if err != nil {
		t.Fatalf("parse demo: %v", err)
	}
	return img
}

func TestDemoImageParses(t *testing.T) {
	img := demoImage(t)
	if img.Startup == nil {
		t.Fatal("нет startup-заголовка")
	}
	if len(img.Entries) != len(DemoEntries()) {
		t.Fatalf("записей %d, ждали %d", len(img.Entries), len(DemoEntries()))
	}
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Errorf("КС образа: %+v %v", c, ok)
	}
	if c, ok := img.StartupChecksum(); !ok || !c.Valid() {
		t.Errorf("КС startup: %+v %v", c, ok)
	}
	bare, err := qnxifs.Parse(BuildImagefs(DemoEntries(), "/", 0, 0, 0))
	if err != nil || bare.Startup != nil {
		t.Fatalf("голый imagefs: %v", err)
	}
}

func TestBuildTree(t *testing.T) {
	img := demoImage(t)
	root := BuildTree(img.Entries)
	if root.Entry == nil || root.Path != "" {
		t.Fatal("корень без записи")
	}
	boot := root.Find("/proc/boot/")
	if boot == nil || !boot.IsDir() || boot.Synthetic() {
		t.Fatalf("proc/boot: %+v", boot)
	}
	doc := root.Find("usr/share/doc")
	if doc == nil || !doc.Synthetic() || root.Find("usr").Synthetic() == false {
		t.Fatal("недостающие каталоги не достроены")
	}
	if f := doc.Find("boot.log"); f == nil || f.Entry.Kind != qnxifs.KindFile {
		t.Fatal("boot.log не найден")
	}
	// каталоги первыми, затем по имени
	var names []string
	for _, c := range root.Children {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, ","); got != "bin,dev,etc,proc,tmp,usr" {
		t.Errorf("порядок корня: %s", got)
	}
	if boot.Children[0].Name != ".script" || !strings.HasPrefix(boot.Children[len(boot.Children)-1].Name, "procnto") {
		t.Errorf("порядок файлов: %v", boot.Children[0].Name)
	}
	if n := root.Find("proc").CountDescendants(); n != 8 {
		t.Errorf("потомков proc: %d", n)
	}
	if root.Find("nope") != nil || root.NearestExisting("proc/boot/zzz/q") != boot {
		t.Error("поиск несуществующего")
	}
}

func TestFormat(t *testing.T) {
	cases := map[uint32]string{
		0o100755: "0755 -rwxr-xr-x",
		0o040755: "0755 drwxr-xr-x",
		0o120777: "0777 lrwxrwxrwx",
		0o041777: "1777 drwxrwxrwt",
		0o104755: "4755 -rwsr-xr-x",
		0o020600: "0600 crw-------",
		0o102644: "2644 -rw-r-Sr--",
	}
	for m, want := range cases {
		if got := FormatMode(m); got != want {
			t.Errorf("FormatMode(%o) = %q, ждали %q", m, got, want)
		}
	}
	if got := FormatSize(1234567); got != "1\u00a0234\u00a0567" {
		t.Errorf("FormatSize = %q", got)
	}
	if FormatSize(12) != "12" || HumanSize(1536) != "1,5 КиБ" || HumanSize(10) != "10 Б" {
		t.Error("размеры")
	}
	if got := FormatTime(0, time.UTC); got != "—" {
		t.Error(got)
	}
	if got := FormatTime(1714557600, time.UTC); got != "2024-05-01 10:00:00" {
		t.Errorf("FormatTime = %q", got)
	}
	if KindName(qnxifs.KindSymlink) != "Ссылка" {
		t.Error("KindName")
	}
}

func TestPreview(t *testing.T) {
	body, isText, note := Preview([]byte("привет\nмир\r\n"))
	if !isText || body != "привет\nмир\n" || note != "" {
		t.Errorf("текст: %q %v %q", body, isText, note)
	}
	bin := make([]byte, HexPreviewLimit+100)
	bin[1] = 0xff
	body, isText, note = Preview(bin)
	if isText || note == "" {
		t.Fatal("двоичный файл распознан как текст или без пометки")
	}
	if lines := strings.Count(body, "\n"); lines != HexPreviewLimit/16 {
		t.Errorf("строк дампа %d", lines)
	}
	dump := HexDump([]byte("ABCDEFGHIJKLMNOPQ"), 0x10)
	want := "00000010  41 42 43 44 45 46 47 48  49 4a 4b 4c 4d 4e 4f 50  |ABCDEFGHIJKLMNOP|\n" +
		"00000020  51                                                |Q|\n"
	if dump != want {
		t.Errorf("дамп:\n%s\nждали:\n%s", dump, want)
	}
	if _, isText, _ := Preview([]byte{0xc3, 0x28}); isText {
		t.Error("невалидный UTF-8 принят за текст")
	}
	big := []byte(strings.Repeat("я", TextPreviewLimit)) // 2 байта на руну
	body, isText, note = Preview(big)
	if !isText || note == "" || len(body) > TextPreviewLimit {
		t.Errorf("большой текст: %v %q %d", isText, note, len(body))
	}
}

func TestSanitizePath(t *testing.T) {
	ok := map[string]string{
		"proc/boot/x":    filepath.Join("proc", "boot", "x"),
		"a//./b":         filepath.Join("a", "b"),
		`we<ird>:n|a?m*`: "we_ird__n_a_m_",
		"dev/con":        filepath.Join("dev", "_con"),
		"etc/nul.txt":    filepath.Join("etc", "_nul.txt"),
		"trail. ":        "trail",
		`back\slash`:     "back_slash",
		"":               "",
	}
	for in, want := range ok {
		got, err := SanitizePath(in)
		if err != nil || got != want {
			t.Errorf("SanitizePath(%q) = %q, %v; ждали %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"../x", "a/../../b", "/etc/passwd", `\x`, "C:/win", "c:x"} {
		if _, err := SanitizePath(bad); !errors.Is(err, ErrUnsafePath) {
			t.Errorf("SanitizePath(%q) пропустил: %v", bad, err)
		}
	}
}

func TestExtractAll(t *testing.T) {
	img := demoImage(t)
	entries := append([]qnxifs.Entry(nil), img.Entries...)
	entries = append(entries, qnxifs.Entry{Path: "../evil", Kind: qnxifs.KindFile})
	dest := t.TempDir()
	read := func(e *qnxifs.Entry) ([]byte, error) {
		if b, ok := img.FileBytes(e); ok {
			return b, nil
		}
		return nil, qnxifs.ErrNotFile
	}
	st, err := ExtractAll(entries, read, dest)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 11 || st.Skipped != 4 || st.Rejected != 1 || st.Failed != 0 {
		t.Errorf("итог: %+v", st)
	}
	got, err := os.ReadFile(filepath.Join(dest, "etc", "motd"))
	if err != nil || !strings.Contains(string(got), "UTF-8") {
		t.Errorf("etc/motd: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "tmp")); err != nil {
		t.Error("пустой каталог не создан")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil")); err == nil {
		t.Error("выход за каталог назначения")
	}
}

func TestSaveImage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.ifs")
	if err := os.WriteFile(p, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	made, err := SaveImage(p, []byte("v2"), true)
	if err != nil || !made {
		t.Fatalf("первое сохранение: %v %v", made, err)
	}
	made, err = SaveImage(p, []byte("v3"), true)
	if err != nil || made {
		t.Fatalf("второе сохранение: %v %v", made, err)
	}
	if b, _ := os.ReadFile(BackupPath(p)); string(b) != "v1" {
		t.Errorf(".bak = %q", b)
	}
	if b, _ := os.ReadFile(p); string(b) != "v3" {
		t.Errorf("файл = %q", b)
	}
	q := filepath.Join(dir, "new.ifs")
	if made, err := SaveImage(q, []byte("n"), true); err != nil || made {
		t.Errorf("новый файл: %v %v", made, err)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("остался временный файл %s", e.Name())
		}
	}
}

func TestDocument(t *testing.T) {
	doc, err := OpenDocument("", "demo", DemoImage(), 0)
	if err != nil {
		t.Fatal(err)
	}
	n := doc.Tree.Find("etc/hosts")
	b, err := doc.ReadFile(n)
	if err != nil || !strings.Contains(string(b), "localhost") {
		t.Fatalf("ReadFile: %v", err)
	}
	if !doc.IsBootFile(doc.Tree.Find("proc/boot/procnto-smp-instr").Entry) || doc.IsBootFile(n.Entry) {
		t.Error("IsBootFile")
	}
	if doc.ReadOnly != nil {
		t.Skipf("редактор недоступен: %v", doc.ReadOnly)
	}
	if _, err := doc.Replace(n, []byte("10.0.0.1 x\n")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if !doc.Dirty() {
		t.Error("после замены не помечен изменённым")
	}
	if cnt, err := doc.DeleteTree(doc.Tree.Find("usr")); err != nil || cnt == 0 {
		t.Fatalf("DeleteTree синтетического: %d %v", cnt, err)
	}
	data, err := doc.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	again, err := OpenDocument("", "x", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if again.Tree.Find("usr/share/doc/boot.log") != nil {
		t.Error("usr не удалён")
	}
	if b, _ := again.ReadFile(again.Tree.Find("etc/hosts")); string(b) != "10.0.0.1 x\n" {
		t.Errorf("замена не сохранилась: %q", b)
	}
}
