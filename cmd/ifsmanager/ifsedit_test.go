package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// demoZlib — демо-образ со сжатием zlib.
func demoZlib(t *testing.T) []byte {
	t.Helper()
	fs := BuildImagefs(DemoEntries(), "/", 10, 11, 1714557600)
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
	w.Write(fs)
	w.Close()
	out := WrapStartup(fs)[:demoStartupSize]
	le := binary.LittleEndian
	out[6] = 0x04 // flags1: zlib
	le.PutUint32(out[36:], uint32(demoStartupSize+z.Len()))
	le.PutUint32(out[demoStartupSize-4:], qnxifs.ChecksumRegion(out[:demoStartupSize-4], qnxifs.LittleEndian))
	return append(out, z.Bytes()...)
}

func ifsDemos(t *testing.T) map[string][]byte {
	return map[string][]byte{"plain": DemoImage(), "zlib": demoZlib(t)}
}

func openIFS(t *testing.T, data []byte, idx int) *Document {
	t.Helper()
	d, err := OpenDocument("", "demo.ifs", data, idx)
	if err != nil || d.ed == nil {
		t.Fatalf("%v %v", err, d.ReadOnly)
	}
	return d
}

// savedIFS: заново разобранный образ с верными суммами.
func savedIFS(t *testing.T, d *Document) (*qnxifs.Image, []byte) {
	t.Helper()
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	re := openIFS(t, out, max(d.Active, 0))
	img := re.Image()
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Error("КС образа")
	}
	if c, ok := img.StartupChecksum(); img.Startup != nil && (!ok || !c.Valid()) {
		t.Error("КС startup")
	}
	return img, out
}

func ifsContent(t *testing.T, img *qnxifs.Image) map[string]string {
	t.Helper()
	m := map[string]string{}
	for i := range img.Entries {
		e := &img.Entries[i]
		switch e.Kind {
		case qnxifs.KindFile:
			b, ok := img.FileBytes(e)
			if !ok {
				t.Fatalf("не прочитан %s", e.Path)
			}
			m[e.Path] = string(b)
		case qnxifs.KindSymlink:
			m[e.Path] = "-> " + e.Target
		case qnxifs.KindDir:
			m[e.Path] = "dir"
		}
	}
	return m
}

func TestIFSAddDocument(t *testing.T) {
	for name, data := range ifsDemos(t) {
		t.Run(name, func(t *testing.T) {
			d := openIFS(t, data, 0)
			if (name == "zlib") != (d.Image().Startup.Compress == qnxifs.CompressZlib) {
				t.Fatal("сжатие демо")
			}
			before := ifsContent(t, d.Image())
			mark, _ := qnxifs.NewMark(qnxifs.MarkEmergency, 7)
			d.SetMark(mark)
			elf := demoBinary(5000, 4)
			res, err := d.AddEntries("etc", []AddItem{
				{Rel: "conf", Kind: efs.KindDir, Mtime: 1700000000},
				{Rel: "conf/a.conf", Kind: efs.KindFile, Data: []byte("a=1\n"), Mtime: 1700000000},
				{Rel: "conf/tool", Kind: efs.KindFile, Data: elf},
				{Rel: "conf/link", Kind: efs.KindSymlink, Target: "a.conf"},
			}, AddOptions{}, nil)
			if err != nil || res.Files != 2 || res.Dirs != 1 || res.Links != 1 || !res.IFS || res.First != "etc/conf" {
				t.Fatalf("%+v %v", res, err)
			}
			if !strings.HasPrefix(fmtAddSummary(res, 0), Tf("msg.addedIFS", 2, 1, FormatSize(res.Bytes))) {
				t.Errorf("итог %q", fmtAddSummary(res, 0))
			}
			// подразумеваемый каталог существует
			if _, err := d.AddEntries("usr/share/doc", []AddItem{{Rel: "new.txt", Kind: efs.KindFile, Data: []byte("x")}}, AddOptions{}, nil); err != nil {
				t.Fatal(err)
			}
			if d.Tree.Find("etc/conf/link") == nil || !d.Dirty() {
				t.Fatal("модель не обновлена")
			}
			img, _ := savedIFS(t, d)
			got := ifsContent(t, img)
			for p, v := range before {
				if got[p] != v {
					t.Errorf("%s изменён", p)
				}
			}
			if got["etc/conf/a.conf"] != "a=1\n" || got["etc/conf/tool"] != string(elf) || got["etc/conf/link"] != "-> a.conf" || got["usr/share/doc/new.txt"] != "x" {
				t.Error("добавленное не совпало")
			}
			if m, _ := img.Startup.Mark(); m != mark {
				t.Errorf("метка %v", m)
			}
		})
	}
}

