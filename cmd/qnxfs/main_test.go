package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

var le = binary.LittleEndian

type tEntry struct {
	path, target string
	mode         uint32
	data         []byte
}

func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// buildImage builds a little-endian bare imagefs.
func buildImage(entries []tEntry) []byte {
	var dir []byte
	type fix struct{ at, idx int }
	var fixes []fix
	for i, e := range entries {
		d := make([]byte, 24)
		le.PutUint32(d[4:], uint32(i+1))
		le.PutUint32(d[8:], e.mode)
		switch e.mode & qnxifs.SIfmt {
		case qnxifs.SIfreg:
			fixes = append(fixes, fix{len(dir) + 24, i})
			d = append(d, make([]byte, 8)...)
			d = append(d, e.path...)
		case qnxifs.SIflnk:
			d = le.AppendUint16(d, uint16(len(e.path)+1))
			d = le.AppendUint16(d, uint16(len(e.target)+1))
			d = append(append(append(d, e.path...), 0), e.target...)
		case qnxifs.SIfdir:
			d = append(d, e.path...)
		default:
			d = append(d, make([]byte, 8)...)
			d = append(d, e.path...)
		}
		d = pad4(append(d, 0))
		le.PutUint16(d, uint16(len(d)))
		dir = append(dir, d...)
	}
	dir = append(dir, 0, 0, 0, 0)
	const hl = qnxifs.ImageHeaderSize
	img := make([]byte, hl)
	copy(img, "imagefs")
	img = append(img, dir...)
	hdrDir := len(img)
	for _, f := range fixes {
		le.PutUint32(img[hl+f.at:], uint32(len(img)))
		le.PutUint32(img[hl+f.at+4:], uint32(len(entries[f.idx].data)))
		img = pad4(append(img, entries[f.idx].data...))
	}
	img = append(img, 0, 0, 0, 0)
	le.PutUint32(img[8:], uint32(len(img)))
	le.PutUint32(img[12:], uint32(hdrDir))
	le.PutUint32(img[16:], hl)
	le.PutUint32(img[len(img)-4:], qnxifs.ChecksumRegion(img[:len(img)-4], qnxifs.LittleEndian))
	return img
}

func runCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return out.String(), errb.String(), code
}

