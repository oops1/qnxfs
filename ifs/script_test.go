package ifs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

// m prefixes absolute paths with the fixture mountpoint.
func m(s string) string {
	return strings.NewReplacer("/bin", mountpoint+"/bin", "/proc/", mountpoint+"/proc/",
		"/etc/", mountpoint+"/etc/", "/usr/", mountpoint+"/usr/").Replace(s)
}

// rawRec builds one record independently of the encoder.
func rawRec(typ byte, fixed []byte, strs ...string) []byte {
	b := append([]byte{0, 0, typ, 0}, fixed...)
	for _, s := range strs {
		b = append(append(b, s...), 0)
	}
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	b[0], b[1] = byte(len(b)), byte(len(b)>>8)
	return b
}

func extRec(flags, policy, pri byte, name string, args, env []string) []byte {
	fixed := []byte{0, flags, 0, 0, policy, pri, byte(len(args)), byte(len(env))}
	return rawRec(0, fixed, append(append([]string{name}, args...), env...)...)
}

func sampleScript() []byte {
	var b []byte
	for _, r := range [][]byte{
		rawRec(4, nil, "../../proc/boot/libc.so", m("/usr/lib/ldqnx.so")),
		rawRec(3, nil, "hello\n"),
		extRec(0x20, 0, 0, m("/bin/tool"), []string{"tool", "-c", m("/etc/tool.cfg")},
			[]string{m("PATH=/bin:/proc/boot"), m("LD_LIBRARY_PATH=/proc/boot")}),
		rawRec(1, []byte{50, 0}, "/dev/ser1"),
		rawRec(2, []byte{0x2c, 1}, "/dev/ser1"),
		extRec(0x06, 2, 10, "ksh", []string{"ksh", m("/etc/rc")}, nil),
		extRec(0, 0, 0, m("/bin/sh"), []string{"sh", m("/etc/start.sh")}, nil),
		rawRec(5, []byte{0, 20, 0, 30, 1}, "part"),
		extRec(0, 0, 0, "tool", []string{"tool"}, nil),
	} {
		b = append(b, r...)
	}
	return append(b, 0, 0, 0, 0)
}

