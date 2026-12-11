package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEFSAdd(t *testing.T) {
	dir, image := efsFile(t)
	orig := mustRead(t, image)
	local := filepath.Join(dir, "run.sh")
	os.WriteFile(local, []byte("#!/bin/sh\necho hi\n"), 0o644)
	stamp := time.Unix(1700000000, 0)
	os.Chtimes(local, stamp, stamp)
	out := filepath.Join(dir, "out.efs")

	stdout, errs, code := runCLI(t, "mkdir", "-o", out, image, "opt")
	if code != 0 || !strings.Contains(stdout, "created /opt") {
		t.Fatalf("mkdir: %d %s %s", code, stdout, errs)
	}
	if !bytes.Equal(mustRead(t, image), orig) {
		t.Fatal("source modified with -o")
	}
	stdout, errs, code = runCLI(t, "add", "-no-backup", "-mode", "0750", "-uid", "5", out, "opt/run.sh", local)
	if code != 0 || !strings.Contains(stdout, "added /opt/run.sh (18 bytes") {
		t.Fatalf("add: %d %s %s", code, stdout, errs)
	}
	if s, _, _ := runCLI(t, "cat", out, "opt/run.sh"); s != "#!/bin/sh\necho hi\n" {
		t.Fatalf("cat %q", s)
	}
	img := mustParseEFS(t, out)
	for _, e := range img.Entries {
		if e.Path == "opt/run.sh" && (e.Mode != 0o100750 || e.UID != 5 || e.Mtime != 1700000000) {
			t.Fatalf("attrs %+v", e)
		}
	}
	if _, errs, code = runCLI(t, "add", "-no-backup", out, "opt/run.sh", local); code != 1 || !strings.Contains(errs, "already exists") {
		t.Fatalf("exists: %d %s", code, errs)
	}
	if _, errs, code = runCLI(t, "mkdir", "-no-backup", out, "a/b"); code != 1 || !strings.Contains(errs, "use -p") {
		t.Fatalf("mkdir no -p: %d %s", code, errs)
	}
	if stdout, errs, code = runCLI(t, "mkdir", "-p", "-no-backup", out, "a/b"); code != 0 || !strings.Contains(stdout, "(2 directories)") {
		t.Fatalf("mkdir -p: %d %s %s", code, stdout, errs)
	}
	if _, errs, code = runCLI(t, "add", "-mode", "9", out, "x", local); code != 2 {
		t.Fatalf("bad mode: %d %s", code, errs)
	}
	if _, errs, code = runCLI(t, "add", out, "x", dir); code != 1 || !strings.Contains(errs, "use -r") {
		t.Fatalf("dir without -r: %d %s", code, errs)
	}

	// A local tree.
	tree := filepath.Join(dir, "tree")
	os.MkdirAll(filepath.Join(tree, "sub", "deep"), 0o755)
	os.WriteFile(filepath.Join(tree, "top.txt"), []byte("top"), 0o644)
	os.WriteFile(filepath.Join(tree, "sub", "deep", "z.txt"), bytes.Repeat([]byte("z"), 1000), 0o644)
	stdout, errs, code = runCLI(t, "add", "-r", "-no-backup", out, "a/b/t", tree)
	if code != 0 || !strings.Contains(stdout, "added 2 files and 3 directories") {
		t.Fatalf("add -r: %d %s %s", code, stdout, errs)
	}
	if s, _, _ := runCLI(t, "cat", out, "a/b/t/sub/deep/z.txt"); len(s) != 1000 {
		t.Fatalf("tree file %d", len(s))
	}
	info, _, _ := runCLI(t, "info", out)
	if !strings.Contains(info, "consistency:      ok") {
		t.Fatalf("info:\n%s", info)
	}

	_, ifsImage := testImage(t)
	if _, errs, code := runCLI(t, "mkdir", ifsImage, "x"); code != 1 || !strings.Contains(errs, "EFS images only") {
		t.Fatalf("IFS: %d %s", code, errs)
	}
	if _, errs, code := runCLI(t, "add", ifsImage, "x", local); code != 1 || !strings.Contains(errs, "EFS images only") {
		t.Fatalf("IFS add: %d %s", code, errs)
	}
}

func TestEFSMv(t *testing.T) {
	dir, image := efsFile(t)
	out := filepath.Join(dir, "out.efs")
	stdout, errs, code := runCLI(t, "mv", "-o", out, image, "readme", "README")
	if code != 0 || !strings.Contains(stdout, "moved /readme -> /README") {
		t.Fatalf("rename: %d %s %s", code, stdout, errs)
	}
	if s, _, _ := runCLI(t, "cat", out, "README"); s != "read me\n" {
		t.Fatalf("cat %q", s)
	}
	if stdout, errs, code = runCLI(t, "mv", "-no-backup", out, "README", "etc"); code != 0 || !strings.Contains(stdout, "-> /etc/README") {
		t.Fatalf("into dir: %d %s %s", code, stdout, errs)
	}
	if stdout, errs, code = runCLI(t, "mv", "-no-backup", out, "etc", "conf.d"); code != 0 {
		t.Fatalf("dir: %d %s %s", code, stdout, errs)
	}
	ls, _, _ := runCLI(t, "ls", out)
	for _, p := range []string{"/conf.d/README", "/conf.d/conf", "/conf.d/zip.txt"} {
		if !strings.Contains(ls, p) {
			t.Fatalf("ls lacks %s:\n%s", p, ls)
		}
	}
	if _, errs, code = runCLI(t, "mv", out, "conf.d", "conf.d/x"); code != 1 || !strings.Contains(errs, "invalid move") {
		t.Fatalf("into itself: %d %s", code, errs)
	}
	if _, errs, code = runCLI(t, "mv", out, "conf.d/conf", "conf.d/README"); code != 1 || !strings.Contains(errs, "already exists") {
		t.Fatalf("exists: %d %s", code, errs)
	}
	if stdout, _, code = runCLI(t, "mv", out, "conf.d", "conf.d"); code != 0 || !strings.Contains(stdout, "nothing written") {
		t.Fatalf("no-op: %d %s", code, stdout)
	}
	if info, _, _ := runCLI(t, "info", out); !strings.Contains(info, "consistency:      ok") {
		t.Fatalf("info:\n%s", info)
	}
	_, ifsImage := testImage(t)
	if _, errs, code := runCLI(t, "mv", ifsImage, "a", "b"); code != 1 || !strings.Contains(errs, "EFS images only") {
		t.Fatalf("IFS: %d %s", code, errs)
	}
}
