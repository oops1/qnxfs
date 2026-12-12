package main

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/oops1/qnxfs/efs"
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
func RunShots(dir, imagePath string, startImage int, format DocFormat, theme ThemeMode, lang Lang, size image.Point, logger *slog.Logger) ([]string, error) {
	w, h := winW, winH
	if size.X > 0 && size.Y > 0 {
		w, h = size.X, size.Y
	}
	widget.UseMemoryClipboard()
	defer SetLang(CurrentLang())
	SetLang(lang)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	eng := engine.New(w, h, 30)
	a := NewApp(eng, w, h, logger)
	a.loc = time.UTC // кадры не зависят от пояса
	eng.SetRoot(a.root)
	a.sysDark = window.DetectSystemTheme() == window.SystemThemeDark
	a.SetThemeMode(theme, false)
	eng.SetFocus(a.grid)
	a.StartImage = startImage
	a.Format = format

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
	for _, f := range []struct {
		name string
		data []byte
	}{{"recent-demo.ifs", DemoImage()}, {"recent-demo.efs", DemoEFS()}} {
		p := filepath.Join(dir, f.name)
		if err := os.WriteFile(p, f.data, 0o644); err != nil {
			return nil, err
		}
		a.cfg.AddRecent(p)
	}
	a.welcome.refresh()
	if err := save("0-welcome.png"); err != nil {
		return nil, err
	}

	if imagePath != "" {
		a.openPath(imagePath) // синхронно: async=false
		if a.doc == nil {
			return nil, errors.New(Tf("err.open", imagePath))
		}
		eng.CloseModal(nil)
	} else if err := a.OpenDemo(); err != nil {
		return nil, err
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
			n := shotDir(a)
			a.showDir(n, "")
			if len(n.Children) > 0 {
				selectPath(n.Children[0].Path)
			}
			return nil
		}},
		{"3-viewer-text.png", func() error {
			n := packedFile(a)
			if n == nil {
				n = firstFile(a.doc.Tree, true, a)
			}
			if n != nil {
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
			if a.isEFS() {
				a.efsWarned = true
				orig, _ := a.doc.ReadFile(n)
				grown := append(bytes.Clone(orig), bytes.Repeat([]byte("# добавлено из IFS Manager\n"), 80)...)
				a.replaceWith(n, grown, "grown.txt") // growing replace
				return nil
			}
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
					dir := shotDir(a)
					a.showDir(dir, "")
					if n := packedFile(a); n != nil && n.Parent == dir {
						selectPath(n.Path)
					} else if len(dir.Children) > 1 {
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
	if a.markWhyNot() == "" {
		type step = struct {
			name string
			do   func() error
		}
		marks := []step{
			{"12-mark-dialog.png", func() error {
				closeModal()
				if a.doc.MultiImage() && a.doc.Active != 0 {
					a.switchImage(0)
					closeModal()
				}
				a.markDlg = nil
				a.cmdMark()
				if f := a.markDlg; f != nil {
					f.kind.SetSelected(2)
					f.fromKind(2)
					f.ver.SetText("26")
					f.fromVersion("26")
				}
				return nil
			}},
			{"13-mark-chip.png", func() error {
				closeModal()
				if f := a.markDlg; f != nil {
					a.applyMark(f.next)
				}
				return nil
			}},
			{"14-mark-props.png", func() error {
				a.cmdProperties()
				return nil
			}},
		}
		steps = append(steps[:11], append(marks, steps[11:]...)...)
	}
	if !a.isEFS() && a.addWhyNot() == "" {
		type step = struct {
			name string
			do   func() error
		}
		var prevDoc *Document
		edits := []step{
			{"8f-ifs-added.png", func() error {
				closeModal()
				dir := a.doc.Tree.Find("etc")
				if dir == nil {
					return nil
				}
				a.showDir(dir, "")
				a.addItems(dir, []AddItem{
					{Rel: "conf.d", Kind: efs.KindDir},
					{Rel: "conf.d/net.conf", Kind: efs.KindFile, Data: []byte("ip=10.0.0.2\n")},
					{Rel: "banner", Kind: efs.KindFile, Data: []byte("Добро пожаловать\n")},
				}, AddOptions{}, 0)
				return nil
			}},
			{"8i-ifs-rename.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("etc/banner"); n != nil {
					a.showDir(n.Parent, n.Path)
					a.renameNode(n)
				}
				return nil
			}},
			{"8k-ifs-moved.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("etc/banner"); n != nil {
					a.moveChecked = true
					a.doMove(n, "bin/banner", true)
					a.moveChecked = false
				}
				return nil
			}},
			{"8l-ifs-refs.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("proc/boot/devc-con"); n != nil {
					a.showDir(n.Parent, n.Path)
					a.doMove(n, "proc/boot/devc-con2", false)
				}
				return nil
			}},
			{"8l2-ifs-script.png", func() error {
				closeModal()
				a.refPick = nil
				a.cmdBootScript()
				if v := a.scriptDlg; v != nil {
					v.find.SetText("/dev/con1")
					v.f.set("/dev/con1")
					v.f.next()
				}
				return nil
			}},
			{"8m-ifs-elf-ask.png", func() error {
				closeModal()
				// page alignment needs room: one image
				d, err := OpenDocument("", "demo.ifs", DemoImage(), 0)
				if err != nil {
					return err
				}
				prevDoc = a.doc
				a.setDoc(d, "", "")
				a.confirmAdd(a.doc.Tree, shotELFItems(), AddOptions{}, 0)
				if p := a.elfPick; p != nil {
					p.dd.SetSelected(2)
					p.dd.OnChange(2, "")
				}
				return nil
			}},
			{"8n-ifs-elf-done.png", func() error {
				closeModal()
				a.elfPick = nil
				a.addItems(a.doc.Tree, shotELFItems(), AddOptions{ELF: qnxifs.ELFAuto}, 0)
				return nil
			}},
			{"8o-ifs-elf-details.png", func() error {
				closeModal()
				a.showELFDetails(a.elfLast)
				return nil
			}},
			{"8p-ifs-elf-props.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("opt/libdemo.so.1"); n != nil {
					a.entryProperties(n)
				}
				return nil
			}},
			{"8q-ifs-boot-props.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("proc/boot/procnto-smp-instr"); n != nil {
					a.showDir(n.Parent, n.Path)
					a.entryProperties(n)
				}
				return nil
			}},
			{"8r-ifs-boot-replace.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("proc/boot/procnto-smp-instr"); n != nil {
					a.replaceWith(n, shotBootElsewhere(a, n), "procnto-smp-instr")
				}
				return nil
			}},
			{"8s-ifs-boot-refused.png", func() error {
				if a.bootAsk != nil {
					a.bootAsk.DefaultAction()
				}
				return nil
			}},
			{"8t-ifs-boot-delete.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("proc/boot"); n != nil {
					a.showDir(n.Parent, n.Path)
					a.deleteNode(n)
				}
				return nil
			}},
		}
		if len(steps) > 8 {
			next := steps[8].do
			steps[8].do = func() error {
				if prevDoc != nil {
					closeModal()
					a.setDoc(prevDoc, "", "")
					prevDoc = nil
				}
				return next()
			}
		}
		steps = append(steps[:8], append(edits, steps[8:]...)...)
	}
	if a.isEFS() {
		type step = struct {
			name string
			do   func() error
		}
		extra := []step{
			{"8b-efs-deleted.png", func() error {
				closeModal()
				var victim *Node
				keep := firstFile(a.doc.Tree, true, a)
				a.doc.Tree.Walk(func(n *Node) {
					if victim == nil && n.Entry != nil && n.Entry.Kind == qnxifs.KindFile && n != keep {
						victim = n
					}
				})
				if victim != nil {
					a.showDir(victim.Parent, victim.Path)
					a.doDelete(victim, false)
				}
				return nil
			}},
			{"8c-efs-nospace.png", func() error {
				closeModal()
				n := firstFile(a.doc.Tree, false, a)
				if n == nil {
					return nil
				}
				a.showDir(n.Parent, n.Path)
				a.replaceWith(n, demoBinary(n.Entry.Size+a.doc.efsFree+a.doc.efsReclaim+4096, 7), "huge.bin")
				return nil
			}},
			{"8d-efs-compact-ask.png", func() error {
				closeModal()
				a.cmdCompact()
				return nil
			}},
			{"8e-efs-compacted.png", func() error {
				closeModal()
				if a.compactWhyNot() == "" {
					a.doCompact()
				}
				return nil
			}},
			{"8f-efs-added.png", func() error {
				closeModal()
				a.efsWarned = true
				dir := a.doc.Tree.Find("etc")
				if dir == nil {
					return nil
				}
				a.showDir(dir, "")
				a.addItems(dir, []AddItem{
					{Rel: "conf.d", Kind: efs.KindDir},
					{Rel: "conf.d/net.conf", Kind: efs.KindFile, Data: []byte("ip=10.0.0.2\n")},
					{Rel: "conf.d/log.conf", Kind: efs.KindFile, Data: []byte("level=info\n")},
					{Rel: "banner", Kind: efs.KindFile, Data: []byte("Добро пожаловать\n")},
				}, AddOptions{}, 1)
				return nil
			}},
			{"8g-efs-mkdir.png", func() error {
				closeModal()
				a.cmdNewFolder()
				return nil
			}},
			{"8h-efs-exists.png", func() error {
				closeModal()
				items := []AddItem{{Rel: "hosts", Kind: efs.KindFile}, {Rel: "motd", Kind: efs.KindFile}, {Rel: "banner", Kind: efs.KindFile}}
				if files, _ := a.doc.AddConflicts("etc", items); len(files) > 0 {
					a.askExists(files, func(AddOptions) {})
				}
				return nil
			}},
			{"8i-efs-rename.png", func() error {
				closeModal()
				if n := a.doc.Tree.Find("etc/banner"); n != nil {
					a.showDir(n.Parent, n.Path)
					a.renameNode(n)
				}
				return nil
			}},
			{"8j-efs-move.png", func() error {
				closeModal()
				a.movePick = nil
				if n := a.doc.Tree.Find("etc/banner"); n != nil {
					a.movePicker(n)
					a.movePick.selectPick("bin")
				}
				return nil
			}},
			{"8k-efs-moved.png", func() error {
				if a.movePick != nil {
					a.movePick.accept()
				}
				return nil
			}},
		}
		steps = append(steps[:8], append(extra, steps[8:]...)...)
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

// shotDir — proc/boot, иначе каталог с наибольшим числом файлов.
// shotELFItems — программа, библиотека и чужая программа.
// shotBootElsewhere — та же программа, привязанная к чужим адресам.
func shotBootElsewhere(a *App, n *Node) []byte {
	b, err := a.doc.ReadFile(n)
	if err != nil {
		return nil
	}
	b = append([]byte{}, b...)
	bindBoot(b, 0x0200_0000)
	return b
}

func shotELFItems() []AddItem {
	return []AddItem{
		{Rel: "opt", Kind: efs.KindDir},
		{Rel: "opt/demo-tool", Kind: efs.KindFile, Data: demoELF(3, 2, 1)},
		{Rel: "opt/libdemo.so.1", Kind: efs.KindFile, Data: demoELF(3, 3, 2)},
		{Rel: "opt/arm-tool", Kind: efs.KindFile, Data: demoELF(40, 2, 3)},
	}
}

func shotDir(a *App) *Node {
	if n := a.doc.Tree.Find("proc/boot"); n != nil && n.IsDir() {
		return n
	}
	best, most := a.doc.Tree, 0
	a.doc.Tree.Walk(func(n *Node) {
		if !n.IsDir() {
			return
		}
		files := len(n.Children) - len(n.Dirs())
		if files > most {
			best, most = n, files
		}
	})
	return best
}

// packedFile — первый сжатый файл EFS или nil.
func packedFile(a *App) *Node {
	var found *Node
	a.doc.Tree.Walk(func(n *Node) {
		if x := a.doc.EFSEntry(n.Entry); found == nil && x != nil && x.Compressed {
			found = n
		}
	})
	return found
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
		if err == nil && IsText(data) == text && !bytes.HasPrefix(data, []byte("#!")) {
			found = n
		}
	})
	return found
}
