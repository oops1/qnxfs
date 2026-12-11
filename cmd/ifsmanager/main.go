// IFS Manager — файловый менеджер образов QNX IFS и EFS.
//
//	ifsmanager [-lang ru|en] [-theme system|light|dark] [-format auto|ifs|efs] [-log-level L] [-image N] [-shot DIR] [-shot-size WxH] [образ]
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/window"
)

const winW, winH = 1200, 760

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	err := l.UnmarshalText([]byte(s))
	return l, err
}

// fatal сообщает об ошибке запуска и завершает процесс.
func fatal(console bool, msg string) {
	if console {
		fmt.Fprintln(os.Stderr, msg)
	} else {
		fatalBox(T("fatal.title"), msg)
	}
	os.Exit(2)
}

func main() {
	console := setupConsole()

	cfgPath := DefaultConfigPath()
	cfg, cfgErr := LoadConfig(cfgPath)
	lang, ok := ParseLang(cfg.Lang)
	if !ok {
		lang = LangFromSystem(window.SystemLanguages())
	}
	SetLang(lang)
	theme, ok := ParseTheme(cfg.Theme)
	if !ok {
		theme = ThemeSystem
	}

	fs := flag.NewFlagSet("ifsmanager", flag.ContinueOnError)
	var usage bytes.Buffer
	fs.SetOutput(&usage)
	level := fs.String("log-level", "info", T("flag.log"))
	shotDir := fs.String("shot", "", T("flag.shot"))
	imageN := fs.Int("image", 1, T("flag.image"))
	themeFlag := fs.String("theme", "", T("flag.theme"))
	langFlag := fs.String("lang", "", T("flag.lang"))
	formatFlag := fs.String("format", "auto", T("flag.format"))
	sizeFlag := fs.String("shot-size", "", T("flag.shotSize"))
	fs.Usage = func() {
		fmt.Fprintln(&usage, T("fatal.usage"))
		fs.PrintDefaults()
	}
	err := fs.Parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		if console {
			fmt.Fprint(os.Stdout, usage.String())
		} else {
			fatalBox(appName, usage.String())
		}
		return
	}
	lvl, lerr := parseLevel(*level)
	bad := err != nil || lerr != nil || fs.NArg() > 1 || *imageN < 1
	if *langFlag != "" {
		l, ok := ParseLang(*langFlag)
		bad = bad || !ok
		lang = l
		SetLang(lang)
	}
	format, fok := ParseFormat(*formatFlag)
	bad = bad || !fok
	var shotSize image.Point
	if *sizeFlag != "" {
		_, serr := fmt.Sscanf(*sizeFlag, "%dx%d", &shotSize.X, &shotSize.Y)
		bad = bad || serr != nil || shotSize.X < 640 || shotSize.Y < 400
	}
	if *themeFlag != "" {
		m, ok := ParseTheme(*themeFlag)
		bad = bad || !ok
		theme = m
	}
	if bad {
		if usage.Len() == 0 {
			fs.Usage()
		}
		fatal(console, Tf("flag.bad", os.Args[1:])+"\n\n"+usage.String())
	}

	var out io.Writer = os.Stderr
	if !console {
		if dir, err := ConfigDir(); err == nil {
			if f, err := OpenLogFile(filepath.Join(dir, "ifsmanager.log")); err == nil {
				defer f.Close()
				out = f
			}
		}
	}
	logger := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(logger)
	if cfgErr != nil {
		logger.Warn("настройки не прочитаны", "path", cfgPath, "err", cfgErr)
	}

	if *shotDir != "" {
		frames, err := RunShots(*shotDir, fs.Arg(0), *imageN-1, format, theme, lang, shotSize, logger)
		if err != nil {
			logger.Error("кадры", "err", err)
			fatal(console, err.Error())
		}
		for _, f := range frames {
			fmt.Println(f)
		}
		return
	}

	file := fs.Arg(0)
	if file != "" {
		abs, err := filepath.Abs(file)
		if err == nil {
			_, err = os.Stat(abs)
		}
		if err != nil {
			fatal(console, Tf("err.open", file)+"\n"+err.Error())
		}
		file = abs
	}

	w, h := winW, winH
	if cfg.Width >= 800 && cfg.Height >= 500 {
		w, h = cfg.Width, cfg.Height
	}
	eng := engine.New(w, h, 30)
	a := NewApp(eng, w, h, logger)
	a.async = true
	a.StartImage = *imageN - 1
	a.Format = format
	a.cfgPath, a.cfg = cfgPath, cfg
	a.sysDark = window.DetectSystemTheme() == window.SystemThemeDark
	eng.SetRoot(a.root)
	a.SetThemeMode(theme, false)
	eng.SetFocus(a.grid)

	win := window.New(eng, a.title())
	a.win = win
	win.SetResizable(true)
	win.SetMinSize(800, 500)
	win.SetMaxFPS(60)
	win.SetTextQualityFromSystem(true) // ClearType как в системе; масштаб окно ведёт само
	if err := win.SetIcon(Icon(IconImage, 16, color.RGBA{}), Icon(IconImage, 32, color.RGBA{}), Icon(IconImage, 48, color.RGBA{})); err != nil {
		logger.Debug("значок окна", "err", err)
	}
	win.SetOnSystemThemeChanged(func(t window.SystemTheme) {
		if t != window.SystemThemeUnknown {
			a.SetSystemDark(t == window.SystemThemeDark)
		}
	})
	win.SetOnCloseRequest(func() bool {
		if a.busy {
			return false
		}
		if a.doc != nil && a.doc.Dirty() {
			a.cmdExit()
			return false
		}
		a.rememberSize()
		return true
	})

	eng.Start()
	defer eng.Stop()
	if file != "" {
		eng.Post(func() { a.openPath(file) })
	}
	logger.Info("запуск", "file", file, "lang", lang.Code(), "theme", theme, "dark", a.Dark())
	if err := win.Run(); err != nil {
		logger.Error("окно", "err", err)
		fatal(console, err.Error())
	}
}
