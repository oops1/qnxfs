package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// ErrUnsafePath — путь записи нельзя извлечь.
var ErrUnsafePath error = unsafePathError{}

type unsafePathError struct{}

func (unsafePathError) Error() string { return T("err.unsafe") }

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeComponent заменяет недопустимые в Windows символы.
func SanitizeComponent(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20, r == 0x7f, strings.ContainsRune(`<>:"|?*\`, r), r == '�':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), ". ")
	if out == "" {
		out = "_"
	}
	stem := strings.ToUpper(out)
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if reservedNames[stem] {
		out = "_" + out
	}
	return out
}

// SanitizePath превращает путь записи в относительный локальный путь.
func SanitizePath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return "", Errf("err.abs", ErrUnsafePath, p)
	}
	if len(p) >= 2 && p[1] == ':' {
		return "", Errf("err.drive", ErrUnsafePath, p)
	}
	var parts []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
			continue
		case "..":
			return "", Errf("err.dotdot", ErrUnsafePath, p)
		}
		parts = append(parts, SanitizeComponent(s))
	}
	return filepath.Join(parts...), nil
}

// ExtractStats — итог извлечения.
type ExtractStats struct {
	Files, Dirs      int
	Skipped          int // ссылки и устройства
	Rejected         int // небезопасные пути
	Failed           int
	Renamed          int // duplicate paths saved with a suffix
	Bytes            int64
	FirstErr         error
	RejectedExamples []string
}

// FileReader отдаёт содержимое файловой записи.
type FileReader func(e *qnxifs.Entry) ([]byte, error)

// ExtractAll извлекает все записи в каталог dest.
func ExtractAll(entries []qnxifs.Entry, read FileReader, dest string) (ExtractStats, error) {
	var st ExtractStats
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return st, err
	}
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return st, err
	}
	fail := func(err error) {
		st.Failed++
		if st.FirstErr == nil {
			st.FirstErr = err
		}
	}
	written := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		rel, err := SanitizePath(e.Path)
		if err != nil {
			st.Rejected++
			if len(st.RejectedExamples) < 5 {
				st.RejectedExamples = append(st.RejectedExamples, e.Path)
			}
			continue
		}
		target := filepath.Join(absDest, rel)
		if r, err := filepath.Rel(absDest, target); err != nil || strings.HasPrefix(r, "..") {
			st.Rejected++
			continue
		}
		switch e.Kind {
		case qnxifs.KindDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				fail(err)
				continue
			}
			if rel != "" {
				st.Dirs++
			}
		case qnxifs.KindFile:
			data, err := read(e)
			if err != nil {
				fail(err)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				fail(err)
				continue
			}
			if written[strings.ToLower(target)] {
				target = freeName(target, written)
				st.Renamed++
			}
			written[strings.ToLower(target)] = true
			if err := os.WriteFile(target, data, 0o644); err != nil {
				fail(err)
				continue
			}
			st.Files++
			st.Bytes += int64(len(data))
		default:
			st.Skipped++
		}
	}
	return st, nil
}

// freeName: "name (2).ext" not yet written.
func freeName(target string, written map[string]bool) string {
	ext := filepath.Ext(target)
	base := strings.TrimSuffix(target, ext)
	for i := 2; ; i++ {
		c := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if !written[strings.ToLower(c)] {
			return c
		}
	}
}
