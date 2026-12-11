package main

import (
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
)

func newSizedApp(t *testing.T, w, h int) (*App, *engine.Engine) {
	t.Helper()
	eng := engine.New(w, h, 30)
	a := NewApp(eng, w, h, quiet)
	eng.SetRoot(a.root)
	a.SetThemeMode(ThemeLight, false)
	return a, eng
}

func clickAt(eng *engine.Engine, r image.Rectangle) {
	x, y := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	eng.SendMouseMove(x, y)
	eng.SendMouseButton(x, y, widget.MouseLeft, true)
	eng.SendMouseButton(x, y, widget.MouseLeft, false)
	eng.Flush()
}

// Панель помещается без шеврона; подписи на английском.
func TestToolbarFits(t *testing.T) {
	defer SetLang(CurrentLang())
	want := []string{"Open", "Save", "Save as", "View", "Info", "Extract", "Extract all", "Replace", "Add", "Delete", "Image"}
	for _, size := range []image.Point{{1200, 760}, {1000, 640}} {
		for _, l := range []Lang{LangRU, LangEN} {
			SetLang(l)
			a, eng := newSizedApp(t, size.X, size.Y)
			if err := a.OpenDemo(); err != nil {
				t.Fatal(err)
			}
			a.SetLanguage(l, false)
			eng.RenderOnce()
			if !a.imgShown {
				t.Fatal("нет выбора образа")
			}
			if n := a.tb.OverflowCount(); n != 0 {
				t.Errorf("%v %s: в шевроне %d, уровень %d", size, l.Code(), n, a.tbLevel)
			}
			if size.X == 1200 && a.tbLevel != 0 {
				t.Errorf("1200: подписи спрятаны (уровень %d)", a.tbLevel)
			}
			if l == LangEN {
				for i, it := range a.tbItems {
					if it.btn.Text != want[i] {
						t.Errorf("кнопка %d: %q, ждали %q", i, it.btn.Text, want[i])
					}
				}
			}
		}
	}
}

// Без образа — экран приветствия; недавний файл открывается щелчком.
func TestWelcomeAndCrumbs(t *testing.T) {
	SetLang(LangRU)
	a, eng := newSizedApp(t, winW, winH)
	if a.shown != widget.Widget(a.welcome) {
		t.Fatal("нет экрана приветствия")
	}
	for _, it := range a.tbItems {
		if it.btn.IsEnabled() != (it.icon == "open") {
			t.Errorf("без образа %s доступна=%v", it.icon, it.btn.IsEnabled())
		}
	}
	src := filepath.Join(t.TempDir(), "demo.ifs")
	if err := os.WriteFile(src, DemoImage(), 0o644); err != nil {
		t.Fatal(err)
	}
	a.cfg.AddRecent(src)
	a.buildMenus()
	if len(a.welcome.recent) != 1 {
		t.Fatalf("недавних на экране: %d", len(a.welcome.recent))
	}
	eng.RenderOnce()
	clickAt(eng, a.welcome.recent[0].Bounds())
	if a.doc == nil || a.doc.Path != src || a.shown != widget.Widget(a.split) {
		t.Fatal("недавний файл не открыт")
	}
	n := a.doc.Tree.Find("proc/boot")
	a.showDir(n, "")
	eng.RenderOnce()
	if len(a.crumbs.crumbs) != 3 {
		t.Fatalf("сегментов: %d", len(a.crumbs.crumbs))
	}
	clickAt(eng, a.crumbs.crumbs[1].Bounds())
	if a.cur == nil || a.cur.Path != "proc" {
		t.Errorf("щелчок по сегменту: %v", a.cur)
	}
}
