package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oops1/qnxfs/efs"
	"github.com/oops1/qnxfs/lzo"
)

const (
	tUnit  = 4096
	tAlign = 2
)

type tHead struct {
	typ        uint16 // 0 xip, 1 sys, 2 dir, 3 file
	off, size  int
	next       [2]uint16
	nextActive bool
}

type tUnitBuf struct {
	buf   []byte
	heads []tHead
	top   int
}

func newUnitBuf() *tUnitBuf {
	u := &tUnitBuf{buf: bytes.Repeat([]byte{0xff}, tUnit)}
	return u
}

func (u *tUnitBuf) add(typ uint16, text []byte) uint16 {
	off := (u.top + 3) &^ 3
	copy(u.buf[off:], text)
	u.top = off + len(text)
	u.heads = append(u.heads, tHead{typ: typ, off: off, size: len(text)})
	return uint16(len(u.heads) - 1)
}

// flush writes the headers at the end of the unit.
func (u *tUnitBuf) flush() []byte {
	for i, h := range u.heads {
		f := uint32(0xfcff) | uint32(h.typ)<<8
		f = f&^0x70 | 3<<4
		f &^= 1
		if i != len(u.heads)-1 {
			f &^= 0x80
		}
		next := [2]uint16{0xffff, 0xffff}
		if h.nextActive {
			next = h.next
			f &^= 2
		}
		hb := u.buf[tUnit-32*(i+1):][:32]
		for k := 0; k < 3; k++ {
			le.PutUint32(hb[4*k:], f)
		}
		for k := 12; k < 19; k++ {
			hb[k] = 0xff
		}
		raw := uint32(h.off >> tAlign)
		hb[19] = byte(raw >> 16)
		le.PutUint16(hb[20:], uint16(raw))
		le.PutUint16(hb[22:], uint16(h.size))
		le.PutUint16(hb[24:], next[0])
		le.PutUint16(hb[26:], next[1])
		le.PutUint16(hb[28:], 0xffff)
		le.PutUint16(hb[30:], 0xffff)
		ecc := efs.HeaderECC(hb)
		copy(hb[12:15], ecc[:])
	}
	return u.buf
}

func tUnitInfo() []byte {
	t := make([]byte, 16)
	le.PutUint16(t, 16)
	t[2], t[3] = 'L', 0xff
	le.PutUint16(t[4:], 12)
	le.PutUint16(t[6:], 0xffff)
	le.PutUint32(t[8:], 7)
	le.PutUint16(t[12:], 1)
	le.PutUint16(t[14:], 2)
	return t
}

func tDirent(name string, mode uint16, first [2]uint16) []byte {
	n := len(name) + 1
	an := (n + 3) &^ 3
	t := make([]byte, 8+an+20)
	le.PutUint16(t, 8)
	t[3] = byte(n)
	le.PutUint16(t[4:], first[0])
	le.PutUint16(t[6:], first[1])
	copy(t[8:], name)
	st := t[8+an:]
	le.PutUint16(st, 20)
	le.PutUint16(st[2:], mode)
	le.PutUint32(st[4:], 1000)
	le.PutUint32(st[8:], 100)
	le.PutUint32(st[12:], 1700000000)
	le.PutUint32(st[16:], 1600000000)
	return t
}

type tNode struct {
	name    string
	mode    uint16
	content []byte
	kids    []*tNode
}

// tInflator encodes content as one LZO block.
func tInflator(content []byte) []byte {
	out := make([]byte, 16)
	copy(out, "iwlyfmbp")
	le.PutUint32(out[8:], uint32(len(content)))
	le.PutUint16(out[12:], uint16(len(content)))
	c := lzo.Compress(content)
	h := make([]byte, 8)
	le.PutUint16(h[2:], uint16(len(c)+8))
	le.PutUint16(h[6:], uint16(len(content)))
	out = append(append(out, h...), c...)
	return append(out, make([]byte, 8)...)
}

var tPlain = []byte(strings.Repeat("compressible config line\n", 20))

