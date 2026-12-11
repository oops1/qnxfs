package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// KindName — название типа записи на текущем языке.
func KindName(k qnxifs.EntryKind) string { return T(kindKey(k)) }

func kindKey(k qnxifs.EntryKind) string {
	switch k {
	case qnxifs.KindDir:
		return "kind.dir"
	case qnxifs.KindFile:
		return "kind.file"
	case qnxifs.KindSymlink:
		return "kind.symlink"
	case qnxifs.KindChar:
		return "kind.char"
	case qnxifs.KindBlock:
		return "kind.block"
	case qnxifs.KindFifo:
		return "kind.fifo"
	case qnxifs.KindNamed:
		return "kind.named"
	case qnxifs.KindSocket:
		return "kind.socket"
	}
	return "kind.unknown"
}

// typeChar — первая буква в стиле ls -l.
func typeChar(mode uint32) byte {
	switch mode & qnxifs.SIfmt {
	case qnxifs.SIfdir:
		return 'd'
	case qnxifs.SIflnk:
		return 'l'
	case qnxifs.SIfchr:
		return 'c'
	case qnxifs.SIfblk:
		return 'b'
	case qnxifs.SIfifo:
		return 'p'
	case qnxifs.SIfsock:
		return 's'
	case qnxifs.SIfnam:
		return 'n'
	}
	return '-'
}

// RwxString — права в виде "-rwxr-xr-x".
func RwxString(mode uint32) string {
	b := []byte("----------")
	b[0] = typeChar(mode)
	const rwx = "rwx"
	for i := 0; i < 9; i++ {
		if mode&(1<<(8-i)) != 0 {
			b[1+i] = rwx[i%3]
		}
	}
	special := func(pos int, bit uint32, set, unset byte) {
		if mode&bit == 0 {
			return
		}
		if b[pos] == '-' {
			b[pos] = unset
		} else {
			b[pos] = set
		}
	}
	special(3, 0o4000, 's', 'S')
	special(6, 0o2000, 's', 'S')
	special(9, 0o1000, 't', 'T')
	return string(b)
}

// FormatMode — "0755 -rwxr-xr-x".
func FormatMode(mode uint32) string {
	return fmt.Sprintf("%04o %s", mode&0o7777, RwxString(mode))
}

// FormatSize — число с разделителями разрядов.
func FormatSize(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// HumanSize — "1,5 КиБ" / "1.5 KiB".
func HumanSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d %s", n, T("unit.B"))
	}
	units := []string{T("unit.KiB"), T("unit.MiB"), T("unit.GiB")}
	v := float64(n)
	u := -1
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	s := fmt.Sprintf("%.1f %s", v, units[u])
	if CurrentLang() == LangRU {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

// FormatTime — mtime в местном времени.
func FormatTime(mtime uint32, loc *time.Location) string {
	if mtime == 0 {
		return "—"
	}
	return time.Unix(int64(mtime), 0).In(loc).Format("2006-01-02 15:04:05")
}

// FormatHex — смещение в шестнадцатеричном виде.
func FormatHex(v int) string { return fmt.Sprintf("0x%X", v) }

// Preview limits.
const (
	HexPreviewLimit  = 64 << 10
	TextPreviewLimit = 1 << 20
)

// IsText — похоже ли содержимое на текст UTF-8.
func IsText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	ctrl := 0
	for _, c := range data {
		if c == 0 {
			return false
		}
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' && c != '\f' && c != 0x1b {
			ctrl++
		}
	}
	return ctrl*100 <= len(data)
}

// Preview — текст для просмотрщика и пометка об усечении.
func Preview(data []byte) (body string, isText bool, note string) {
	probe := data
	if len(probe) > TextPreviewLimit {
		cut := TextPreviewLimit
		for cut > 0 && !utf8.RuneStart(data[cut]) { // не резать руну
			cut--
		}
		probe = probe[:cut]
	}
	if len(data) == 0 {
		return "", true, T("prev.empty")
	}
	if IsText(probe) {
		if len(probe) < len(data) {
			note = Tf("prev.textCut", FormatSize(len(probe)), FormatSize(len(data)))
		}
		return strings.ReplaceAll(string(probe), "\r\n", "\n"), true, note
	}
	shown := data
	if len(shown) > HexPreviewLimit {
		shown = shown[:HexPreviewLimit]
		note = Tf("prev.hexCut", FormatSize(len(data)))
	}
	return HexDump(shown, 0), false, note
}

// HexDump — классический дамп: смещение, 16 байт, ASCII.
func HexDump(data []byte, base int) string {
	const hexd = "0123456789abcdef"
	var b strings.Builder
	b.Grow(len(data)/16*78 + 78)
	for off := 0; off < len(data); off += 16 {
		line := data[off:min(off+16, len(data))]
		fmt.Fprintf(&b, "%08x  ", base+off)
		for i := 0; i < 16; i++ {
			if i < len(line) {
				b.WriteByte(hexd[line[i]>>4])
				b.WriteByte(hexd[line[i]&15])
				b.WriteByte(' ')
			} else {
				b.WriteString("   ")
			}
			if i == 7 {
				b.WriteByte(' ')
			}
		}
		b.WriteString(" |")
		for _, c := range line {
			if c >= 0x20 && c < 0x7f {
				b.WriteByte(c)
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteString("|\n")
	}
	return b.String()
}

// IsTextHead — IsText для начала файла (обрезанная руна не мешает).
func IsTextHead(head []byte) bool {
	for i := 0; i < 3 && len(head) > 0 && !utf8.Valid(head); i++ {
		head = head[:len(head)-1]
	}
	return len(head) > 0 && IsText(head)
}
