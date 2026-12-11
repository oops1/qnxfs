package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// BackupPath — имя резервной копии.
func BackupPath(path string) string { return path + ".bak" }

// WriteAtomic пишет во временный файл рядом и переименовывает.
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// SaveImage сохраняет образ; backup — разовая копия оригинала.
// Возвращает true, если копия создана сейчас.
func SaveImage(path string, data []byte, backup bool) (bool, error) {
	made := false
	if backup {
		bak := BackupPath(path)
		_, err := os.Stat(bak)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			orig, rerr := os.ReadFile(path)
			switch {
			case rerr == nil:
				if err := WriteAtomic(bak, orig); err != nil {
					return false, err
				}
				made = true
			case !errors.Is(rerr, fs.ErrNotExist):
				return false, rerr
			}
		case err != nil:
			return false, err
		}
	}
	return made, WriteAtomic(path, data)
}