func testImage(t *testing.T) (string, string) {
	dir := t.TempDir()
	img := buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "bin", mode: 0o040755},
		{path: "bin/hello", mode: 0o100755, data: []byte("hello world\n")},
		{path: "bin/link", target: "hello", mode: 0o120777},
		{path: "dev", mode: 0o040755},
		{path: "dev/null", mode: 0o020666},
		{path: "../evil", mode: 0o100644, data: []byte("evil")},
		{path: "etc", mode: 0o040755},
		{path: "etc/conf", mode: 0o100644, data: []byte("a=1\n")},
	})
	path := filepath.Join(dir, "test.ifs")
	if err := os.WriteFile(path, img, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func TestCLIReadCommands(t *testing.T) {
	dir, image := testImage(t)
	out, _, code := runCLI(t, "info", image)
	if code != 0 || !strings.Contains(out, "bare imagefs") || !strings.Contains(out, "(valid)") || !strings.Contains(out, "file 3") {
		t.Fatalf("info: %d\n%s", code, out)
	}
	out, _, code = runCLI(t, "ls", image)
	if code != 0 || !strings.Contains(out, "/bin/link -> hello") || !strings.Contains(out, "-rwxr-xr-x") || !strings.Contains(out, "crw-rw-rw-") {
		t.Fatalf("ls: %d\n%s", code, out)
	}
	out, _, code = runCLI(t, "cat", image, "/bin/hello")
	if code != 0 || out != "hello world\n" {
		t.Fatalf("cat: %q", out)
	}
	if _, _, code = runCLI(t, "cat", image, "bin"); code != 1 {
		t.Fatal("cat on dir must fail")
	}
	dest := filepath.Join(dir, "x")
	out, errs, code := runCLI(t, "extract", image, dest)
	if code != 0 || !strings.Contains(errs, "skipping symlink /bin/link") || !strings.Contains(errs, "unsafe path") {
		t.Fatalf("extract: %d %s %s", code, out, errs)
	}
	got, err := os.ReadFile(filepath.Join(dest, "bin", "hello"))
	if err != nil || string(got) != "hello world\n" {
		t.Fatal("extracted content")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil")); err == nil {
		t.Fatal("path traversal")
	}
	if _, _, code = runCLI(t, "bogus"); code != 2 {
		t.Fatal("unknown command")
	}
	if _, _, code = runCLI(t); code != 2 {
		t.Fatal("no args")
	}
}

func TestSafePath(t *testing.T) {
	for _, p := range []string{"../a", "a/../../b", "/abs", "C:/x", "c:x", `a\b`, "a//b", "./a"} {
		if _, err := safePath("root", p); err == nil {
			t.Fatalf("%q accepted", p)
		}
	}
	if got, err := safePath("root", "a/b"); err != nil || got != filepath.Join("root", "a", "b") {
		t.Fatal(got, err)
	}
}

func TestCLIEditCommands(t *testing.T) {
	dir, image := testImage(t)
	orig, _ := os.ReadFile(image)

	out := filepath.Join(dir, "out.ifs")
	if _, errs, code := runCLI(t, "rm", "-o", out, image, "etc"); code != 1 || !strings.Contains(errs, "-r") {
		t.Fatalf("rm non-empty dir: %d %s", code, errs)
	}
	if s, errs, code := runCLI(t, "rm", "-r", "-o", out, image, "etc", "dev/null"); code != 0 {
		t.Fatalf("rm -r: %s %s", s, errs)
	}
	if now, _ := os.ReadFile(image); !bytes.Equal(now, orig) {
		t.Fatal("-o modified input")
	}
	img, err := qnxifs.ParseImagefs(mustRead(t, out))
	if err != nil || len(img.Entries) != 6 {
		t.Fatalf("after rm: %v", err)
	}

	local := filepath.Join(dir, "new.bin")
	os.WriteFile(local, bytes.Repeat([]byte("N"), 100), 0o644)
	if s, errs, code := runCLI(t, "replace", image, "bin/hello", local); code != 0 || !strings.Contains(s, "moved") {
		t.Fatalf("replace: %s %s", s, errs)
	}
	if bak := mustRead(t, image+".bak"); !bytes.Equal(bak, orig) {
		t.Fatal("backup differs")
	}
	if s, _, _ := runCLI(t, "cat", image, "bin/hello"); s != strings.Repeat("N", 100) {
		t.Fatal("replace content")
	}
	if c, ok := mustParse(t, image).ImageChecksum(); !ok || !c.Valid() {
		t.Fatal("checksum")
	}

	if _, _, code := runCLI(t, "rm", "-no-backup", image, "bin/link"); code != 0 {
		t.Fatal("rm -no-backup")
	}
	if len(mustParse(t, image).Entries) != 8 {
		t.Fatal("in-place rm")
	}
	if bak := mustRead(t, image+".bak"); !bytes.Equal(bak, orig) {
		t.Fatal("-no-backup touched backup")
	}
	if _, _, code := runCLI(t, "replace", image, "bin", local); code != 1 {
		t.Fatal("replace dir")
	}
	if _, _, code := runCLI(t, "replace", image, "bin/hello"); code != 2 {
		t.Fatal("replace usage")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

// bootImage wraps fs in an uncompressed startup header.
func bootImage(fs []byte) []byte {
	h := make([]byte, 256)
	copy(h, []byte{0xEB, 0x7E, 0xFF, 0x00})
	le.PutUint16(h[4:], 1)
	le.PutUint16(h[8:], 256)
	le.PutUint32(h[32:], 256)
	le.PutUint32(h[36:], uint32(256+len(fs)))
	le.PutUint32(h[44:], uint32(len(fs)))
	return append(h, fs...)
}

func multiImage(t *testing.T) (string, string, []byte, int) {
	dir := t.TempDir()
	a := bootImage(buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "etc", mode: 0o040755},
		{path: "etc/hosts", mode: 0o100644, data: []byte("127.0.0.1 one\n")},
	}))
	b := bootImage(buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "etc", mode: 0o040755},
		{path: "etc/hosts", mode: 0o100644, data: []byte("127.0.0.1 two\n")},
	}))
	second := 0x400
	data := append(a, bytes.Repeat([]byte{0xFF}, second-len(a))...)
	data = append(data, b...)
	path := filepath.Join(dir, "multi.ifs")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, path, data, second
}