func TestScriptRoundTrip(t *testing.T) {
	odd := rawRec(3, nil, "ab")
	odd[len(odd)-1] = 0
	odd = append(odd[:len(odd)-1], 'x') // non-zero padding
	long := rawRec(1, []byte{1, 0}, "/x")
	long = append(long, 0, 0, 0, 0)
	long[0] += 4 // extra padding word
	cases := map[string][]byte{
		"sample":        sampleScript(),
		"no terminator": sampleScript()[:len(sampleScript())-4],
		"trailer":       append(sampleScript(), 1, 2, 3),
		"odd padding":   append(odd, 0, 0, 0, 0),
		"long padding":  append(long, 0, 0, 0, 0),
		"unknown type":  append(rawRec(9, []byte{1, 2, 3}), 0, 0, 0, 0),
		"short ext":     append(rawRec(0, []byte{1, 2}), 0, 0, 0, 0),
		"bad counts":    append(rawRec(0, []byte{0, 0, 0, 0, 0, 0, 5, 0}, "x"), 0, 0, 0, 0),
		"empty":         {},
	}
	for name, b := range cases {
		for _, o := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			s, err := ParseScript(b, o)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got := s.Bytes(); !bytes.Equal(got, b) {
				t.Fatalf("%s: round trip\n% x\n% x", name, got, b)
			}
		}
	}
	for name, n := range map[string]int{"odd padding": 1, "long padding": 1, "unknown type": 1, "short ext": 1, "bad counts": 1, "sample": 1} {
		s, _ := ParseScript(cases[name], nil)
		op := 0
		for _, r := range s.Records {
			if r.Opaque {
				op++
			}
		}
		if op != n {
			t.Fatalf("%s: %d opaque records", name, op)
		}
	}
	for name, b := range map[string][]byte{
		"truncated header": {8, 0},
		"size too big":     {0x40, 0, 3, 0, 'a', 0, 0, 0},
		"size too small":   {2, 0, 3, 0},
	} {
		if _, err := ParseScript(b, nil); !errors.Is(err, ErrBadScript) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestScriptDecode(t *testing.T) {
	s, err := ParseScript(sampleScript(), nil)
	mustNil(t, err)
	r := s.Records
	if len(r) != 9 || r[0].Target != "../../proc/boot/libc.so" || r[0].Link != m("/usr/lib/ldqnx.so") ||
		r[1].Message != "hello\n" || r[2].Name != m("/bin/tool") || len(r[2].Args) != 3 || len(r[2].Env) != 2 ||
		r[3].Type != ScriptWaitfor || r[3].Checks != 50 || r[4].Type != ScriptReopen || r[4].Checks != 300 ||
		r[5].Policy != 2 || r[5].Priority != 10 || !r[7].Opaque || r[7].Type != ScriptExtschedAPS {
		t.Fatalf("%+v", r)
	}
	want := []string{
		"procmgr_symlink ../../proc/boot/libc.so " + m("/usr/lib/ldqnx.so"),
		"display_msg hello",
		m("PATH=/bin:/proc/boot LD_LIBRARY_PATH=/proc/boot /bin/tool -c /etc/tool.cfg &"),
		"waitfor /dev/ser1 5",
		"reopen /dev/ser1 30",
		"[+session pri=10r] ksh " + m("/etc/rc"),
	}
	for i, w := range want {
		if got := r[i].String(); got != w {
			t.Fatalf("record %d: %q, want %q", i, got, w)
		}
	}
	// Edited records re-encode with new sizes.
	r[2].Name = "/bin/a-much-longer-tool-name"
	r[2].Env = nil
	b, err := s.Encode()
	mustNil(t, err)
	s2, err := ParseScript(b, nil)
	mustNil(t, err)
	if s2.Records[2].Name != r[2].Name || len(s2.Records[2].Env) != 0 || s2.Records[8].Name != "tool" {
		t.Fatalf("%+v", s2.Records[2])
	}
	r[2].Args = []string{"bad\x00"}
	if _, err := s.Encode(); !errors.Is(err, ErrBadScript) || s.Bytes() != nil {
		t.Fatal("NUL in a string encoded")
	}
}

var binContent = []byte("\x7fELF\x00binary\x00")

func scriptEntries() []fxEntry {
	return []fxEntry{
		{path: "", kind: KindDir},
		{path: "bin", kind: KindDir},
		{path: "bin/sh", kind: KindFile, content: binContent},
		{path: "bin/tool", kind: KindFile, content: binContent},
		{path: "proc/boot", kind: KindDir},
		{path: "proc/boot/.script", kind: KindFile, content: sampleScript()},
		{path: "proc/boot/libc.so", kind: KindFile, content: binContent},
		{path: "etc", kind: KindDir},
		{path: "etc/start.sh", kind: KindFile, content: []byte(m("#!/bin/sh\r\n/bin/tool -c /etc/tool.cfg\r\nexport PATH=/bin:/proc/boot\n"))},
		{path: "etc/rc", kind: KindFile, content: []byte(m("echo start\n\"/bin/tool\" x\n"))},
		{path: "etc/tool.cfg", kind: KindFile, content: []byte(m("path=/bin/tool\n"))},
		{path: "etc/data", kind: KindFile, content: append([]byte(m("/bin/tool")), 0)},
	}
}

// scriptFx is a fixture whose header names the boot script.
func scriptFx(t *testing.T, e enc, comp testCompress, bare bool) *fxImage {
	return buildFx(e, scriptEntries(), fxOpts{comp: comp, bare: bare, validStartup: !bare, scriptPath: "proc/boot/.script"})
}

func scriptOf(t *testing.T, ed *Editor) (*Script, *Entry) {
	t.Helper()
	s, e, ok := ed.Script()
	if !ok {
		t.Fatal("no boot script")
	}
	return s, e
}

// reopen checks the output and returns a fresh editor on it.
func reopen(t *testing.T, fx *fxImage, ed *Editor) *Editor {
	t.Helper()
	out, err := ed.Bytes()
	mustNil(t, err)
	img := fx.parse(t, out)
	if c, ok := img.ImageChecksum(); ok && !c.Valid() {
		t.Fatal("image checksum")
	}
	ed2, err := NewEditor(img)
	mustNil(t, err)
	return ed2
}

func fileOf(t *testing.T, ed *Editor, p string) string {
	t.Helper()
	b, err := ed.ReadFile(p)
	mustNil(t, err)
	return string(b)
}

func TestRenameExScript(t *testing.T) {
	for _, e := range encs {
		for _, v := range []struct {
			comp testCompress
			bare bool
		}{{tcNone, true}, {tcNone, false}, {tcLzo, false}} {
			fx := scriptFx(t, e, v.comp, v.bare)
			ed := fx.editor(t)
			orig, _ := ed.Bytes()
			s0, se := scriptOf(t, ed)
			ino := se.Ino

			// Dry run reports and changes nothing.
			refs, err := ed.RenameEx("bin/tool", "tool2", RenameOptions{UpdateScript: true, DryRun: true})
			mustNil(t, err)
			if now, _ := ed.Bytes(); !bytes.Equal(now, orig) || len(refs) == 0 {
				t.Fatalf("dry run changed the image or found nothing: %+v", refs)
			}

			refs, err = ed.RenameEx("bin/tool", "a-longer-tool", RenameOptions{UpdateScript: true})
			mustNil(t, err)
			ed = reopen(t, fx, ed)
			s1, se1 := scriptOf(t, ed)
			if se1.Ino != ino || s1.Records[2].Name != m("/bin/a-longer-tool") || s1.Records[8].Name != "tool" ||
				s1.Records[2].Args[2] != m("/etc/tool.cfg") || len(s1.Bytes()) <= len(s0.Bytes()) {
				t.Fatalf("%s", s1)
			}
			for i := range s0.Records {
				if i != 2 && s0.Records[i].String() != s1.Records[i].String() {
					t.Fatalf("record %d changed", i)
				}
			}
			var exact, bare int
			for _, r := range refs {
				if r.Exact && r.Applied {
					exact++
				}
				if !r.Exact && !r.Applied && r.New == "" {
					bare++
				}
			}
			if exact != 1 || bare != 3 { // name; two argv[0] and bare "tool"
				t.Fatalf("refs %+v", refs)
			}
			if fileOf(t, ed, "etc/start.sh") != string(scriptEntries()[8].content) {
				t.Fatal("text file changed without UpdateTextFiles")
			}

			// Shrinks back; text files too.
			_, err = ed.MoveEx("bin/a-longer-tool", "bin/t", RenameOptions{UpdateScript: true, UpdateTextFiles: true})
			mustNil(t, err)
			ed = reopen(t, fx, ed)
			s2, _ := scriptOf(t, ed)
			if s2.Records[2].Name != m("/bin/t") || len(s2.Bytes()) >= len(s0.Bytes()) {
				t.Fatalf("%s", s2)
			}
			// Old tokens no longer match: nothing to rewrite.
			if got := fileOf(t, ed, "etc/start.sh"); got != string(scriptEntries()[8].content) {
				t.Fatalf("start.sh %q", got)
			}

			// Directory move, including the script itself.
			refs, err = ed.MoveEx("proc/boot", "proc/b2", RenameOptions{UpdateScript: true, UpdateTextFiles: true})
			mustNil(t, err)
			ed = reopen(t, fx, ed)
			s3, se3 := scriptOf(t, ed)
			if se3.Path != "proc/b2/.script" || se3.Ino != ino {
				t.Fatalf("script entry %s", se3.Path)
			}
			r := s3.Records
			if r[0].Target != "../../proc/b2/libc.so" || r[0].Link != m("/usr/lib/ldqnx.so") ||
				r[2].Env[0] != m("PATH=/bin:/proc/b2") || r[2].Env[1] != m("LD_LIBRARY_PATH=/proc/b2") {
				t.Fatalf("%s", s3)
			}
			if got := fileOf(t, ed, "etc/start.sh"); got != m("#!/bin/sh\r\n/bin/tool -c /etc/tool.cfg\r\nexport PATH=/bin:/proc/b2\n") {
				t.Fatalf("start.sh %q", got)
			}
			if len(refs) != 4 {
				t.Fatalf("refs %+v", refs)
			}
		}
	}
}

func TestMoveExTextFiles(t *testing.T) {
	fx := scriptFx(t, eLE, tcNone, true)
	ed := fx.editor(t)
	found := ed.FindPathRefs("bin")
	files := map[string]int{}
	for _, r := range found {
		files[r.File]++
		if r.New != "" || r.Applied {
			t.Fatalf("FindPathRefs rewrote: %+v", r)
		}
	}
	// tool.cfg is no script; data has NUL bytes.
	if files["etc/start.sh"] != 2 || files["etc/rc"] != 1 || files["etc/tool.cfg"] != 0 || files["etc/data"] != 0 {
		t.Fatalf("%v", files)
	}
	refs, err := ed.MoveEx("bin", "usr/bin", RenameOptions{UpdateTextFiles: true})
	if err == nil {
		t.Fatal("moved under a missing parent")
	}
	_, err = ed.Mkdir("usr", nil)
	mustNil(t, err)
	refs, err = ed.MoveEx("bin", "usr/bin", RenameOptions{UpdateTextFiles: true})
	mustNil(t, err)
	ed = reopen(t, fx, ed)
	if got := fileOf(t, ed, "etc/start.sh"); got != m("#!/bin/sh\r\n/usr/bin/tool -c /etc/tool.cfg\r\nexport PATH=/usr/bin:/proc/boot\n") {
		t.Fatalf("start.sh %q", got)
	}
	if got := fileOf(t, ed, "etc/rc"); got != m("echo start\n\"/usr/bin/tool\" x\n") {
		t.Fatalf("rc %q", got)
	}
	if got := fileOf(t, ed, "etc/tool.cfg"); got != m("path=/bin/tool\n") {
		t.Fatal("tool.cfg changed")
	}
	s, _ := scriptOf(t, ed)
	if s.Records[2].Name != m("/bin/tool") {
		t.Fatal("script changed without UpdateScript")
	}
	n := 0
	for _, r := range refs {
		if r.Applied {
			n++
			if r.Field != "line" {
				t.Fatalf("%+v", r)
			}
		}
	}
	if n != 3 {
		t.Fatalf("%+v", refs)
	}
}

func TestMoveExRollback(t *testing.T) {
	big := extRec(0, 0, 0, "/bin/x", []string{"x"}, []string{"L=" + strings.Repeat(m("/bin/tool:"), 5000)})
	ents := scriptEntries()
	ents[5].content = append(append(sampleScript()[:len(sampleScript())-4], big...), 0, 0, 0, 0)
	fx := buildFx(eLE, ents, fxOpts{bare: true, scriptPath: "proc/boot/.script"})
	ed := fx.editor(t)
	before, _ := ed.Bytes()
	_, err := ed.RenameEx("bin/tool", "tool-with-a-long-name", RenameOptions{UpdateScript: true, UpdateTextFiles: true})
	if !errors.Is(err, ErrBadScript) {
		t.Fatalf("oversized record: %v", err)
	}
	if after, _ := ed.Bytes(); !bytes.Equal(after, before) {
		t.Fatal("failed rename not rolled back")
	}
	if _, ok := ed.Lookup("bin/tool"); !ok {
		t.Fatal("entry moved")
	}
	// Plain Rename keeps today's behaviour.
	mustNil(t, ed.Rename("bin/tool", "t2"))
	s, _ := scriptOf(t, ed)
	if s.Records[2].Name != m("/bin/tool") {
		t.Fatal("Rename rewrote the script")
	}
}

func TestRenameScriptItself(t *testing.T) {
	fx := scriptFx(t, eBE, tcNone, true)
	ed := fx.editor(t)
	_, err := ed.RenameEx("proc/boot/.script", "boot.script", RenameOptions{UpdateScript: true})
	mustNil(t, err)
	ed = reopen(t, fx, ed)
	if _, e := scriptOf(t, ed); e.Path != "proc/boot/boot.script" {
		t.Fatal(e.Path)
	}
}

func TestScriptNone(t *testing.T) {
	fx := buildFx(eLE, scriptEntries(), fxOpts{bare: true})
	ed := fx.editor(t)
	if _, _, ok := ed.Script(); ok {
		t.Fatal("script without script_ino")
	}
	refs, err := ed.RenameEx("bin/tool", "t", RenameOptions{UpdateScript: true})
	mustNil(t, err)
	for _, r := range refs {
		if r.Field != "line" {
			t.Fatalf("%+v", r)
		}
	}
}
