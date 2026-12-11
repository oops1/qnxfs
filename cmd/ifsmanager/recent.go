package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DirKind — вид файлового диалога для памяти каталога.
type DirKind int

// Виды диалогов.
const (
	DirImage DirKind = iota
	DirExtract
	DirReplace
	DirAdd
)

// maxRecent — длина списка недавних файлов.
const maxRecent = 8

func (c *Config) dirRef(k DirKind) *string {
	switch k {
	case DirExtract:
		return &c.LastExtractDir
	case DirReplace:
		return &c.LastReplaceDir
	case DirAdd:
		return &c.LastAddDir
	}
	return &c.LastImageDir
}

func isDir(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// StartDir — начальный каталог диалога вида k.
// Порядок: свой, остальные, каталог открытого образа, "".
func (c *Config) StartDir(k DirKind, docPath string) string {
	order := []DirKind{k}
	for _, o := range []DirKind{DirImage, DirExtract, DirReplace, DirAdd} {
		if o != k {
			order = append(order, o)
		}
	}
	for _, o := range order {
		if d := *c.dirRef(o); isDir(d) {
			return d
		}
	}
	if docPath != "" {
		if d := filepath.Dir(docPath); isDir(d) {
			return d
		}
	}
	return ""
}

// RememberDir запоминает каталог диалога вида k.
func (c *Config) RememberDir(k DirKind, dir string) {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	*c.dirRef(k) = dir
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// AddRecent ставит путь первым в список недавних.
func (c *Config) AddRecent(path string) {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	out := []string{path}
	for _, p := range c.Recent {
		if !samePath(p, path) && len(out) < maxRecent {
			out = append(out, p)
		}
	}
	c.Recent = out
}

// RecentFiles — существующие недавние файлы.
func (c *Config) RecentFiles() []string {
	var out []string
	for _, p := range c.Recent {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			out = append(out, p)
		}
	}
	return out
}
