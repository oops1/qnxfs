package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

var addTime = time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)

// localTree — каталог pack с файлами и подкаталогом.
func localTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "pack")
	files := map[string]string{
		"a.txt":         "первый\n",
		"b.conf":        strings.Repeat("ключ=значение\n", 30),
		"sub/c.sh":      "#!/bin/sh\necho hi\n",
		"sub/deep/d.md": "# d\n",
	}
	for p, s := range files {
		fp := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(fp, addTime, addTime); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func demoVariants() map[string][]byte {
	return map[string][]byte{"ecc": DemoEFS(), "noecc": DemoEFSNoECC()}
}

func TestEFSAddDocument(t *testing.T) {
	for name, img := range demoVariants() {
		t.Run(name, func(t *testing.T) {
			d, err := OpenDocument("", "x.efs", img, 0)
			if err != nil || !d.Editable() {
				t.Fatalf("%v %v", err, d.eedErr)
			}
			hasECC := d.efs.HasECC
			res, err := d.AddEFS("etc", []AddItem{{Rel: "new", Kind: efs.KindDir}}, AddOptions{}, nil)
			if err != nil || res.Dirs != 1 || d.Tree.Find("etc/new") == nil || !d.Dirty() {
				t.Fatalf("папка: %+v %v", res, err)
			}
			res, err = d.AddEFS("etc/new", []AddItem{
				{Rel: "a.txt", Kind: efs.KindFile, Data: []byte("привет\n")},
				{Rel: "link", Kind: efs.KindSymlink, Target: "a.txt"},
			}, AddOptions{}, nil)
			if err != nil || res.Files != 1 || res.Links != 1 || res.First != "etc/new/a.txt" {
				t.Fatalf("файл и ссылка: %+v %v", res, err)
			}
			if b, _ := d.ReadFile(d.Tree.Find("etc/new/a.txt")); string(b) != "привет\n" {
				t.Errorf("a.txt: %q", b)
			}
			if l := d.Tree.Find("etc/new/link"); l == nil || l.Entry.Kind != qnxifs.KindSymlink || l.Entry.Target != "a.txt" {
				t.Error("ссылка")
			}
			items, skipped, err := CollectLocal([]string{localTree(t)})
			if err != nil || skipped != 0 || len(items) != 7 {
				t.Fatalf("локальное дерево: %d %d %v", len(items), skipped, err)
			}
			free := d.efsFree
			res, err = d.AddEFS("", items, AddOptions{}, nil)
			if err != nil || res.Files != 4 || res.Dirs != 3 || res.FreeBefore != free || res.FreeAfter >= free {
				t.Fatalf("дерево: %+v %v", res, err)
			}
			x := d.EFSEntry(d.Tree.Find("pack/sub/c.sh").Entry)
			if x == nil || x.Mtime != uint32(addTime.Unix()) || x.Mode&0o777 == 0 {
				t.Errorf("атрибуты: %+v", x)
			}
			if b, _ := d.ReadFile(d.Tree.Find("pack/sub/deep/d.md")); string(b) != "# d\n" {
				t.Error("d.md")
			}
			if d.efsCheck != nil || d.efs.HasECC != hasECC || d.efsBadECC != 0 {
				t.Errorf("проверка %v, ECC %v→%v", d.efsCheck, hasECC, d.efs.HasECC)
			}
			// удаление дерева и уплотнение
			if _, err := d.DeleteTree(d.Tree.Find("pack")); err != nil || d.efsReclaim <= 0 {
				t.Fatalf("удаление: %v, можно вернуть %d", err, d.efsReclaim)
			}
			rec, free := d.efsReclaim, d.efsFree
			if _, err := d.CompactEFS(); err != nil || d.efsFree != free+rec || d.efsCheck != nil {
				t.Errorf("уплотнение: %v, свободно %d → %d", err, free, d.efsFree)
			}
		})
	}
}

func TestEFSAddNamesAndExists(t *testing.T) {
	bad := BadNames([]AddItem{{Rel: "ok"}, {Rel: "a/.."}, {Rel: "x\x00y"}, {Rel: strings.Repeat("я", 128)}, {Rel: ""}})
	if len(bad) != 4 {
		t.Errorf("плохие имена: %q", bad)
	}
	for _, s := range []string{"", ".", "..", "a/b", "a\x00", strings.Repeat("z", 255)} {
		if nameError(s) == "" {
			t.Errorf("%q принято", s)
		}
	}
	if nameError(strings.Repeat("z", 254)) != "" {
		t.Error("254 байта отвергнуты")
	}
	d := openDemoEFS(t)
	snap := d.eed.Bytes()
	if _, err := d.AddEFS("etc", []AddItem{{Rel: "a", Kind: efs.KindFile, Data: []byte("1")}, {Rel: "..", Kind: efs.KindDir}}, AddOptions{}, nil); !errors.Is(err, efs.ErrBadName) {
		t.Errorf("..: %v", err)
	}
	if !bytes.Equal(d.eed.Bytes(), snap) || d.Dirty() || d.Tree.Find("etc/a") != nil {
		t.Error("откат после ErrBadName")
	}
	items := []AddItem{{Rel: "hosts", Kind: efs.KindFile, Data: []byte("10.0.0.1 x\n")}, {Rel: "fresh", Kind: efs.KindFile, Data: []byte("f")}}
	files, clash := d.AddConflicts("etc", items)
	if len(files) != 1 || files[0] != "etc/hosts" || len(clash) != 0 {
		t.Fatalf("конфликты: %v %v", files, clash)
	}
	if _, clash := d.AddConflicts("", []AddItem{{Rel: "etc", Kind: efs.KindFile}}); len(clash) != 1 {
		t.Error("файл поверх каталога")
	}
	var ae *AddError
	if _, err := d.AddEFS("etc", items, AddOptions{}, nil); !errors.Is(err, efs.ErrExists) || !errors.As(err, &ae) || ae.Item != "etc/hosts" || !bytes.Equal(d.eed.Bytes(), snap) {
		t.Errorf("существует: %v", err)
	}
	old, _ := d.ReadFile(d.Tree.Find("etc/hosts"))
	res, err := d.AddEFS("etc", items, AddOptions{Skip: true}, nil)
	if b, _ := d.ReadFile(d.Tree.Find("etc/hosts")); err != nil || res.Skipped != 1 || res.Files != 1 || !bytes.Equal(b, old) {
		t.Errorf("пропуск: %+v %v", res, err)
	}
	res, err = d.AddEFS("etc", items[:1], AddOptions{Replace: true}, nil)
	if b, _ := d.ReadFile(d.Tree.Find("etc/hosts")); err != nil || res.Replaced != 1 || string(b) != "10.0.0.1 x\n" {
		t.Errorf("замена: %+v %v", res, err)
	}
}

func TestEFSAddRollbackNoSpace(t *testing.T) {
	d := openDemoEFS(t)
	snap := d.eed.Bytes()
	big := demoBinary(d.efsFree+d.efsReclaim+100, 8)
	items := []AddItem{
		{Rel: "x", Kind: efs.KindDir},
		{Rel: "x/a", Kind: efs.KindFile, Data: []byte("a")},
		{Rel: "x/big", Kind: efs.KindFile, Data: big},
	}
	_, err := d.AddEFS("", items, AddOptions{}, nil)
	var ae *AddError
	if !errors.Is(err, efs.ErrNoSpace) || !errors.As(err, &ae) || ae.Item != "x/big" {
		t.Fatalf("ждали ErrNoSpace на x/big: %v", err)
	}
	if !bytes.Equal(d.eed.Bytes(), snap) || d.Dirty() || d.Tree.Find("x") != nil || d.efsCheck != nil {
		t.Error("документ изменён после отката")
	}
	if !strings.Contains(addErrText(err), "/x/big") {
		t.Errorf("текст: %q", addErrText(err))
	}
}

func TestEFSAddAppSaveReopen(t *testing.T) {
	a, eng, src := newEFSApp(t)
	a.efsWarned = true
	a.showDir(a.doc.Tree.Find("etc"), "")
	tree := localTree(t)
	a.addLocal(a.addTarget(), []string{tree})
	eng.CloseModal(nil) // отмена подтверждения
	if a.doc.Dirty() {
		t.Fatal("добавлено без подтверждения")
	}
	items, _, _ := CollectLocal([]string{tree})
	a.addItems(a.addTarget(), items, AddOptions{}, 0)
	if !strings.HasPrefix(a.msgLbl.Text(), strings.SplitN(T("msg.added"), ":", 2)[0]) || a.doc.Tree.Find("etc/pack/sub/c.sh") == nil {
		t.Fatalf("сообщение: %q", a.msgLbl.Text())
	}
	if r := a.selectedRow(); r == nil || r.node.Path != "etc/pack" {
		t.Errorf("выделение: %+v", r)
	}
	if !strings.Contains(a.infoLbl.Text(), Tf("st.efsFree", HumanSize(a.doc.efsFree))) {
		t.Errorf("строка состояния: %q", a.infoLbl.Text())
	}
	// повтор: существующие → диалог, документ не меняется
	before := a.doc.eed.Bytes()
	a.addLocal(a.addTarget(), []string{tree})
	eng.CloseModal(nil)
	if !bytes.Equal(a.doc.eed.Bytes(), before) {
		t.Error("изменено при отмене")
	}
	// новая папка через команду
	a.addItems(a.addTarget(), []AddItem{{Rel: "made", Kind: efs.KindDir}}, AddOptions{}, 0)
	a.save(a.doc.Path, nil)
	data, _ := os.ReadFile(src)
	re, err := OpenDocument(src, "r", data, 0)
	if err != nil || re.efsCheck != nil || !re.Editable() {
		t.Fatalf("повторное открытие: %v %v", err, re.efsCheck)
	}
	for _, it := range items {
		n := re.Tree.Find("etc/" + it.Rel)
		if n == nil {
			t.Errorf("нет %s", it.Rel)
			continue
		}
		if it.Kind == efs.KindFile {
			if b, _ := re.ReadFile(n); !bytes.Equal(b, it.Data) {
				t.Errorf("%s: содержимое", it.Rel)
			}
		}
	}
	if re.Tree.Find("etc/made") == nil {
		t.Error("нет etc/made")
	}
}

func TestAddDisabled(t *testing.T) {
	SetLang(LangRU)
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	if err := a.OpenDemo(); err != nil {
		t.Fatal(err)
	}
	if a.allowed("add") || a.addWhyNot() != T("add.onlyEFS") {
		t.Error("IFS: добавление доступно")
	}
	a.cmdNewFolder()
	eng.CloseModal(nil)
	if a.msgLbl.Text() != Tf("add.off", T("add.onlyEFS")) {
		t.Errorf("IFS: %q", a.msgLbl.Text())
	}
	for _, it := range a.tbItems {
		if it.icon == "add" && it.btn.IsEnabled() {
			t.Error("кнопка «Добавить» доступна для IFS")
		}
	}
	data := DemoEFS()
	data[1<<efsPow2-efs.HeadSize+12] ^= 0xff
	d, err := OpenDocument("", "bad.efs", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.setDoc(d, "", "")
	if a.allowed("add") || a.addWhyNot() != T("efs.compactRO") {
		t.Error("EFS только для чтения: добавление доступно")
	}
	if _, err := d.AddEFS("", []AddItem{{Rel: "x", Kind: efs.KindDir}}, AddOptions{}, nil); err == nil {
		t.Error("добавлено в образ только для чтения")
	}
}
