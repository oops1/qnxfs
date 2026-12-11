package ifs

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"
)

// PathRef is one reference to an image path in a script.
type PathRef struct {
	File    string // entry path of the file holding the reference
	Record  int    // boot script record index, or 1-based line
	Field   string // name, argv[i], env[i], path, target or line
	Old     string // whole field or line
	New     string // after the rename; empty when not rewritten
	Exact   bool   // whole-token path match; false: bare name only
	Applied bool   // written to the image
}

// RenameOptions select which references RenameEx and MoveEx update.
type RenameOptions struct {
	UpdateScript    bool // the compiled boot script
	UpdateTextFiles bool // shell scripts inside the image
	DryRun          bool // change nothing, report only
}

// scriptShells start a text file named as their argument.
var scriptShells = map[string]bool{"sh": true, "ksh": true, "esh": true, "fesh": true, "bash": true}

const maxTextScript = 1 << 20

// absPath is the runtime path of an entry under the mountpoint.
func (ed *Editor) absPath(p string) string {
	m := strings.TrimRight(ed.view.Header.Mountpoint, "/")
	if p == "" {
		return m + "/"
	}
	return m + "/" + p
}

// pathDelims split tokens in arguments, env values and lines.
func pathDelim(c byte) bool { return strings.IndexByte(" \t\"':=,;", c) >= 0 }

// matchPath reports whether s is old or below it, and the rewrite.
func matchPath(s, old, new string) (string, bool) {
	switch {
	case s == old:
		return new, true
	case strings.HasPrefix(s, old+"/"):
		return new + s[len(old):], true
	}
	return s, false
}