// buildEFS makes a little-endian image: one data and one spare unit.
func buildEFS() []byte {
	data, spare := newUnitBuf(), newUnitBuf()
	spare.add(1, tUnitInfo())
	data.add(1, tUnitInfo())
	logi := make([]byte, 24)
	le.PutUint16(logi, 24)
	le.PutUint16(logi[2:], 1)
	le.PutUint32(logi[4:], 1)
	data.add(1, logi)
	bootIdx := data.add(1, make([]byte, 24))

	var build func(n *tNode) uint16
	build = func(n *tNode) uint16 {
		first := [2]uint16{0xffff, 0xffff}
		if n.mode&0xf000 == 0x4000 {
			var prev uint16
			for i, k := range n.kids {
				p := build(k)
				if i == 0 {
					first = [2]uint16{1, p}
				} else {
					data.heads[prev].next, data.heads[prev].nextActive = [2]uint16{1, p}, true
				}
				prev = p
			}
		} else if len(n.content) > 0 {
			first = [2]uint16{1, data.add(3, n.content)}
		}
		return data.add(2, tDirent(n.name, n.mode, first))
	}
	root := build(&tNode{name: "/mnt/test", mode: 0x41ed, kids: []*tNode{
		{name: "etc", mode: 0x41ed, kids: []*tNode{
			{name: "conf", mode: 0x81a4, content: []byte("key=value\n")},
			{name: "zip.txt", mode: 0x81a4, content: tInflator(tPlain)},
			{name: "link", mode: 0xa1ff, content: []byte("conf")},
		}},
		{name: "readme", mode: 0x81a4, content: []byte("read me\n")},
		{name: "tty0", mode: 0x21b6},
	}})
	boot := data.buf[data.heads[bootIdx].off:][:24]
	le.PutUint16(boot, 24)
	boot[2] = 3
	copy(boot[4:], "QSSL_F3S")
	le.PutUint16(boot[14:], 2)
	le.PutUint16(boot[16:], 1)
	le.PutUint16(boot[18:], tAlign)
	le.PutUint16(boot[20:], 1)
	le.PutUint16(boot[22:], root)
	return append(data.flush(), spare.flush()...)
}

func efsFile(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "test.efs")
	if err := os.WriteFile(p, buildEFS(), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, p
}

func TestEFSInfo(t *testing.T) {
	_, image := efsFile(t)
	out, errs, code := runCLI(t, "info", image)
	if code != 0 {
		t.Fatalf("info: %d %s", code, errs)
	}
	for _, want := range []string{
		"format:           EFS", "endian:           little", "unit size:        4096",
		"units:            2 (data 1, spare 1, erased 0, invalid 0)", "alignment:        4 bytes",
		`mountpoint:       "/mnt/test"`, "root pointer:     1:", "dirs 1, files 3, symlinks 1, other 1",
		"compressed files: 1", "stored bytes:", "uncompressed:", "space:            used",
		"omitted dirents:  0", "trailing bytes:   0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("info lacks %q:\n%s", want, out)
		}
	}
}

func TestEFSLs(t *testing.T) {
	_, image := efsFile(t)
	out, _, code := runCLI(t, "ls", image)
	if code != 0 {
		t.Fatal("ls")
	}
	for _, want := range []string{
		"drwxr-xr-x  1000   100", "/etc/link -> conf", "/readme", "/tty0",
		"lrwxrwxrwx",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ls lacks %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasSuffix(line, " /etc/zip.txt"):
			if !strings.Contains(line, fmt.Sprintf("%10d z /etc/zip.txt", len(tPlain))) {
				t.Errorf("compressed line: %q", line)
			}
		case strings.HasSuffix(line, " /etc/conf"):
			if !strings.Contains(line, "        10   /etc/conf") {
				t.Errorf("plain line: %q", line)
			}
		}
	}
}