func TestCLIMultiImage(t *testing.T) {
	dir, image, data, second := multiImage(t)
	out, _, code := runCLI(t, "info", image)
	if code != 0 || !strings.Contains(out, "bootable images:  2") || !strings.Contains(out, "#2 offset 0x400") ||
		!strings.Contains(out, "image #1:") || !strings.Contains(out, "bytes of padding") {
		t.Fatalf("info: %d\n%s", code, out)
	}
	out, _, code = runCLI(t, "info", "-image", "2", image)
	if code != 0 || strings.Contains(out, "bootable images") || !strings.Contains(out, "offset 0x400") || !strings.Contains(out, "unbounded") {
		t.Fatalf("info -image 2: %d\n%s", code, out)
	}
	if out, _, code = runCLI(t, "-image", "2", "cat", image, "/etc/hosts"); code != 0 || out != "127.0.0.1 two\n" {
		t.Fatalf("global -image: %q", out)
	}
	if out, _, code = runCLI(t, "cat", image, "etc/hosts"); code != 0 || out != "127.0.0.1 one\n" {
		t.Fatalf("default image: %q", out)
	}
	if _, errs, code := runCLI(t, "cat", "-image", "3", image, "etc/hosts"); code != 1 || !strings.Contains(errs, "has 2") {
		t.Fatalf("out of range: %s", errs)
	}
	if _, errs, code := runCLI(t, "cat", image, "C:/Program Files/Git/etc/hosts"); code != 1 || !strings.Contains(errs, "Git Bash") {
		t.Fatalf("hint: %s", errs)
	}

	local := filepath.Join(dir, "hosts")
	os.WriteFile(local, []byte("10.0.0.1 changed\n"), 0o644)
	o1 := filepath.Join(dir, "o1.ifs")
	s, errs, code := runCLI(t, "replace", "-image", "2", "-o", o1, image, "etc/hosts", local)
	if code != 0 || !strings.Contains(s, "image #2") {
		t.Fatalf("replace -image 2: %s %s", s, errs)
	}
	got := mustRead(t, o1)
	if !bytes.Equal(got[:second], data[:second]) {
		t.Fatal("image 1 changed")
	}
	if out, _, _ = runCLI(t, "cat", "-image", "2", o1, "etc/hosts"); out != "10.0.0.1 changed\n" {
		t.Fatalf("edited content %q", out)
	}

	o2 := filepath.Join(dir, "o2.ifs")
	if s, errs, code = runCLI(t, "replace", "-o", o2, image, "etc/hosts", local); code != 0 || !strings.Contains(s, "slack") {
		t.Fatalf("replace image 1: %s %s", s, errs)
	}
	got = mustRead(t, o2)
	if len(got) != len(data) || !bytes.Equal(got[second:], data[second:]) {
		t.Fatal("image 2 moved or changed")
	}

	big := filepath.Join(dir, "big")
	os.WriteFile(big, bytes.Repeat([]byte("x"), 4096), 0o644)
	o3 := filepath.Join(dir, "o3.ifs")
	if _, errs, code = runCLI(t, "replace", "-o", o3, image, "etc/hosts", big); code != 1 || !strings.Contains(errs, "does not fit") {
		t.Fatalf("no space: %d %s", code, errs)
	}
	if _, err := os.Stat(o3); err == nil {
		t.Fatal("output written on error")
	}
	if _, _, code = runCLI(t, "-image", "0", "ls", image); code != 2 {
		t.Fatal("-image 0 accepted")
	}
	if out, errs, code = runCLI(t, "ls", "-image", "2", image); code != 0 || !strings.Contains(out, "/etc/hosts") {
		t.Fatalf("ls: %s", errs)
	}
}

func TestCLIBareImageSelection(t *testing.T) {
	_, image := testImage(t)
	if _, errs, code := runCLI(t, "ls", "-image", "2", image); code != 1 || !strings.Contains(errs, "no bootable images") {
		t.Fatalf("bare -image 2: %s", errs)
	}
	if out, _, code := runCLI(t, "info", "-image", "1", image); code != 0 || !strings.Contains(out, "bare imagefs") {
		t.Fatal("bare -image 1")
	}
}

