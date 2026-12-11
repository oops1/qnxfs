package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

func TestTextsComplete(t *testing.T) {
	for k, v := range texts {
		if strings.TrimSpace(v[LangRU]) == "" || strings.TrimSpace(v[LangEN]) == "" {
			t.Errorf("пустой перевод: %q", k)
		}
		if strings.Count(v[LangRU], "%") != strings.Count(v[LangEN], "%") {
			t.Errorf("разное число подстановок: %q", k)
		}
	}
	// каждый ключ из T/Tf/Errf в исходниках есть в таблице
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	used := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || id.Name != "T" && id.Name != "Tf" && id.Name != "Errf" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				key, _ := strconv.Unquote(lit.Value)
				used++
				if _, ok := texts[key]; !ok {
					t.Errorf("%s: нет ключа %q", fset.Position(lit.Pos()), key)
				}
			}
			return true
		})
	}
	if used < 100 {
		t.Errorf("найдено ключей: %d", used)
	}
}

func TestLangSwitch(t *testing.T) {
	defer SetLang(LangRU)
	SetLang(LangEN)
	if HumanSize(1536) != "1.5 KiB" || KindName(qnxifs.KindDir) != "Folder" {
		t.Errorf("en: %q %q", HumanSize(1536), KindName(qnxifs.KindDir))
	}
	SetLang(LangRU)
	if HumanSize(1536) != "1,5 КиБ" || T("no.such.key") != "no.such.key" {
		t.Error("ru")
	}
	for in, want := range map[string]Lang{"ru": LangRU, "ru-RU": LangRU, "en_US": LangEN, "EN": LangEN} {
		if l, ok := ParseLang(in); !ok || l != want {
			t.Errorf("ParseLang(%q)", in)
		}
	}
	if LangFromSystem([]string{"ru-RU", "en-US"}) != LangRU || LangFromSystem([]string{"de-DE", "ru-RU"}) != LangEN || LangFromSystem(nil) != LangEN {
		t.Error("LangFromSystem")
	}
}

func TestClassify(t *testing.T) {
	elf := func(typ byte) []byte {
		b := make([]byte, 64)
		copy(b, "\x7fELF\x01\x01\x01")
		b[16], b[18] = typ, 40
		return b
	}
	file := func(name string, mode uint32) *Node {
		return &Node{Name: name, Entry: &qnxifs.Entry{Kind: qnxifs.KindFile, Mode: 0o100000 | mode}}
	}
	cases := []struct {
		n    *Node
		head []byte
		boot bool
		want string
	}{
		{&Node{Name: "dir"}, nil, false, IconFolder},
		{&Node{Name: "l", Entry: &qnxifs.Entry{Kind: qnxifs.KindSymlink}}, nil, false, IconLink},
		{&Node{Name: "con", Entry: &qnxifs.Entry{Kind: qnxifs.KindChar}}, nil, false, IconDevice},
		{file("procnto", 0o755), elf(2), true, IconBoot},
		{file("libc.so.3", 0o777), elf(3), false, IconLib},
		{file("plugin", 0o644), elf(3), false, IconLib},
		{file("ksh", 0o777), elf(2), false, IconExec},
		{file("run", 0o777), []byte("#!/bin/sh\necho\n"), false, IconScript},
		{file(".script", 0o644), []byte{0x31, 0x00, 0x05}, false, IconScript},
		{file("hosts", 0o777), []byte("127.0.0.1 localhost\n"), false, IconText},
		{file("blob", 0o777), []byte{0, 1, 2, 3}, false, IconExec},
		{file("blob", 0o644), []byte{0, 1, 2, 3}, false, IconFile},
		{file("пусто.txt", 0o644), nil, false, IconText},
	}
	for _, c := range cases {
		if got := Classify(c.n, c.head, c.boot).Icon; got != c.want {
			t.Errorf("%s: %s, ожидалось %s", c.n.Name, got, c.want)
		}
	}
	defer SetLang(LangRU)
	SetLang(LangEN)
	if s := DescribeContent(elf(2)); s != "ELF 32-bit, little-endian, ARM, executable" {
		t.Errorf("ELF: %q", s)
	}
	if s := DescribeContent([]byte("#!/bin/ksh -x\nls\n")); s != "script: /bin/ksh -x" {
		t.Errorf("script: %q", s)
	}
	for _, name := range IconNames() {
		img := Icon(name, 16, widget.CurrentTheme().LabelText)
		if img.Bounds().Dx() != 16 || opaque(img) < 20 {
			t.Errorf("значок %s пуст", name)
		}
	}
	if len(IconNames()) < 20 {
		t.Errorf("значков: %d", len(IconNames()))
	}
}

