package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// snapshot — содержимое всех файлов документа.
func snapshot(t *testing.T, d *Document) map[string][]byte {
	t.Helper()
	m := map[string][]byte{}
	for i := range d.Entries() {
		e := &d.Entries()[i]
		if e.Kind != qnxifs.KindFile {
			continue
		}
		b, err := d.ReadEntry(e)
		if err != nil {
			t.Fatalf("%s: %v", e.Path, err)
		}
		m[e.Path] = b
	}
	return m
}

func sameFiles(t *testing.T, want map[string][]byte, d *Document, skip ...string) {
	t.Helper()
	got := snapshot(t, d)
	for p, b := range want {
		if skipped(p, skip) {
			continue
		}
		if !bytes.Equal(got[p], b) {
			t.Errorf("%s изменён", p)
		}
	}
}

func skipped(p string, skip []string) bool {
	for _, s := range skip {
		if p == s {
			return true
		}
	}
	return false
}

func TestEFSCompact(t *testing.T) {
	a, eng, src := newEFSApp(t)
	d := a.doc
	if d.efsReclaim != 0 || a.compactWhyNot() != T("efs.compactNothing") {
		t.Fatalf("свежий образ: можно вернуть %d", d.efsReclaim)
	}
	a.cmdCompact()
	eng.CloseModal(nil)
	if d.Dirty() || a.msgLbl.Text() != Tf("efs.compactOff", T("efs.compactNothing")) {
		t.Errorf("уплотнение без нужды: %q", a.msgLbl.Text())
	}
	if info, err := d.CompactEFS(); err != nil || len(info.Units) != 0 || d.Dirty() {
		t.Errorf("пустое уплотнение: %+v %v", info, err)
	}
	a.efsWarned = true
	a.doDelete(d.Tree.Find("bin/tool"), false)
	a.doDelete(d.Tree.Find("lib/libdemo.so.1"), false)
	rec, free := a.doc.efsReclaim, a.doc.efsFree
	if rec <= 0 || !strings.Contains(a.infoLbl.Text(), Tf("st.efsReclaim", HumanSize(rec))) {
		t.Fatalf("после удаления: можно вернуть %d; %q", rec, a.infoLbl.Text())
	}
	if a.compactWhyNot() != "" {
		t.Fatal(a.compactWhyNot())
	}
	before := snapshot(t, a.doc)
	a.doCompact()
	d = a.doc
	if d.efsFree != free+rec || d.efsReclaim != 0 || !d.Dirty() || d.efsCheck != nil {
		t.Errorf("после уплотнения: свободно %d → %d (+%d), осталось %d, проверка %v", free, d.efsFree, rec, d.efsReclaim, d.efsCheck)
	}
	if !strings.HasPrefix(a.msgLbl.Text(), strings.SplitN(T("msg.compacted"), ":", 2)[0]) {
		t.Errorf("сообщение: %q", a.msgLbl.Text())
	}
	sameFiles(t, before, d)
	a.save(a.doc.Path, nil)
	data, _ := os.ReadFile(src)
	re, err := OpenDocument(src, "r", data, 0)
	if err != nil || re.efsCheck != nil || !re.Editable() || re.efsFree != free+rec {
		t.Fatalf("повторное открытие: %v %v, свободно %d", err, re.efsCheck, re.efsFree)
	}
	sameFiles(t, before, re)
}

func TestEFSAutoCompactReplace(t *testing.T) {
	d := openDemoEFS(t)
	for _, p := range []string{"bin/tool", "lib/libdemo.so.1"} {
		if err := d.Delete(d.Tree.Find(p)); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, d)
	n := d.Tree.Find("etc/motd")
	free, rec := d.efsFree, d.efsReclaim
	// не помещается даже после уплотнения
	tooBig := demoBinary(n.Entry.Size+free+rec+1, 9)
	snap := d.eed.Bytes()
	if _, err := d.ReplaceEFS(n, tooBig); !errors.Is(err, efs.ErrNoSpace) || !bytes.Equal(d.eed.Bytes(), snap) || d.efsFree != free {
		t.Fatalf("нет места: %v", err)
	}
	// помещается только после уплотнения
	data := demoBinary(n.Entry.Size+free+rec/2, 4)
	info, err := d.ReplaceEFS(n, data)
	if err != nil || !info.Compacted || info.Reclaimed <= 0 {
		t.Fatalf("замена с уплотнением: %+v %v", info, err)
	}
	if b, _ := d.ReadFile(d.Tree.Find("etc/motd")); !bytes.Equal(b, data) || d.efsCheck != nil {
		t.Error("содержимое после замены")
	}
	sameFiles(t, before, d, "etc/motd")
}

func TestEFSAppNoSpaceAfterCompact(t *testing.T) {
	a, eng, _ := newEFSApp(t)
	a.efsWarned = true
	a.doDelete(a.doc.Tree.Find("bin/tool"), false)
	n := a.doc.Tree.Find("etc/motd")
	snap := a.doc.eed.Bytes()
	free, rec := a.doc.efsFree, a.doc.efsReclaim
	a.replaceWith(n, demoBinary(n.Entry.Size+free+rec+1, 3), "big")
	eng.CloseModal(nil)
	if a.msgLbl.Text() != T("efs.noSpaceTitle") || !bytes.Equal(a.doc.eed.Bytes(), snap) {
		t.Errorf("нехватка места: %q", a.msgLbl.Text())
	}
	// с уплотнением: подтверждение, затем сообщение
	data := demoBinary(n.Entry.Size+free+rec/2, 4)
	a.replaceWith(n, data, "mid")
	eng.CloseModal(nil)
	if !bytes.Equal(a.doc.eed.Bytes(), snap) {
		t.Fatal("замена без подтверждения")
	}
	a.doReplaceEFS(n, data, "mid")
	if !strings.Contains(a.msgLbl.Text(), Tf("msg.efsWithCompact", "")[:10]) {
		t.Errorf("сообщение: %q", a.msgLbl.Text())
	}
}