func TestCLIReservedStartupField(t *testing.T) {
	data := bootImage(buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "etc", mode: 0o040755},
		{path: "etc/hosts", mode: 0o100644, data: []byte("127.0.0.1 r\n")},
	}))
	le.PutUint16(data[10:], 42)
	le.PutUint32(data[52:], 0x3000001a)
	image := filepath.Join(t.TempDir(), "r.ifs")
	if err := os.WriteFile(image, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runCLI(t, "info", image)
	if code != 0 || !strings.Contains(out, "bootable images:  1") || !strings.Contains(out, "machine 42") ||
		!strings.Contains(out, "reserved:       0x0 0x3000001a 0x0 0x0") {
		t.Fatalf("info %d: %s %s", code, out, errs)
	}
	if out, errs, code = runCLI(t, "cat", image, "etc/hosts"); code != 0 || out != "127.0.0.1 r\n" {
		t.Fatalf("cat: %q %s", out, errs)
	}
	if !strings.Contains(out2(t, "info", image), "mark:           emergency, version 26 (0x3000001a) [offset 52, old placement]") {
		t.Fatal("info mark line")
	}
}

func out2(t *testing.T, args ...string) string {
	t.Helper()
	out, errs, code := runCLI(t, args...)
	if code != 0 {
		t.Fatalf("%v: code %d: %s", args, code, errs)
	}
	return out
}

// markImage writes a startup image with a valid startup checksum.
func markImage(t *testing.T, mark uint32) (string, []byte) {
	t.Helper()
	data := bootImage(buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "etc", mode: 0o040755},
		{path: "etc/hosts", mode: 0o100644, data: []byte("127.0.0.1 m\n")},
	}))
	le.PutUint32(data[52:], mark)
	le.PutUint32(data[32:], 260)
	data = append(data[:260], data[256:]...)
	le.PutUint32(data[36:], uint32(len(data)))
	le.PutUint32(data[256:], qnxifs.ChecksumRegion(data[:256], qnxifs.LittleEndian))
	image := filepath.Join(t.TempDir(), "m.ifs")
	if err := os.WriteFile(image, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return image, data
}

func TestCLIMark(t *testing.T) {
	image, data := markImage(t, 0x3000001a)
	if out := out2(t, "mark", image); out != "mark: emergency, version 26 (0x3000001a) [offset 52, old placement]\n" {
		t.Fatalf("print: %q", out)
	}
	dst := image + ".out"
	out2(t, "mark", "-kind", "application", "-o", dst, image)
	got := mustRead(t, dst)
	img, err := qnxifs.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := img.Startup.Mark(); m != 0x1000001a {
		t.Fatalf("kind: %v", m)
	}
	if c, ok := img.StartupChecksum(); !ok || !c.Valid() {
		t.Fatal("startup checksum")
	}
	for i := range data {
		if data[i] != got[i] && (i < 52 || i >= 56) && (i < 256 || i >= 260) {
			t.Fatalf("byte %#x changed", i)
		}
	}

	out2(t, "mark", "-version", "2156", "-no-backup", dst)
	if m, _ := mustParseBoot(t, dst).Startup.Mark(); m != 0x1000086c {
		t.Fatalf("version: %v", m)
	}
	out2(t, "mark", "-raw", "0x30000018", "-no-backup", dst)
	if m, _ := mustParseBoot(t, dst).Startup.Mark(); m != 0x30000018 {
		t.Fatalf("raw: %v", m)
	}
	out2(t, "mark", "-kind", "none", "-version", "0", "-no-backup", dst)
	if _, ok := mustParseBoot(t, dst).Startup.Mark(); ok {
		t.Fatal("none kept a mark")
	}
	if out := out2(t, "mark", "-kind", "none", dst); !strings.Contains(out, "nothing written") {
		t.Fatalf("unchanged: %q", out)
	}

	if _, _, code := runCLI(t, "mark", "-raw", "1", "-kind", "emergency", dst); code != 2 {
		t.Fatal("-raw with -kind accepted")
	}
	if _, _, code := runCLI(t, "mark", "-kind", "boot", dst); code != 2 {
		t.Fatal("bad kind accepted")
	}
	if _, _, code := runCLI(t, "mark", "-version", "0x10000000", dst); code != 1 {
		t.Fatal("version overflow accepted")
	}
	_, bare := testImage(t)
	if _, errs, code := runCLI(t, "mark", bare); code != 1 || !strings.Contains(errs, "no startup header") {
		t.Fatalf("bare: %d %s", code, errs)
	}
	_, efsImage := efsFile(t)
	if _, errs, code := runCLI(t, "mark", efsImage); code != 1 || !strings.Contains(errs, "EFS images have no startup header") {
		t.Fatalf("efs: %d %s", code, errs)
	}
}