func TestEFSCat(t *testing.T) {
	_, image := efsFile(t)
	if out, _, code := runCLI(t, "cat", image, "/etc/conf"); code != 0 || out != "key=value\n" {
		t.Fatalf("cat plain: %q", out)
	}
	if out, _, code := runCLI(t, "cat", image, "etc/zip.txt"); code != 0 || out != string(tPlain) {
		t.Fatalf("cat compressed: %d", code)
	}
	out, _, code := runCLI(t, "cat", "-raw", image, "etc/zip.txt")
	if code != 0 || !strings.HasPrefix(out, "iwlyfmbp") || len(out) >= len(tPlain) {
		t.Fatalf("cat -raw: %d %q", code, out)
	}
	if _, _, code = runCLI(t, "cat", image, "etc"); code != 1 {
		t.Fatal("cat dir")
	}
	if _, errs, code := runCLI(t, "cat", image, "nope"); code != 1 || !strings.Contains(errs, "not found") {
		t.Fatalf("cat missing: %s", errs)
	}
	_, ifsImage := testImage(t)
	if _, errs, code := runCLI(t, "cat", "-raw", ifsImage, "etc/conf"); code != 1 || !strings.Contains(errs, "EFS") {
		t.Fatalf("cat -raw on IFS: %s", errs)
	}
}

func TestEFSExtract(t *testing.T) {
	dir, image := efsFile(t)
	dest := filepath.Join(dir, "x")
	out, errs, code := runCLI(t, "extract", image, dest)
	if code != 0 || !strings.Contains(out, "extracted 3 files") || !strings.Contains(out, "skipped 2") ||
		!strings.Contains(errs, "skipping symlink /etc/link -> conf") || !strings.Contains(errs, "skipping char /tty0") {
		t.Fatalf("extract: %d %s %s", code, out, errs)
	}
	if got := mustRead(t, filepath.Join(dest, "etc", "zip.txt")); !bytes.Equal(got, tPlain) {
		t.Fatal("decompressed content")
	}
	if got := mustRead(t, filepath.Join(dest, "readme")); string(got) != "read me\n" {
		t.Fatal("readme")
	}
	if _, err := os.Stat(filepath.Join(dest, "tty0")); err == nil {
		t.Fatal("device extracted")
	}
}

func TestEFSRefusals(t *testing.T) {
	dir, image := efsFile(t)
	orig := mustRead(t, image)
	small := filepath.Join(dir, "small.bin")
	os.WriteFile(small, []byte("x"), 0o644)
	huge := filepath.Join(dir, "huge.bin")
	os.WriteFile(huge, bytes.Repeat([]byte("h"), 8000), 0o644)
	out := filepath.Join(dir, "out.efs")
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"rm", image, "etc"}, []string{"directory not empty", "(use -r)", "nothing written"}},
		{[]string{"rm", "-o", out, image, "nope"}, []string{"not found"}},
		{[]string{"replace", image, "etc/conf", huge}, []string{"not enough free space", "free, 0 reclaimable", "nothing written"}},
		{[]string{"replace", "-o", out, image, "etc", small}, []string{"not a regular file (dir)"}},
		{[]string{"replace", image, "etc/link", small}, []string{"not a regular file (symlink)"}},
		{[]string{"replace", image, "tty0", small}, []string{"not a regular file (char)"}},
		{[]string{"replace", image, "nope", small}, []string{"not found"}},
	} {
		_, errs, code := runCLI(t, c.args...)
		for _, w := range c.want {
			if code != 1 || !strings.Contains(errs, w) {
				t.Fatalf("%v: %d %s", c.args, code, errs)
			}
		}
	}
	if !bytes.Equal(mustRead(t, image), orig) {
		t.Fatal("image modified")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if n := e.Name(); n != "test.efs" && n != "small.bin" && n != "huge.bin" {
			t.Fatalf("unexpected file %s", n)
		}
	}
}

