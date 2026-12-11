package main

import (
	"errors"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// Document — открытый файл: контейнер с одним или несколькими образами.
type Document struct {
	Path      string // "" — встроенный демо-образ
	Name      string
	container []byte // байты файла с правками других образов
	modified  bool   // контейнер отличается от файла на диске
	Images    []qnxifs.ImageLocation
	Active    int // индекс в Images; -1 — голый imagefs
	ed        *qnxifs.Editor
	img       *qnxifs.Image
	ReadOnly  error // почему правка недоступна
	Tree      *Node
	Format    DocFormat // FormatIFS или FormatEFS

	efs                   *efs.Image
	efsStats              efs.Stats
	eed                   *efs.Editor // nil — EFS только для чтения
	eedErr                error
	efsCheck              error // result of Check
	efsBadECC             int
	efsECCValid, efsNoECC int
	efsReclaim            int            // bytes Compact would regain
	efsFree               int            // bytes for new content
	efsHeads              int            // headers checked
	entries               []qnxifs.Entry // записи EFS в общей модели
	ext                   map[*qnxifs.Entry]*efs.Entry
	heads                 map[*qnxifs.Entry][]byte

	slack        int // кэш Slack(); slackKnown=false — не считан
	slackBounded bool
	slackKnown   bool
}

// OpenDocument разбирает файл и открывает образ номер idx (с 0).
func OpenDocument(path, name string, data []byte, idx int) (*Document, error) {
	return OpenDocumentAs(path, name, data, idx, FormatAuto)
}

// OpenDocumentAs открывает файл в заданном формате.
func OpenDocumentAs(path, name string, data []byte, idx int, f DocFormat) (*Document, error) {
	d := &Document{Path: path, Name: name, container: data, Active: -1, Format: FormatIFS}
	if f == FormatEFS || f == FormatAuto && efs.Detect(data) {
		if err := d.openEFS(); err != nil {
			return nil, err
		}
		return d, nil
	}
	d.Images = qnxifs.ScanImages(data)
	if len(d.Images) > 0 {
		d.Active = max(0, min(idx, len(d.Images)-1))
	}
	if err := d.load(); err != nil {
		return nil, err
	}
	return d, nil
}

// load открывает активный образ из контейнера.
func (d *Document) load() error {
	d.ed, d.ReadOnly, d.slackKnown = nil, nil, false
	ed, err := openEditor(d.container, d.offset())
	if err == nil && ed != nil && ed.Image() != nil {
		d.ed = ed
		d.img = ed.Image()
	} else {
		var img *qnxifs.Image
		var perr error
		if d.Active >= 0 {
			img, perr = qnxifs.ParseAt(d.container, d.offset())
		} else {
			img, perr = qnxifs.Parse(d.container)
		}
		if perr != nil {
			return perr
		}
		d.img = img
		if err == nil {
			err = errors.New(T("err.noView"))
		}
		d.ReadOnly = err
	}
	d.Tree = BuildTree(d.img.Entries)
	return nil
}

func (d *Document) offset() int {
	if d.Active < 0 {
		return -1
	}
	return d.Images[d.Active].Offset
}

// openEditor страхует от паники редактора.
func openEditor(data []byte, offset int) (ed *qnxifs.Editor, err error) {
	defer func() {
		if r := recover(); r != nil {
			ed, err = nil, Errf("err.editorPanic", r)
		}
	}()
	if offset < 0 {
		return qnxifs.OpenEditor(data)
	}
	return qnxifs.OpenEditorAt(data, offset)
}

// Switch делает активным образ idx, сохраняя несохранённые правки.
func (d *Document) Switch(idx int) error {
	if idx < 0 || idx >= len(d.Images) || idx == d.Active {
		return nil
	}
	if d.ed != nil && d.ed.Dirty() {
		b, err := d.ed.Bytes()
		if err != nil {
			return err
		}
		d.container, d.modified = b, true
	}
	prev := d.Active
	d.Images = qnxifs.ScanImages(d.container)
	if idx >= len(d.Images) {
		return Errf("err.rescan", idx+1)
	}
	d.Active = idx
	if err := d.load(); err != nil {
		d.Active = max(0, min(prev, len(d.Images)-1))
		if lerr := d.load(); lerr != nil {
			return errors.Join(err, lerr)
		}
		return err
	}
	return nil
}

// Image — текущий вид образа.
func (d *Document) Image() *qnxifs.Image { return d.img }

// Dirty — есть несохранённые изменения.
func (d *Document) Dirty() bool {
	return d.modified || d.ed != nil && d.ed.Dirty() || d.eed != nil && d.eed.Dirty()
}

func (d *Document) refresh() {
	d.img = d.ed.Image()
	d.Tree = BuildTree(d.img.Entries)
	d.slackKnown = false
}

func (d *Document) editor() (*qnxifs.Editor, error) {
	if d.ed == nil {
		return nil, Errf("err.ro", d.ReadOnly)
	}
	return d.ed, nil
}

// ComputeSlack считает запас синхронно (может сжимать).
func (d *Document) ComputeSlack() (int, bool) {
	if d.ed == nil {
		return 0, false
	}
	d.slack, d.slackBounded = d.ed.Slack()
	d.slackKnown = true
	return d.slack, d.slackBounded
}

// Slack — кэшированный запас; known=false — нужен ComputeSlack.
func (d *Document) Slack() (avail int, bounded, known bool) {
	return d.slack, d.slackBounded, d.slackKnown
}

// MultiImage — в файле больше одного образа.
func (d *Document) MultiImage() bool { return len(d.Images) > 1 }

// ReadFile читает содержимое файла.
func (d *Document) ReadFile(n *Node) ([]byte, error) {
	if n == nil {
		return nil, qnxifs.ErrNotFile
	}
	return d.ReadEntry(n.Entry)
}

// Delete удаляет запись (каталог — только пустой).
func (d *Document) Delete(n *Node) error {
	if d.IsEFS() {
		_, err := d.deleteEFS(n, false)
		return err
	}
	ed, err := d.editor()
	if err != nil {
		return err
	}
	if n.Synthetic() && len(n.Children) == 0 {
		return Errf("err.noOwn", DisplayPath(n.Path))
	}
	err = ed.Delete(n.Entry.Path)
	d.refresh()
	return err
}

// DeleteTree удаляет каталог рекурсивно; возвращает число записей.
func (d *Document) DeleteTree(n *Node) (int, error) {
	if d.IsEFS() {
		return d.deleteEFS(n, true)
	}
	ed, err := d.editor()
	if err != nil {
		return 0, err
	}
	defer d.refresh()
	return d.deleteSub(ed, n)
}

// deleteSub: у достроенного каталога удаляем детей.
func (d *Document) deleteSub(ed *qnxifs.Editor, n *Node) (int, error) {
	if !n.Synthetic() {
		return ed.DeleteTree(n.Entry.Path)
	}
	total := 0
	for _, c := range n.Children {
		var k int
		var err error
		if c.IsDir() {
			k, err = d.deleteSub(ed, c)
		} else {
			err = ed.Delete(c.Entry.Path)
			k = 1
		}
		if err != nil {
			return total, err
		}
		total += k
	}
	return total, nil
}

// Replace заменяет содержимое файла.
func (d *Document) Replace(n *Node, content []byte) (qnxifs.ReplaceInfo, error) {
	return d.ReplaceELF(n, content, qnxifs.ELFRaw)
}

// ReplaceELF — замена с режимом обработки ELF.
func (d *Document) ReplaceELF(n *Node, content []byte, mode qnxifs.ELFMode) (qnxifs.ReplaceInfo, error) {
	ed, err := d.editor()
	if err != nil {
		return qnxifs.ReplaceInfo{}, err
	}
	if n.Entry == nil || n.Entry.Kind != qnxifs.KindFile {
		return qnxifs.ReplaceInfo{}, qnxifs.ErrNotFile
	}
	info, err := ed.ReplaceWith(n.Entry.Path, content, qnxifs.ReplaceOptions{ELF: elfModeFor(content, mode)})
	d.refresh()
	return info, err
}

// Bytes — весь контейнер для записи на диск.
func (d *Document) Bytes() ([]byte, error) {
	if d.eed != nil {
		return d.eed.Bytes(), nil
	}
	if d.ed == nil || !d.ed.Dirty() {
		return d.container, nil
	}
	return d.ed.Bytes()
}

// IsBootFile — файл указан в boot_ino заголовка.
func (d *Document) IsBootFile(e *qnxifs.Entry) bool {
	if e == nil || d.img == nil {
		return false
	}
	for _, ino := range d.img.Header.BootIno {
		if ino != 0 && ino&0x0fffffff == e.Ino&0x0fffffff {
			return true
		}
	}
	return false
}