// rewriteTokens replaces whole path tokens of s.
func rewriteTokens(s, old, new string) (string, bool) {
	var b strings.Builder
	found := false
	for i := 0; i < len(s); {
		if pathDelim(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && !pathDelim(s[j]) {
			j++
		}
		t, ok := matchPath(s[i:j], old, new)
		found = found || ok
		b.WriteString(t)
		i = j
	}
	return b.String(), found
}

// relPath expresses target relative to dir; both are absolute.
func relPath(dir, target string) string {
	d := strings.Split(strings.Trim(path.Clean(dir), "/"), "/")
	t := strings.Split(strings.Trim(path.Clean(target), "/"), "/")
	if d[0] == "" {
		d = nil
	}
	n := 0
	for n < len(d) && n < len(t) && d[n] == t[n] {
		n++
	}
	return strings.Repeat("../", len(d)-n) + strings.Join(t[n:], "/")
}

// relTarget keeps a "../" prefix that climbs to the root.
func relTarget(orig, dir, abs string) string {
	ups := 0
	for strings.HasPrefix(orig[3*ups:], "../") {
		ups++
	}
	if ups > 0 && path.Join(append([]string{dir}, strings.Split(strings.Repeat("../", ups), "/")...)...) == "/" {
		return strings.Repeat("../", ups) + strings.TrimPrefix(abs, "/")
	}
	return relPath(dir, abs)
}

// renamePlan holds the references of one move.
type renamePlan struct {
	refs   []PathRef
	script *Script // rewritten, if any exact reference
	text   map[uint32][]byte
}

// scriptRefs finds references in the boot script; new "" reports.
func (ed *Editor) scriptRefs(s *Script, file, old, new string, isDir bool, pl *renamePlan) {
	var out *Script
	if new != "" {
		out = &Script{Records: append([]ScriptRecord(nil), s.Records...), Trailer: s.Trailer}
	}
	add := func(i int, field, before, after string, exact bool, set func(r *ScriptRecord, v string)) {
		r := PathRef{File: file, Record: i, Field: field, Old: before, Exact: exact}
		if exact && new != "" {
			r.New = after
			rec := &out.Records[i]
			rec.Args = append([]string(nil), rec.Args...)
			rec.Env = append([]string(nil), rec.Env...)
			set(rec, after)
			pl.script = out
		}
		pl.refs = append(pl.refs, r)
	}
	base := baseName(old)
	for i := range s.Records {
		r := &s.Records[i]
		if r.Opaque {
			continue
		}
		switch r.Type {
		case ScriptExternal:
			if strings.Contains(r.Name, "/") {
				if v, ok := matchPath(r.Name, old, new); ok {
					add(i, "name", r.Name, v, true, func(r *ScriptRecord, v string) { r.Name = v })
				}
			} else if !isDir && r.Name == base || isDir && ed.lookup(strings.TrimPrefix(path.Join(old, r.Name), ed.absPath(""))) != nil {
				add(i, "name", r.Name, "", false, nil)
			}
			for k, a := range r.Args {
				if k == 0 && a == base && !isDir {
					add(i, "argv[0]", a, "", false, nil)
					continue
				}
				if v, ok := rewriteTokens(a, old, new); ok {
					k := k
					add(i, fmt.Sprintf("argv[%d]", k), a, v, true, func(r *ScriptRecord, v string) { r.Args[k] = v })
				}
			}
			for k, e := range r.Env {
				if v, ok := rewriteTokens(e, old, new); ok {
					k := k
					add(i, fmt.Sprintf("env[%d]", k), e, v, true, func(r *ScriptRecord, v string) { r.Env[k] = v })
				}
			}
		case ScriptWaitfor, ScriptReopen:
			if v, ok := matchPath(r.Path, old, new); ok {
				add(i, "path", r.Path, v, true, func(r *ScriptRecord, v string) { r.Path = v })
			}
		case ScriptProcmgrSymlink:
			t := r.Target
			rel := !strings.HasPrefix(t, "/")
			if rel {
				t = path.Join(path.Dir(r.Link), t)
			}
			if v, ok := matchPath(t, old, new); ok {
				if rel && new != "" {
					v = relTarget(r.Target, path.Dir(r.Link), v)
				}
				add(i, "target", r.Target, v, true, func(r *ScriptRecord, v string) { r.Target = v })
			}
			// The link names a new path, not an entry.
			if _, ok := matchPath(r.Link, old, new); ok {
				add(i, "link", r.Link, "", false, nil)
			}
		}
	}
}

// isTextScript applies the text script rule to one file.
func isTextScript(p string, b []byte, named bool) bool {
	if len(b) == 0 || len(b) > maxTextScript || bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	return named || bytes.HasPrefix(b, []byte("#!")) || strings.HasSuffix(p, ".sh") || strings.HasSuffix(p, ".ksh")
}

// shellArgs are image paths the boot script runs with a shell.
func shellArgs(s *Script) map[string]bool {
	m := map[string]bool{}
	if s == nil {
		return m
	}
	for _, r := range s.Records {
		if r.Opaque || r.Type != ScriptExternal || !scriptShells[baseName(r.Name)] {
			continue
		}
		for _, a := range r.Args[min(1, len(r.Args)):] {
			if !strings.HasPrefix(a, "-") {
				m[a] = true
				break
			}
		}
	}
	return m
}

// textRefs finds references in text scripts; new "" reports.
func (ed *Editor) textRefs(s *Script, old, new string, pl *renamePlan) {
	named := shellArgs(s)
	se := ed.scriptEntry()
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind != KindFile || e == se || e.Ino&InoProcessed != 0 {
			continue
		}
		b, ok := ed.view.FileBytes(e)
		if !ok || !isTextScript(e.Path, b, named[ed.absPath(e.Path)]) {
			continue
		}
		var out bytes.Buffer
		changed := false
		for n, line := range bytes.SplitAfter(b, []byte("\n")) {
			body := bytes.TrimRight(line, "\r\n")
			eol := line[len(body):]
			v, ok := rewriteTokens(string(body), old, new)
			if ok {
				r := PathRef{File: e.Path, Record: n + 1, Field: "line", Old: string(body), Exact: true}
				if new != "" {
					r.New, changed = v, true
				}
				pl.refs = append(pl.refs, r)
			}
			out.WriteString(v)
			out.Write(eol)
		}
		if changed {
			pl.text[e.Ino&inoNumberMask] = out.Bytes()
		}
	}
}

