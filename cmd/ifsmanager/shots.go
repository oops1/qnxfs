package main

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	qnxifs "github.com/oops1/qnxfs/ifs"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/window"
)

// RunShots рисует кадры без окна и пишет их в dir.
func RunShots(dir, imagePath string, startImage int, theme ThemeMode, lang Lang, logger *slog.Logger) ([]string, error) {
	widget.UseMemoryClipboard()
	defer SetLang(CurrentLang())
	SetLang(lang)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	eng := engine.New(winW, winH, 30)
	a := NewApp(eng, winW, winH, logger)
	a.loc = time.UTC // кадры не зависят от пояса
	eng.SetRoot(a.root)
	a.sysDark = window.DetectSystemTheme() == window.SystemThemeDark
	a.SetThemeMode(theme, false)
	eng.SetFocus(a.grid)
	a.StartImage = startImage

	if imagePath != "" {
		a.openPath(imagePath) // синхронно: async=false
		if a.doc == nil {
			return nil, errors.New(Tf("err.open", imagePath))
		}
		eng.CloseModal(nil)
	} else if err := a.OpenDemo(); err != nil {
		return nil, err
	}

	var frames []string
	save := func(name string) error {
		widget.StepAnimations(time.Now().Add(time.Second))
		img := eng.RenderOnce()
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			return err
		}
		defer f.Close()
		frames = append(frames, p)
		return png.Encode(f, img)
	}
	key := func(code widget.KeyCode, mod widget.KeyMod) {
		eng.SendKeyEvent(widget.KeyEvent{Code: code, Mod: mod, Pressed: true})
		eng.SendKeyEvent(widget.KeyEvent{Code: code, Mod: mod})
	}
	click := func(p image.Point) {
		eng.SendMouseMove(p.X, p.Y)
		eng.SendMouseButton(p.X, p.Y, widget.MouseLeft, true)
		eng.SendMouseButton(p.X, p.Y, widget.MouseLeft, false)
	}
	selectPath := func(path string) bool {
		for i, it := range a.rows.Items() {
			if r := it.(*Row); !r.up && r.node.Path == path {
				a.grid.Grid.SetSelectedIndex(i)
				return true
			}
		}
		return false
	}
	closeModal := func() { eng.CloseModal(nil); eng.RenderOnce() }

	steps := []struct {
		name string
		do   func() error
	}{
		{"1-main.png", func() error { return nil }},
		{"2-subdir.png", func() error {
			n := a.doc.Tree.Find("proc/boot")
			if n == nil {
				n = a.doc.Tree.NearestExisting("")
			}
			a.showDir(n, "")
			if len(n.Children) > 0 {
				selectPath(n.Children[0].Path)
			}
			return nil
		}},
		{"3-viewer-text.png", func() error {
			if n := firstFile(a.doc.Tree, true, a); n != nil {
				a.viewNode(n)
			}
			return nil
		}},
		{"4-viewer-hex.png", func() error {
			closeModal()
			if n := firstFile(a.doc.Tree, false, a); n != nil {
				a.viewNode(n)
			}
			return nil
		}},
		{"5-properties.png", func() error {
			closeModal()
			a.cmdProperties()
			return nil
		}},
		{"6-menu.png", func() error {
			closeModal()
			cb := a.root.ContentBounds()
			click(image.Pt(cb.Min.X+24, cb.Min.Y+14))
			return nil
		}},
		{"7-delete-dir.png", func() error {
			key(widget.KeyEscape, 0)
			a.showDir(a.doc.Tree, "")
			for _, c := range a.doc.Tree.Children {
				if c.IsDir() && c.CountDescendants() > 0 {
					selectPath(c.Path)
					break
				}
			}
			key(widget.KeyDelete, 0)
			return nil
		}},
		{"8-replaced.png", func() error {
			closeModal()
			n := firstFile(a.doc.Tree, true, a)
			if n == nil {
				return nil
			}
			a.showDir(n.Parent, n.Path)
			a.replaceWith(n, []byte("заменено из IFS Manager\n"), "shot.txt")
			start := time.Now()
			_, err := a.doc.Bytes()
			logger.Info("Bytes после правки", "took", time.Since(start), "err", err)
			return nil
		}},
		{"9-selector.png", func() error {
			closeModal()
			if a.imgShown {
				r := a.imgDD.Bounds()
				click(image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2))
			}
			return nil
		}},
		{"10-other-image.png", func() error {
			key(widget.KeyEscape, 0)
			if a.doc.MultiImage() {
				a.switchImage((a.doc.Active + 1) % len(a.doc.Images))
			}
			return nil
		}},
		{"11-no-space.png", func() error {
			closeModal()
			if a.doc.MultiImage() && a.doc.Active != 0 {
				a.switchImage(0)
				closeModal()
			}
			avail, bounded, _ := a.doc.Slack()
			if !bounded {
				return nil
			}
			n := firstFile(a.doc.Tree, false, a)
			if n == nil {
				return nil
			}
			a.showDir(n.Parent, n.Path)
			a.replaceWith(n, demoBinary(n.Entry.Size+avail+64<<10, 9), "big.bin")
			_, err := a.doc.Bytes()
			logger.Info("Bytes при нехватке места", "err", err)
			return nil
		}},
	}
	for _, l := range []Lang{LangRU, LangEN} {
		for _, m := range []ThemeMode{ThemeLight, ThemeDark} {
			tag := fmt.Sprintf("look-%s-%s", m, l.Code())
			steps = append(steps,
				struct {
					name string
					do   func() error
				}{tag + "-main.png", func() error {
					closeModal()
					a.SetThemeMode(m, false)
					a.SetLanguage(l, false)
					dir := a.doc.Tree.Find("proc/boot")
					if dir == nil {
						dir = a.doc.Tree
					}
					a.showDir(dir, "")
					if len(dir.Children) > 1 {
						selectPath(dir.Children[1].Path)
					}
					return nil
				}},
				struct {
					name string
					do   func() error
				}{tag + "-props.png", func() error {
					if n := a.selectedNode(); n != nil {
						a.entryProperties(n)
					}
					return nil
				}},
				struct {
					name string
					do   func() error
				}{tag + "-menu.png", func() error {
					closeModal()
					cb := a.root.ContentBounds()
					click(image.Pt(cb.Min.X+24, cb.Min.Y+14))
					return nil
				}},
			)
		}
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			return frames, fmt.Errorf("%s: %w", s.name, err)
		}
		if err := save(s.name); err != nil {
			return frames, err
		}
	}
	return frames, nil
}

// firstFile: первый текстовый или крупнейший двоичный файл.
func firstFile(root *Node, text bool, a *App) *Node {
	var found *Node
	root.Walk(func(n *Node) {
		if n.Entry == nil || n.Entry.Kind != qnxifs.KindFile || n.Entry.Size == 0 {
			return
		}
		if found != nil && (text || found.Entry.Size >= n.Entry.Size) {
			return
		}
		data, err := a.doc.ReadFile(n)
		if err == nil && IsText(data) == text {
			found = n
		}
	})
	return found
}