func TestEFSReplace(t *testing.T) {
	dir, image := efsFile(t)
	orig := mustRead(t, image)
	local := filepath.Join(dir, "conf.new")
	os.WriteFile(local, []byte("key=VALUE\n"), 0o644)
	out := filepath.Join(dir, "out.efs")

	stdout, errs, code := runCLI(t, "replace", "-o", out, image, "/etc/conf", local)
	if code != 0 || !strings.Contains(stdout, "replaced /etc/conf in place (10 bytes, 1 extents: 1:") {
		t.Fatalf("replace -o: %d %s %s", code, stdout, errs)
	}
	if !bytes.Equal(mustRead(t, image), orig) {
		t.Fatal("source modified with -o")
	}
	got := mustRead(t, out)
	diff := 0
	for i := range got {
		if got[i] != orig[i] {
			diff++
		}
	}
	if len(got) != len(orig) || diff == 0 || diff > 10 {
		t.Fatalf("%d bytes differ", diff)
	}
	if s, _, _ := runCLI(t, "cat", out, "etc/conf"); s != "key=VALUE\n" {
		t.Fatalf("cat %q", s)
	}

	// Other sizes, in place with backup, then without.
	long := strings.Repeat("a longer line\n", 30)
	os.WriteFile(local, []byte(long), 0o644)
	stdout, errs, code = runCLI(t, "replace", image, "etc/conf", local)
	if code != 0 || !strings.Contains(stdout, "replaced /etc/conf: 10 -> 420 bytes, 1 new extents") ||
		!strings.Contains(stdout, "free space for file content:") {
		t.Fatalf("grow: %d %s %s", code, stdout, errs)
	}
	if !bytes.Equal(mustRead(t, image+".bak"), orig) {
		t.Fatal("backup")
	}
	os.WriteFile(local, []byte("rd\n"), 0o644)
	os.Remove(image + ".bak")
	if _, errs, code := runCLI(t, "replace", "-no-backup", image, "readme", local); code != 0 {
		t.Fatalf("shrink: %s", errs)
	}
	if _, err := os.Stat(image + ".bak"); err == nil {
		t.Fatal("backup written")
	}
	stdout, errs, code = runCLI(t, "replace", "-no-backup", image, "etc/zip.txt", local)
	if code != 0 || !strings.Contains(stdout, "stored uncompressed") {
		t.Fatalf("compressed: %d %s %s", code, stdout, errs)
	}
	for p, want := range map[string]string{"etc/conf": long, "readme": "rd\n", "etc/zip.txt": "rd\n"} {
		if s, _, _ := runCLI(t, "cat", image, p); s != want {
			t.Fatalf("%s: %q", p, s)
		}
	}
	info, _, _ := runCLI(t, "info", image)
	if !strings.Contains(info, " valid, 0 bad, 0 without ECC") || !strings.Contains(info, "consistency:      ok") {
		t.Fatalf("info:\n%s", info)
	}
}

func TestEFSRm(t *testing.T) {
	_, image := efsFile(t)
	stdout, errs, code := runCLI(t, "rm", "-no-backup", image, "readme", "etc/link", "tty0")
	if code != 0 || !strings.Contains(stdout, "removed etc/link") {
		t.Fatalf("rm: %d %s %s", code, stdout, errs)
	}
	stdout, errs, code = runCLI(t, "rm", "-r", "-no-backup", image, "etc")
	if code != 0 || !strings.Contains(stdout, "removed etc (3 entries)") {
		t.Fatalf("rm -r: %d %s %s", code, stdout, errs)
	}
	out, _, _ := runCLI(t, "ls", image)
	if strings.TrimSpace(out) != "" {
		t.Fatalf("entries left:\n%s", out)
	}
	info, _, _ := runCLI(t, "info", image)
	if !strings.Contains(info, "consistency:      ok") || !strings.Contains(info, "deleted 10") {
		t.Fatalf("info:\n%s", info)
	}
}