func (ed *Editor) planRefs(src, dst string, text bool) *renamePlan {
	pl := &renamePlan{text: map[uint32][]byte{}}
	isDir, _ := ed.stat(src)
	old, new := ed.absPath(src), ""
	if dst != "" {
		new = ed.absPath(dst)
	}
	s, se, ok := ed.Script()
	if ok {
		ed.scriptRefs(s, se.Path, old, new, isDir, pl)
	}
	if text {
		ed.textRefs(s, old, new, pl)
	}
	return pl
}

// FindPathRefs lists boot script and text script references to an
// entry or anything under it. Bare names are listed as inexact.
func (ed *Editor) FindPathRefs(p string) []PathRef {
	return ed.planRefs(strings.Trim(p, "/"), "", true).refs
}

// RenameEx is Rename that can update references to the entry.
func (ed *Editor) RenameEx(p, newName string, o RenameOptions) ([]PathRef, error) {
	if !validName(newName) {
		return nil, fmt.Errorf("%w: %q", ErrBadName, newName)
	}
	src := strings.Trim(p, "/")
	dir := ""
	if i := strings.LastIndexByte(src, '/'); i >= 0 {
		dir = src[:i]
	}
	return ed.MoveEx(src, joinPath(dir, newName), o)
}

var errDryRun = errors.New("dry run")

// MoveEx is Move that can update references to the entry.
//
// Exact references (whole path tokens) are rewritten in the boot
// script with UpdateScript and in text scripts with UpdateTextFiles;
// bare names are reported only. The move and all rewrites are one
// batch: on failure nothing changes. With DryRun the batch is
// checked and undone. The result lists every reference found.
func (ed *Editor) MoveEx(p, newPath string, o RenameOptions) ([]PathRef, error) {
	src, dst := strings.Trim(p, "/"), strings.Trim(newPath, "/")
	if src == "" {
		return nil, ErrInvalidMove
	}
	if _, exists := ed.stat(src); !exists {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, src)
	}
	pl := ed.planRefs(src, dst, o.UpdateTextFiles)
	if o.DryRun && ed.batch != nil {
		return pl.refs, nil
	}
	var scriptIno uint32
	if se := ed.scriptEntry(); se != nil {
		scriptIno = se.Ino & inoNumberMask
	}
	err := ed.Batch(func() error {
		if err := ed.Move(src, dst); err != nil {
			return err
		}
		if o.UpdateScript && pl.script != nil {
			b, err := pl.script.Encode()
			if err != nil {
				return err
			}
			if err := ed.replaceIno(scriptIno, b); err != nil {
				return err
			}
		}
		if o.UpdateTextFiles {
			for ino, b := range pl.text {
				if err := ed.replaceIno(ino, b); err != nil {
					return err
				}
			}
		}
		if o.DryRun {
			return errDryRun
		}
		return nil
	})
	if err != nil && err != errDryRun {
		return pl.refs, err
	}
	if !o.DryRun {
		for i := range pl.refs {
			r := &pl.refs[i]
			r.Applied = r.New != "" && (r.Field == "line" && o.UpdateTextFiles || r.Field != "line" && o.UpdateScript)
		}
	}
	return pl.refs, nil
}

// replaceIno replaces the content of the file with an inode number.
func (ed *Editor) replaceIno(ino uint32, b []byte) error {
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind == KindFile && e.Ino&inoNumberMask == ino {
			_, err := ed.Replace(e.Path, b)
			return err
		}
	}
	return fmt.Errorf("%w: inode %d", ErrNotFound, ino)
}