func opaque(img image.Image) int {
	n := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0x8000 {
				n++
			}
		}
	}
	return n
}

func TestConfigRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	if c, err := LoadConfig(p); err != nil || !reflect.DeepEqual(c, Config{}) {
		t.Fatalf("нет файла: %+v %v", c, err)
	}
	want := Config{Theme: "dark", Lang: "en", Width: 1300, Height: 800, LastImageDir: "x", Recent: []string{"a", "b"}}
	if err := SaveConfig(p, want); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadConfig(p); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	if err := os.WriteFile(p, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err == nil {
		t.Error("битый JSON принят")
	}
	if m, ok := ParseTheme("dark"); !ok || m != ThemeDark {
		t.Error("ParseTheme")
	}
	if _, ok := ParseTheme("pink"); ok {
		t.Error("ParseTheme принял мусор")
	}
}

func TestLogFileRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x", "app.log")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, logLimit+1), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := OpenLogFile(p)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("x")
	f.Close()
	if st, _ := os.Stat(p); st.Size() != 1 {
		t.Errorf("журнал не начат заново: %d", st.Size())
	}
	if _, err := os.Stat(p + ".old"); err != nil {
		t.Error("нет .old")
	}
}

func TestThemeAndLanguageSwitch(t *testing.T) {
	defer SetLang(LangRU)
	SetLang(LangRU)
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	a.cfgPath = filepath.Join(t.TempDir(), "config.json")
	eng.SetRoot(a.root)
	a.SetThemeMode(ThemeLight, false)
	if err := a.OpenDemo(); err != nil {
		t.Fatal(err)
	}
	light := eng.RenderOnce()
	pl := light.At(winW/2, winH/2)

	a.SetThemeMode(ThemeDark, true)
	dark := eng.RenderOnce()
	if pl == dark.At(winW/2, winH/2) || !a.Dark() {
		t.Error("тёмная тема не изменила картинку")
	}
	if r, g, b, _ := dark.At(winW/2, winH/2).RGBA(); r+g+b > 3*0x8000 {
		t.Error("фон в тёмной теме светлый")
	}
	a.SetLanguage(LangEN, true)
	eng.RenderOnce()
	if a.cols[0].col.Header() != "Name" || a.tbItems[0].btn.Text != "Open" || !strings.Contains(a.infoLbl.Text(), "entries") {
		t.Errorf("перевод: %q %q", a.cols[0].col.Header(), a.tbItems[0].btn.Text)
	}
	if items := a.menu.Items(); len(items) != 6 || items[0].Text != "File" {
		t.Errorf("меню: %+v", items)
	}
	if b := a.menu.Bounds(); b.Dy() != 28 {
		t.Errorf("высота меню %d", b.Dy())
	}
	a.sysDark = false
	a.SetThemeMode(ThemeSystem, false)
	if a.Dark() {
		t.Error("системная светлая")
	}
	a.SetSystemDark(true)
	if !a.Dark() {
		t.Error("смена системной темы не применена")
	}
	cfg, err := LoadConfig(a.cfgPath)
	if err != nil || cfg.Theme != "dark" || cfg.Lang != "en" {
		t.Errorf("конфиг: %+v %v", cfg, err)
	}
	a.SetLanguage(LangRU, false)
	if a.cols[0].col.Header() != "Имя" {
		t.Error("обратно на русский")
	}
	// подписи «нет записи» в дереве больше нет
	for _, it := range a.treeItems {
		if it.Detail != "" || it.Icon == nil {
			t.Errorf("узел %q: detail %q, значок %v", it.Header, it.Detail, it.Icon != nil)
		}
	}
}