func mustParseBoot(t *testing.T, p string) *qnxifs.Image {
	t.Helper()
	img, err := qnxifs.Parse(mustRead(t, p))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustParse(t *testing.T, p string) *qnxifs.Image {
	t.Helper()
	img, err := qnxifs.ParseImagefs(mustRead(t, p))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestCLIIFSAddMkdirMv(t *testing.T) {
	dir, image := testImage(t)
	local := filepath.Join(dir, "local.sh")
	if err := os.WriteFile(local, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := runCLI(t, "add", "-z", image, "x", local); code != 2 || !strings.Contains(errs, "EFS images only") {
		t.Fatalf("-z: %d %s", code, errs)
	}
	out2(t, "mkdir", "-no-backup", "-mode", "0700", image, "new")
	if out, _, code := runCLI(t, "mkdir", image, "a/b"); code != 1 || out != "" {
		t.Fatalf("mkdir without -p: %d", code)
	}
	out2(t, "mkdir", "-no-backup", "-p", image, "a/b")
	if out := out2(t, "add", "-no-backup", "-uid", "5", image, "new/run.sh", local); !strings.Contains(out, "added /new/run.sh (10 bytes") {
		t.Fatalf("add: %q", out)
	}
	if _, errs, code := runCLI(t, "add", image, "new/run.sh", local); code != 1 || !strings.Contains(errs, "exists") {
		t.Fatalf("duplicate add: %d %s", code, errs)
	}
	tree := filepath.Join(dir, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "sub", "f"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	out2(t, "add", "-no-backup", "-r", image, "etc", tree)
	out2(t, "mv", "-no-backup", image, "new/run.sh", "bin")
	out2(t, "mv", "-no-backup", image, "etc/sub", "/s2")
	img, err := qnxifs.ParseImagefs(mustRead(t, image))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"new": true, "a/b": true, "bin/run.sh": true, "s2/f": true, "bin/hello": true}
	for _, e := range img.Entries {
		delete(want, e.Path)
		if e.Path == "new" && e.Mode != 0o040700 || e.Path == "bin/run.sh" && e.UID != 5 {
			t.Fatalf("%s: mode %o uid %d", e.Path, e.Mode, e.UID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %v", want)
	}
	if c, ok := img.ImageChecksum(); !ok || !c.Valid() {
		t.Fatal("checksum")
	}
	if _, errs, code := runCLI(t, "mv", image, "bin", "bin/x"); code != 1 || !strings.Contains(errs, "into itself") {
		t.Fatalf("mv into itself: %d %s", code, errs)
	}
}

func TestCLIIFSAddSecondImage(t *testing.T) {
	dir, image, data, second := multiImage(t)
	local := filepath.Join(dir, "f")
	if err := os.WriteFile(local, []byte("new file"), 0o644); err != nil {
		t.Fatal(err)
	}
	out2(t, "add", "-no-backup", "-image", "1", image, "etc/new", local)
	out2(t, "mv", "-no-backup", "-image", "1", image, "etc/hosts", "hosts")
	got := mustRead(t, image)
	if len(got) != len(data) || !bytes.Equal(got[second:], data[second:]) {
		t.Fatal("second image changed")
	}
	if cat := out2(t, "cat", image, "etc/new"); cat != "new file" {
		t.Fatalf("cat %q", cat)
	}
}

func TestCLIIFSRmBatch(t *testing.T) {
	_, image := testImage(t)
	orig := mustRead(t, image)
	if _, _, code := runCLI(t, "rm", "-no-backup", image, "etc/conf", "nope"); code != 1 {
		t.Fatalf("code %d", code)
	}
	if !bytes.Equal(mustRead(t, image), orig) {
		t.Fatal("image written after a failed rm")
	}
	out2(t, "rm", "-no-backup", image, "etc/conf", "bin/link")
	img, err := qnxifs.ParseImagefs(mustRead(t, image))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range img.Entries {
		if e.Path == "etc/conf" || e.Path == "bin/link" {
			t.Fatalf("%s kept", e.Path)
		}
	}
}

// tinyELF is an ARM executable with two loads and no sections.
func tinyELF(machine uint16) []byte {
	b := make([]byte, 52+2*32+256)
	copy(b, "\x7fELF\x01\x01\x01")
	le.PutUint16(b[16:], 2)
	le.PutUint16(b[18:], machine)
	le.PutUint32(b[28:], 52)
	le.PutUint16(b[40:], 52)
	le.PutUint16(b[42:], 32)
	le.PutUint16(b[44:], 2)
	for i, v := range [][8]uint32{
		{1, 0, 0x8048000, 0x8048000, 0x100, 0x100, 5, 0x1000},
		{1, 0x100, 0x8049100, 0x8049100, 0x74, 0x90, 6, 0x1000},
	} {
		for k, x := range v {
			le.PutUint32(b[52+i*32+k*4:], x)
		}
	}
	return b
}

func TestCLIIFSAddELF(t *testing.T) {
	dir := t.TempDir()
	boot := bootImage(buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "bin", mode: 0o040755},
		{path: "bin/hello", mode: 0o100755, data: []byte("hello world\n")},
	}))
	le.PutUint16(boot[10:], 40)
	le.PutUint32(boot[20:], 0x80000000)
	image := filepath.Join(dir, "boot.ifs")
	if err := os.WriteFile(image, boot, 0o644); err != nil {
		t.Fatal(err)
	}
	arm, sh := filepath.Join(dir, "arm"), filepath.Join(dir, "sh")
	if err := os.WriteFile(arm, tinyELF(40), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sh, tinyELF(42), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := runCLI(t, "add", "-elf", "bogus", image, "bin/x", arm); code != 2 || !strings.Contains(errs, "-elf must be") {
		t.Fatalf("bad -elf: %d %s", code, errs)
	}
	if _, errs, code := runCLI(t, "add", "-no-backup", "-elf", "process", image, "bin/sh4", sh); code != 1 || !strings.Contains(errs, "cannot be processed") {
		t.Fatalf("wrong machine: %d %s", code, errs)
	}
	_, errs, code := runCLI(t, "add", "-no-backup", "-elf", "process", image, "bin/arm", arm)
	if code != 0 || !strings.Contains(errs, "elf /bin/arm: processed") {
		t.Fatalf("process: %d %s", code, errs)
	}
	_, errs, code = runCLI(t, "add", "-no-backup", "-elf", "auto", image, "bin/sh4", sh)
	if code != 0 || !strings.Contains(errs, "elf /bin/sh4: stored raw") {
		t.Fatalf("auto: %d %s", code, errs)
	}
	_, errs, code = runCLI(t, "replace", "-no-backup", "-elf", "auto", image, "bin/hello", arm)
	if code != 0 || !strings.Contains(errs, "elf /bin/hello: processed") {
		t.Fatalf("replace: %d %s", code, errs)
	}
	img, err := qnxifs.Parse(mustRead(t, image))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range img.Entries {
		processed := e.Ino&qnxifs.InoProcessed != 0
		if want := e.Path == "bin/arm" || e.Path == "bin/hello"; processed != want {
			t.Fatalf("%s: ino %#x", e.Path, e.Ino)
		}
		if processed && (0x80000000+256+e.Offset)%4096 != 0 {
			t.Fatalf("%s at %#x: wrong page phase", e.Path, e.Offset)
		}
	}
	_, efs := efsFile(t)
	if _, errs, code := runCLI(t, "add", "-elf", "auto", efs, "x", arm); code != 2 || !strings.Contains(errs, "IFS images only") {
		t.Fatalf("efs: %d %s", code, errs)
	}
}

// scriptRecord builds one compiled boot script record.
func scriptRecord(typ byte, fixed []byte, strs ...string) []byte {
	b := append([]byte{0, 0, typ, 0}, fixed...)
	for _, s := range strs {
		b = append(append(b, s...), 0)
	}
	b = pad4(b)
	b[0], b[1] = byte(len(b)), byte(len(b)>>8)
	return b
}

func TestCLIIFSScriptMv(t *testing.T) {
	dir := t.TempDir()
	var script []byte
	script = append(script, scriptRecord(3, nil, "boot\n")...)
	script = append(script, scriptRecord(0, []byte{0, 0x20, 0, 0, 0, 0, 2, 1}, "/bin/tool", "tool", "/etc/run.sh", "PATH=/bin:/sbin")...)
	script = append(script, scriptRecord(1, []byte{50, 0}, "/dev/ser1")...)
	script = append(script, 0, 0, 0, 0)
	img := buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "bin", mode: 0o040755},
		{path: "bin/tool", mode: 0o100755, data: []byte("\x7fELF\x00")},
		{path: "boot.script", mode: 0o100644, data: script},
		{path: "etc", mode: 0o040755},
		{path: "etc/run.sh", mode: 0o100755, data: []byte("#!/bin/sh\n/bin/tool -x\n")},
	})
	le.PutUint32(img[36:], 4) // script_ino
	le.PutUint32(img[len(img)-4:], qnxifs.ChecksumRegion(img[:len(img)-4], qnxifs.LittleEndian))
	image := filepath.Join(dir, "s.ifs")
	if err := os.WriteFile(image, img, 0o644); err != nil {
		t.Fatal(err)
	}
	out := out2(t, "script", image)
	if !strings.Contains(out, "PATH=/bin:/sbin /bin/tool /etc/run.sh &") || !strings.Contains(out, "waitfor /dev/ser1 5") ||
		!strings.Contains(out, "display_msg boot") {
		t.Fatalf("script:\n%s", out)
	}
	out = out2(t, "mv", "-n", image, "bin/tool", "bin/t2")
	if !strings.Contains(out, "3 path references") || !bytes.Equal(mustRead(t, image), img) {
		t.Fatalf("dry run:\n%s", out)
	}
	_, errs, code := runCLI(t, "mv", "-no-backup", image, "bin", "sbin2")
	if code != 0 || !strings.Contains(errs, "warning: 3 path references") {
		t.Fatalf("plain mv: %d %s", code, errs)
	}
	out = out2(t, "mv", "-no-backup", "-script", "-text", image, "sbin2/tool", "sbin2/tool2")
	if strings.Contains(out, "updated") {
		t.Fatalf("stale paths matched:\n%s", out)
	}
	out = out2(t, "mv", "-no-backup", "-script", "-text", image, "etc", "etc2")
	if !strings.Contains(out, "(updated)") {
		t.Fatalf("mv -script:\n%s", out)
	}
	if s := out2(t, "script", image); !strings.Contains(s, "/bin/tool /etc2/run.sh") {
		t.Fatalf("after:\n%s", s)
	}
	_, efsImage := efsFile(t)
	if _, errs, code := runCLI(t, "mv", "-script", efsImage, "a", "b"); code != 2 || !strings.Contains(errs, "IFS images only") {
		t.Fatalf("efs: %d %s", code, errs)
	}
}

