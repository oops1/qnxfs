package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Config — сохраняемые настройки.
type Config struct {
	Theme  string `json:"theme,omitempty"` // system, light, dark
	Lang   string `json:"lang,omitempty"`  // ru, en
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`

	LastImageDir   string   `json:"lastImageDir,omitempty"`
	LastExtractDir string   `json:"lastExtractDir,omitempty"`
	LastReplaceDir string   `json:"lastReplaceDir,omitempty"`
	LastAddDir     string   `json:"lastAddDir,omitempty"`
	Recent         []string `json:"recent,omitempty"`

	ELFMode         string `json:"elfMode,omitempty"`         // raw, process, auto
	UpdateScript    *bool  `json:"updateScript,omitempty"`    // nil: on when exact refs
	UpdateTextFiles *bool  `json:"updateTextFiles,omitempty"` // nil: off
}

// ConfigDir — каталог настроек приложения.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ifsmanager"), nil
}

// DefaultConfigPath — путь к config.json.
func DefaultConfigPath() string {
	dir, err := ConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "config.json")
}

// LoadConfig читает настройки; нет файла — пустые.
func LoadConfig(path string) (Config, error) {
	var c Config
	if path == "" {
		return c, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(data, &c)
	return c, err
}

// SaveConfig пишет настройки атомарно.
func SaveConfig(path string, c Config) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(path, append(data, '\n'))
}

// ThemeMode — выбор темы.
type ThemeMode string

const (
	ThemeSystem ThemeMode = "system"
	ThemeLight  ThemeMode = "light"
	ThemeDark   ThemeMode = "dark"
)

// ParseTheme разбирает значение флага или конфига.
func ParseTheme(s string) (ThemeMode, bool) {
	switch m := ThemeMode(s); m {
	case ThemeSystem, ThemeLight, ThemeDark:
		return m, true
	}
	return ThemeSystem, false
}
