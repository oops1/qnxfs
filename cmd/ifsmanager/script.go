package main

import (
	"encoding/binary"
	"strings"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// scriptEntry — загрузочный сценарий из script_ino или nil.
func (d *Document) scriptEntry() *qnxifs.Entry {
	if d.IsEFS() || d.img == nil || d.img.Header.ScriptIno == 0 {
		return nil
	}
	ino := d.img.Header.ScriptIno & 0x0fffffff
	for i := range d.img.Entries {
		e := &d.img.Entries[i]
		if e.Kind == qnxifs.KindFile && e.Ino&0x0fffffff == ino {
			return e
		}
	}
	return nil
}

// BootScript — разобранный загрузочный сценарий образа.
func (d *Document) BootScript() (*qnxifs.Script, *qnxifs.Entry, error) {
	e := d.scriptEntry()
	if e == nil {
		return nil, nil, qnxifs.ErrNotFound
	}
	data, err := d.ReadEntry(e)
	if err != nil {
		return nil, e, err
	}
	s, err := parseScript(data, d.img.Endian)
	return s, e, err
}

// parseScript разбирает сценарий в порядке байтов образа.
func parseScript(data []byte, en qnxifs.Endian) (*qnxifs.Script, error) {
	var o binary.ByteOrder = binary.LittleEndian
	if en == qnxifs.BigEndian {
		o = binary.BigEndian
	}
	return qnxifs.ParseScript(data, o)
}

// isScriptEntry — e это загрузочный сценарий.
func (d *Document) isScriptEntry(e *qnxifs.Entry) bool {
	s := d.scriptEntry()
	return s != nil && e != nil && s.Path == e.Path && s.Ino == e.Ino
}

// PlanMove — ссылки на путь и их новый вид, без правки.
func (d *Document) PlanMove(n *Node, newPath string) []qnxifs.PathRef {
	if d.IsEFS() || d.ed == nil || n == nil {
		return nil
	}
	p, err := d.entryPath(n)
	if err != nil || strings.Trim(newPath, "/") == strings.Trim(p, "/") {
		return nil
	}
	refs, err := d.ed.MoveEx(p, newPath, qnxifs.RenameOptions{UpdateTextFiles: true, DryRun: true})
	if err != nil {
		return nil
	}
	return refs
}

// PathRefs — ссылки сценариев на запись и всё под ней.
func (d *Document) PathRefs(n *Node) []qnxifs.PathRef {
	if d.IsEFS() || d.ed == nil || n == nil {
		return nil
	}
	p, err := d.entryPath(n)
	if err != nil || p == "" {
		return nil
	}
	return d.ed.FindPathRefs(p)
}

// refCounts — обновлено и не обновлено.
func refCounts(refs []qnxifs.PathRef) (done, left int) {
	for _, r := range refs {
		if r.Applied {
			done++
		} else {
			left++
		}
	}
	return done, left
}

// refLine — одна ссылка для списка.
func refLine(r qnxifs.PathRef) string {
	where := Tf("refs.record", r.Record+1)
	if r.Field == "line" {
		where = Tf("refs.line", r.Record)
	}
	s := Tf("refs.item", DisplayPath(r.File), where, r.Field, printable(r.Old))
	switch {
	case !r.Exact:
		s += " — " + T("refs.inexact")
	case r.New != "":
		s += " → " + printable(r.New)
		if r.Applied {
			s += " (" + T("refs.applied") + ")"
		}
	}
	return s
}

func refLines(refs []qnxifs.PathRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = refLine(r)
	}
	return out
}

// printable заменяет управляющие байты точками.
func printable(s string) string {
	b := []rune(s)
	for i, c := range b {
		if c < 0x20 || c == 0x7f || c == 0xfffd {
			b[i] = '.'
		}
	}
	if len(b) > 160 {
		return string(b[:160]) + "…"
	}
	return string(b)
}
