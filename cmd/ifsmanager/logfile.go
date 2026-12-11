package main

import (
	"os"
	"path/filepath"
)

// logLimit — размер журнала, после которого он начинается заново.
const logLimit = 1 << 20

// OpenLogFile открывает журнал; больше logLimit — в .old и заново.
func OpenLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Size() > logLimit {
		_ = os.Remove(path + ".old")
		_ = os.Rename(path, path+".old")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}