func TestEFSRecompress(t *testing.T) {
	a, _, _ := newEFSApp(t)
	a.efsWarned = true
	text := []byte(strings.Repeat("новое значение = 42\n", 60))
	n := a.doc.Tree.Find("etc/defaults.ucl")
	if h, ok := a.doc.InflatorInfo(a.doc.EFSEntry(n.Entry)); !ok || h.Type != efs.CompressUCL {
		t.Fatalf("демо UCL: %+v", h)
	}
	a.doReplaceEFS(n, text, "x")
	x := a.doc.EFSEntry(a.doc.Tree.Find("etc/defaults.ucl").Entry)
	if !strings.HasSuffix(a.msgLbl.Text(), T("msg.efsRepacked")) || !x.Compressed {
		t.Errorf("UCL: %q, сжат=%v", a.msgLbl.Text(), x.Compressed)
	}
	if b, _ := a.doc.ReadFile(a.doc.Tree.Find("etc/defaults.ucl")); !bytes.Equal(b, text) {
		t.Error("UCL: содержимое")
	}
	n = a.doc.Tree.Find("etc/settings.conf")
	a.doReplaceEFS(n, text, "x")
	x = a.doc.EFSEntry(a.doc.Tree.Find("etc/settings.conf").Entry)
	if !strings.HasSuffix(a.msgLbl.Text(), T("msg.efsUnpacked")) || x.Compressed {
		t.Errorf("LZO: %q, сжат=%v", a.msgLbl.Text(), x.Compressed)
	}
}

func TestEFSNoECCEditable(t *testing.T) {
	SetLang(LangRU)
	src := filepath.Join(t.TempDir(), "noecc.efs")
	if err := os.WriteFile(src, DemoEFSNoECC(), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.openPath(src)
	eng.CloseModal(nil)
	d := a.doc
	if !d.Editable() || d.efs.HasECC || d.efsECCValid != 0 || d.efsBadECC != 0 || d.efsNoECC == 0 {
		t.Fatalf("без ECC: правка %v (%v), ECC %d/%d/%d", d.Editable(), d.eedErr, d.efsECCValid, d.efsBadECC, d.efsNoECC)
	}
	if !strings.Contains(a.infoLbl.Text(), T("st.eccNone")) || chipWarn(T("st.eccNone")) {
		t.Errorf("строка состояния: %q", a.infoLbl.Text())
	}
	a.efsWarned = true
	a.doDelete(d.Tree.Find("bin/tool"), false)
	a.doReplaceEFS(a.doc.Tree.Find("etc/hosts"), []byte(strings.Repeat("10.0.0.1 host\n", 50)), "x")
	a.doCompact()
	a.save(src, nil)
	data, _ := os.ReadFile(src)
	img, err := efs.Parse(data)
	if err != nil || img.HasECC || img.Check() != nil {
		t.Fatalf("после сохранения: %v", err)
	}
	if v, b, _ := img.ECCStats(); v != 0 || b != 0 {
		t.Errorf("ECC появился: верных %d, неверных %d", v, b)
	}
}

func TestDuplicateIFSPaths(t *testing.T) {
	entries := append(DemoEntries(), DemoEntry{Path: "etc/hosts", Mode: 0o100644, Ino: 99, Data: []byte("второй\n")})
	d, err := OpenDocument("", "dup.ifs", WrapStartup(BuildImagefs(entries, "/", 10, 11, 1714557600)), 0)
	if err != nil {
		t.Fatal(err)
	}
	etc := d.Tree.Find("etc")
	hosts := 0
	for _, c := range etc.Children {
		if c.Name == "hosts" {
			hosts++
		}
	}
	if hosts != 2 {
		t.Fatalf("строк hosts: %d", hosts)
	}
	SetLang(LangRU)
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, quiet)
	eng.SetRoot(a.root)
	a.setDoc(d, "etc", "etc/hosts")
	if r := a.selectedRow(); r == nil || r.node.Path != "etc/hosts" || a.rows.Count() != len(etc.Children)+1 {
		t.Errorf("список: %d строк", a.rows.Count())
	}
	dest := t.TempDir()
	st, err := ExtractAll(d.Entries(), d.ReadEntry, dest)
	if err != nil || st.Renamed != 1 {
		t.Fatalf("извлечение: %+v %v", st, err)
	}
	one, _ := os.ReadFile(filepath.Join(dest, "etc", "hosts"))
	two, _ := os.ReadFile(filepath.Join(dest, "etc", "hosts (2)"))
	if len(one) == 0 || string(two) != "второй\n" && string(one) != "второй\n" || bytes.Equal(one, two) {
		t.Errorf("hosts: %q / %q", one, two)
	}
}