func TestEFSFormatAndImageFlags(t *testing.T) {
	_, image := efsFile(t)
	if _, errs, code := runCLI(t, "ls", "-image", "2", image); code != 1 || !strings.Contains(errs, "IFS files only") {
		t.Fatalf("-image 2: %d %s", code, errs)
	}
	if _, _, code := runCLI(t, "-image", "1", "ls", image); code != 0 {
		t.Fatal("-image 1")
	}
	if _, _, code := runCLI(t, "-format", "efs", "ls", image); code != 0 {
		t.Fatal("-format efs")
	}
	if _, _, code := runCLI(t, "ls", "-format", "ifs", image); code != 1 {
		t.Fatal("-format ifs on EFS")
	}
	if _, _, code := runCLI(t, "-format", "bogus", "ls", image); code != 2 {
		t.Fatal("-format bogus")
	}
	_, ifsImage := testImage(t)
	if _, errs, code := runCLI(t, "-format", "efs", "ls", ifsImage); code != 1 || !strings.Contains(errs, "EFS") {
		t.Fatalf("-format efs on IFS: %s", errs)
	}
	if out, _, code := runCLI(t, "-format", "ifs", "ls", ifsImage); code != 0 || !strings.Contains(out, "/bin/hello") {
		t.Fatal("-format ifs on IFS")
	}
}

func TestEFSCompact(t *testing.T) {
	dir, image := efsFile(t)
	orig := mustRead(t, image)
	out := filepath.Join(dir, "out.efs")
	// Pristine: nothing to do, nothing written.
	stdout, errs, code := runCLI(t, "compact", "-o", out, image)
	if code != 0 || !strings.Contains(stdout, "nothing to compact") {
		t.Fatalf("pristine: %d %s %s", code, stdout, errs)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("output written for a no-op")
	}
	ed, err := efs.OpenEditor(orig)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := ed.Compact(); err != nil || len(info.Units) != 0 || ed.Dirty() {
		t.Fatalf("library pristine: %+v %v", info, err)
	}

	if _, errs, code := runCLI(t, "rm", "-no-backup", image, "etc/zip.txt", "readme"); code != 0 {
		t.Fatalf("rm: %s", errs)
	}
	info, _, _ := runCLI(t, "info", image)
	if !strings.Contains(info, "reclaimable ") || strings.Contains(info, "reclaimable 0\n") {
		t.Fatalf("info:\n%s", info)
	}
	stdout, errs, code = runCLI(t, "compact", "-o", out, image)
	if code != 0 || !strings.Contains(stdout, "compacted 1 units [0]") || !strings.Contains(stdout, "bytes regained") {
		t.Fatalf("compact: %d %s %s", code, stdout, errs)
	}
	if s, _, _ := runCLI(t, "cat", out, "etc/conf"); s != "key=value\n" {
		t.Fatalf("conf after compact %q", s)
	}
	if s, _, _ := runCLI(t, "info", out); !strings.Contains(s, "consistency:      ok") || !strings.Contains(s, "reclaimable 0\n") {
		t.Fatalf("info after:\n%s", s)
	}

	// Replace that only fits after compaction.
	free := mustParseEFS(t, image).Free()
	big := filepath.Join(dir, "big.bin")
	os.WriteFile(big, bytes.Repeat([]byte("b"), 10+free+50), 0o644)
	stdout, errs, code = runCLI(t, "replace", "-no-backup", image, "etc/conf", big)
	if code != 0 || !strings.Contains(stdout, "compacted the image first") {
		t.Fatalf("auto compact: %d %s %s", code, stdout, errs)
	}
	if s, _, _ := runCLI(t, "cat", image, "etc/conf"); len(s) != 10+free+50 {
		t.Fatalf("conf size %d", len(s))
	}

	_, ifsImage := testImage(t)
	if _, errs, code := runCLI(t, "compact", ifsImage); code != 1 || !strings.Contains(errs, "EFS images only") {
		t.Fatalf("IFS: %d %s", code, errs)
	}
}

func mustParseEFS(t *testing.T, p string) *efs.Image {
	t.Helper()
	img, err := efs.Parse(mustRead(t, p))
	if err != nil {
		t.Fatal(err)
	}
	return img
}