func TestCLIIFSBootGuard(t *testing.T) {
	dir := t.TempDir()
	img := buildImage([]tEntry{
		{path: "", mode: 0o040755},
		{path: "bin", mode: 0o040755},
		{path: "bin/kern", mode: 0o100755, data: []byte("kernel-bytes")},
		{path: "boot.script", mode: 0o100644, data: []byte{0, 0, 0, 0}},
		{path: "bin/other", mode: 0o100755, data: []byte("other")},
	})
	le.PutUint32(img[20:], 3) // boot_ino
	le.PutUint32(img[36:], 4) // script_ino
	le.PutUint32(img[len(img)-4:], qnxifs.ChecksumRegion(img[:len(img)-4], qnxifs.LittleEndian))
	image := filepath.Join(dir, "b.ifs")
	if err := os.WriteFile(image, img, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := out2(t, "info", image); !strings.Contains(out, "boot program:     /bin/kern") {
		t.Fatalf("info:\n%s", out)
	}
	big := filepath.Join(dir, "big")
	same := filepath.Join(dir, "same")
	os.WriteFile(big, bytes.Repeat([]byte("x"), 100), 0o644)
	os.WriteFile(same, []byte("KERNEL-BYTES"), 0o644)
	for _, args := range [][]string{
		{"rm", image, "bin/kern"},
		{"rm", "-r", image, "bin"},
		{"rm", image, "bin/other", "boot.script"},
		{"replace", image, "bin/kern", big},
	} {
		_, errs, code := runCLI(t, args...)
		if code == 0 || !strings.Contains(errs, "boot entry is protected") || !strings.Contains(errs, "-force-boot") {
			t.Fatalf("%v: %d %s", args, code, errs)
		}
	}
	if !bytes.Equal(mustRead(t, image), img) {
		t.Fatal("refused edit wrote the image")
	}
	out2(t, "replace", "-no-backup", image, "bin/kern", same)
	out2(t, "mv", "-no-backup", image, "bin/kern", "kern2")
	out2(t, "rm", "-no-backup", "-force-boot", image, "kern2", "boot.script")
}