func TestIFSExistsAndRollback(t *testing.T) {
	d := openIFS(t, DemoImage(), 0)
	items := []AddItem{{Rel: "hosts", Kind: efs.KindFile, Data: []byte("new\n")}, {Rel: "other", Kind: efs.KindFile, Data: []byte("o")}}
	files, clash := d.AddConflicts("etc", append(items, AddItem{Rel: "hosts/x", Kind: efs.KindDir}, AddItem{Rel: "motd", Kind: efs.KindDir}))
	if len(files) != 1 || files[0] != "etc/hosts" || len(clash) != 1 || clash[0] != "etc/motd" {
		t.Fatalf("конфликты %v %v", files, clash)
	}
	snap, _ := d.Bytes()
	var ae *AddError
	if _, err := d.AddEntries("etc", items, AddOptions{}, nil); !errors.Is(err, qnxifs.ErrExists) && !errors.Is(err, efs.ErrExists) || !errors.As(err, &ae) || ae.Item != "etc/hosts" {
		t.Fatalf("занято: %v", err)
	}
	// откат пакета: второй элемент с плохим именем
	bad := []AddItem{{Rel: "ok", Kind: efs.KindFile, Data: []byte("1")}, {Rel: "x\x00y", Kind: efs.KindFile}}
	if _, err := d.AddEntries("etc", bad, AddOptions{}, nil); err == nil || !errors.As(err, &ae) || ae.Item != "etc/x\x00y" {
		t.Fatalf("плохое имя: %v", err)
	}
	if now, _ := d.Bytes(); !bytes.Equal(now, snap) || d.Dirty() || d.Tree.Find("etc/ok") != nil {
		t.Fatal("пакет не откачен")
	}
	res, err := d.AddEntries("etc", items, AddOptions{Skip: true}, nil)
	if err != nil || res.Skipped != 1 || res.Files != 1 {
		t.Fatalf("пропуск: %+v %v", res, err)
	}
	res, err = d.AddEntries("etc", items[:1], AddOptions{Replace: true}, nil)
	if err != nil || res.Replaced != 1 {
		t.Fatalf("замена: %+v %v", res, err)
	}
	img, _ := savedIFS(t, d)
	if got := ifsContent(t, img); got["etc/hosts"] != "new\n" || got["etc/other"] != "o" {
		t.Error("замена или добавление не сохранились")
	}
}

