package main

import (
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

// ScriptMentions — строки сценария с путём p (до 5) и их число.
func (d *Document) ScriptMentions(p string) (lines []string, total int) {
	p = strings.Trim(p, "/")
	e := d.scriptEntry()
	if p == "" || e == nil {
		return nil, 0
	}
	data, err := d.ReadEntry(e)
	if err != nil {
		return nil, 0
	}
	for _, l := range strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' || r == 0 || r == '\r' }) {
		if !mentions(l, p) {
			continue
		}
		total++
		if len(lines) < 5 {
			lines = append(lines, printable(strings.TrimSpace(l)))
		}
	}
	return lines, total
}

// mentions: p в строке как целый путь или его начало.
func mentions(line, p string) bool {
	for i := 0; ; {
		j := strings.Index(line[i:], p)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || strings.ContainsRune("/ \t\"'=:,;[]{}()", rune(line[j-1]))
		k := j + len(p)
		after := k == len(line) || !isNameByte(line[k])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isNameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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