// Ограниченный образ: не помещается — документ не меняется.
func TestIFSAddNoSpace(t *testing.T) {
	data := DemoContainer()
	d := openIFS(t, data, 0)
	locs := qnxifs.ScanImages(data)
	second := data[locs[1].Offset:]
	if _, err := d.AddEntries("etc", []AddItem{{Rel: "small", Kind: efs.KindFile, Data: []byte("fits\n")}}, AddOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	snap, _ := d.Bytes()
	free, bounded := d.ComputeSlack()
	if !bounded || free <= 0 {
		t.Fatalf("запас %d %v", free, bounded)
	}
	_, err := d.AddEntries("etc", []AddItem{{Rel: "big", Kind: efs.KindFile, Data: demoBinary(free+4096, 5)}}, AddOptions{}, nil)
	var ns *IFSNoSpace
	if !errors.Is(err, qnxifs.ErrNoSpace) || !errors.As(err, &ns) || ns.Avail != DemoPadding || ns.Grow-ns.Avail <= 4096 {
		t.Fatalf("нет места: %v %+v", err, ns)
	}
	if !strings.Contains(addErrText(err), FormatSize(ns.Grow-ns.Avail)) {
		t.Errorf("текст %q", addErrText(err))
	}
	if now, _ := d.Bytes(); !bytes.Equal(now, snap) || !d.Dirty() || d.Tree.Find("etc/big") != nil || d.Tree.Find("etc/small") == nil {
		t.Fatal("документ изменён отказом")
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	l2 := qnxifs.ScanImages(out)
	if len(l2) != 2 || l2[1].Offset != locs[1].Offset || !bytes.Equal(out[l2[1].Offset:], second) {
		t.Fatal("второй образ задет")
	}
}

func TestIFSMoveDocument(t *testing.T) {
	for name, data := range ifsDemos(t) {
		t.Run(name, func(t *testing.T) {
			d := openIFS(t, data, 0)
			want := ifsContent(t, d.Image())
			step := func(from, to string) {
				t.Helper()
				if _, err := d.MoveEntry(d.Tree.Find(from), to); err != nil {
					t.Fatalf("%s → %s: %v", from, to, err)
				}
				next := map[string]string{}
				for p, v := range want {
					next[rebase(p, from, to)] = v
				}
				want = next
			}
			step("etc/motd", "etc/motd2")
			step("proc/boot", "boot")
			step("etc/hosts", "hosts")
			step("usr", "usr2") // подразумеваемый каталог
			for _, c := range []struct {
				from, to string
				want     error
			}{{"hosts", "etc/passwd", qnxifs.ErrExists}, {"boot", "boot/x/boot", qnxifs.ErrInvalidMove}, {"hosts", "etc/a\x00b", qnxifs.ErrBadName}} {
				snap, _ := d.Bytes()
				if _, err := d.MoveEntry(d.Tree.Find(c.from), c.to); !errors.Is(err, c.want) {
					t.Errorf("%s → %s: %v", c.from, c.to, err)
				}
				if now, _ := d.Bytes(); !bytes.Equal(now, snap) {
					t.Error("отказ изменил образ")
				}
			}
			img, _ := savedIFS(t, d)
			got := ifsContent(t, img)
			for p, v := range want {
				if v != "dir" && got[p] != v {
					t.Errorf("%s: не совпало", p)
				}
			}

		})
	}
}

func TestIFSAppEdits(t *testing.T) {
	a, eng, src := newIFSApp(t, DemoImage())
	if !a.allowed("add") || !a.allowed("move") || !a.tree.Tree.CanUserDragNodes || strings.Contains(a.addLabel("cmd.addFolder"), "(") {
		t.Fatal("правка IFS недоступна")
	}
	// сценарий упоминает proc/boot
	lines, total := a.doc.ScriptMentions("proc/boot")
	if total == 0 || !strings.Contains(lines[0], "/proc/boot") {
		t.Fatalf("сценарий: %v %d", lines, total)
	}
	if _, n := a.doc.ScriptMentions("etc/motd"); n != 0 {
		t.Error("ложное упоминание")
	}
	a.showDir(a.doc.Tree.Find("proc/boot"), "")
	a.doMove(a.doc.Tree.Find("proc"), "sys", true)
	if a.doc.Dirty() {
		t.Fatal("перенос без подтверждения")
	}
	eng.CloseModal(nil)
	a.moveChecked = true
	a.doMove(a.doc.Tree.Find("proc"), "sys", true)
	a.moveChecked = false
	if a.cur == nil || a.cur.Path != "sys/boot" || a.doc.Tree.Find("sys/boot/.script") == nil {
		t.Fatalf("текущий каталог %v", a.cur)
	}
	if want := Tf("msg.moved", "/proc", "/sys"); a.msgLbl.Text() != want {
		t.Errorf("сообщение %q", a.msgLbl.Text())
	}
	// добавление с диска, ELF — с выбором режима
	local := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(filepath.Join(local, "sub"), 0o755)
	os.WriteFile(filepath.Join(local, "tool"), demoBinary(3000, 8), 0o755)
	os.WriteFile(filepath.Join(local, "sub", "note.txt"), []byte("hi\n"), 0o644)
	items, _, err := CollectLocal([]string{local})
	if err != nil || !hasELF(items) {
		t.Fatal(err)
	}
	a.ifsMoveWarned = true
	a.confirmAdd(a.doc.Tree.Find("etc"), items, AddOptions{}, 0)
	if a.elfPick == nil {
		t.Fatal("нет выбора режима ELF")
	}
	eng.CloseModal(nil)
	a.addItems(a.doc.Tree.Find("etc"), items, AddOptions{}, 0)
	if a.doc.Tree.Find("etc/pkg/sub/note.txt") == nil || !strings.HasPrefix(a.msgLbl.Text(), Tf("msg.addedIFS", 2, 2, FormatSize(3003))) {
		t.Fatalf("добавление: %q", a.msgLbl.Text())
	}
	// переименование и сохранение
	a.moveChecked = true
	a.doMove(a.doc.Tree.Find("etc/pkg"), "etc/pkg2", false)
	a.moveChecked = false
	a.save(src, nil)
	eng.CloseModal(nil)
	data, _ := os.ReadFile(src)
	img, err := qnxifs.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() || a.doc.Dirty() {
		t.Error("после сохранения")
	}
	if got := ifsContent(t, img); got["etc/pkg2/sub/note.txt"] != "hi\n" || got["sys/boot/.script"] == "" {
		t.Error("сохранённое содержимое")
	}
}

// Паника внутри пакета — ошибка и полный откат.
func TestBatchPanicRollback(t *testing.T) {
	for name, d := range map[string]*Document{"ifs": openIFS(t, DemoImage(), 0), "efs": openDemoEFS(t)} {
		t.Run(name, func(t *testing.T) {
			ops, err := d.ops()
			if err != nil {
				t.Fatal(err)
			}
			snap, _ := d.Bytes()
			err = ops.atomic(func() error {
				if _, err := ops.addFile("etc/p", []byte("1"), 0, fileOpts{}); err != nil {
					t.Fatal(err)
				}
				panic("boom")
			})
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("ошибка: %v", err)
			}
			if now, _ := d.Bytes(); !bytes.Equal(now, snap) || d.Dirty() {
				t.Fatal("паника не откачена")
			}
			if _, err := d.AddEntries("etc", []AddItem{{Rel: "q", Kind: efs.KindFile, Data: []byte("2")}}, AddOptions{}, nil); err != nil || d.Tree.Find("etc/q") == nil || d.Tree.Find("etc/p") != nil {
				t.Fatalf("после паники: %v", err)
			}
		})
	}
}
