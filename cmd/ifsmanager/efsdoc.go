package main

import (
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// DocFormat — формат образа документа.
type DocFormat int

// Форматы образов.
const (
	FormatAuto DocFormat = iota
	FormatIFS
	FormatEFS
)

func (f DocFormat) String() string {
	return [...]string{"auto", "ifs", "efs"}[f]
}

// ParseFormat разбирает значение флага -format.
func ParseFormat(s string) (DocFormat, bool) {
	switch strings.ToLower(s) {
	case "", "auto":
		return FormatAuto, true
	case "ifs":
		return FormatIFS, true
	case "efs":
		return FormatEFS, true
	}
	return FormatAuto, false
}

// ErrEFSReadOnly — правка EFS не поддерживается.
var ErrEFSReadOnly error = efsROError{}

type efsROError struct{}

func (efsROError) Error() string { return T("msg.efsRO") }

// headSize — сколько байт начала файла нужно классификатору.
const headSize = 512

// openEFS разбирает флеш-образ в документ.
func (d *Document) openEFS() error {
	img, err := efs.Parse(d.container)
	if err != nil {
		return err
	}
	d.Format = FormatEFS
	d.efs = img
	d.efsStats = img.Stats()
	d.ReadOnly = ErrEFSReadOnly
	d.entries = make([]qnxifs.Entry, 0, len(img.Entries)+1)
	src := make([]*efs.Entry, 0, len(img.Entries)+1)
	src = append(src, &img.Root)
	for i := range img.Entries {
		src = append(src, &img.Entries[i])
	}
	for _, x := range src {
		d.entries = append(d.entries, efsToEntry(x))
	}
	d.ext = make(map[*qnxifs.Entry]*efs.Entry, len(src))
	for i := range d.entries {
		d.ext[&d.entries[i]] = src[i]
	}
	d.heads = map[*qnxifs.Entry][]byte{}
	d.Tree = BuildTree(d.entries)
	return nil
}

// efsToEntry переводит запись EFS в общую модель.
func efsToEntry(x *efs.Entry) qnxifs.Entry {
	e := qnxifs.Entry{
		Path: x.Path, Kind: efsKind(x.Kind), Mode: x.Mode,
		UID: x.UID, GID: x.GID, Mtime: x.Mtime, Offset: -1,
		Size: x.UncompressedSize, Target: x.Target,
	}
	if len(x.Extents) > 0 {
		e.Offset = x.Extents[0].Offset
	}
	return e
}

func efsKind(k efs.Kind) qnxifs.EntryKind {
	switch k {
	case efs.KindDir:
		return qnxifs.KindDir
	case efs.KindFile:
		return qnxifs.KindFile
	case efs.KindSymlink:
		return qnxifs.KindSymlink
	case efs.KindFifo:
		return qnxifs.KindFifo
	case efs.KindChar:
		return qnxifs.KindChar
	case efs.KindBlock:
		return qnxifs.KindBlock
	case efs.KindSocket:
		return qnxifs.KindSocket
	case efs.KindNamed:
		return qnxifs.KindNamed
	}
	return qnxifs.EntryKind(255)
}

// IsEFS — открыт флеш-образ.
func (d *Document) IsEFS() bool { return d.Format == FormatEFS }

// EFS — разобранный флеш-образ или nil.
func (d *Document) EFS() *efs.Image { return d.efs }

// EFSEntry — исходная запись EFS для общей записи.
func (d *Document) EFSEntry(e *qnxifs.Entry) *efs.Entry {
	if d.ext == nil || e == nil {
		return nil
	}
	return d.ext[e]
}

// Entries — все записи образа в общей модели.
func (d *Document) Entries() []qnxifs.Entry {
	if d.IsEFS() {
		return d.entries
	}
	return d.img.Entries
}

// Mountpoint — точка монтирования образа.
func (d *Document) Mountpoint() string {
	if d.IsEFS() {
		return d.efs.Mountpoint
	}
	return d.img.Header.Mountpoint
}

// Editable — правки возможны.
func (d *Document) Editable() bool { return d.ed != nil }

// ReadEntry читает содержимое файловой записи.
func (d *Document) ReadEntry(e *qnxifs.Entry) ([]byte, error) {
	if e == nil || e.Kind != qnxifs.KindFile {
		return nil, qnxifs.ErrNotFile
	}
	if d.IsEFS() {
		return d.efs.ReadFile(d.EFSEntry(e))
	}
	b, ok := d.img.FileBytes(e)
	if !ok {
		return nil, Errf("err.outside", e.Path)
	}
	return b, nil
}

// Head — первые байты файла для классификации.
func (d *Document) Head(e *qnxifs.Entry) []byte {
	if e == nil || e.Kind != qnxifs.KindFile {
		return nil
	}
	if !d.IsEFS() {
		b, ok := d.img.FileBytes(e)
		if !ok {
			return nil
		}
		return b[:min(len(b), headSize)]
	}
	if h, ok := d.heads[e]; ok {
		return h
	}
	h := efsHead(d.container, d.EFSEntry(e))
	d.heads[e] = h
	return h
}

// gather собирает до n байт из цепочки экстентов.
func gather(data []byte, xs []efs.ExtentRef, n int) []byte {
	var out []byte
	for _, x := range xs {
		if len(out) >= n {
			break
		}
		if x.Offset < 0 || x.Size < 0 || x.Offset > len(data)-x.Size {
			break
		}
		out = append(out, data[x.Offset:x.Offset+min(x.Size, n-len(out))]...)
	}
	return out
}

// efsHead: начало файла; у сжатого — первый блок.
func efsHead(data []byte, x *efs.Entry) []byte {
	if x == nil {
		return nil
	}
	if !x.Compressed {
		return gather(data, x.Extents, headSize)
	}
	raw := gather(data, x.Extents, 24)
	hdr, ok := efs.ParseInflatorHeader(raw)
	if !ok || len(raw) < 24 {
		return nil
	}
	next, usize := int(le.Uint16(raw[18:])), int(le.Uint16(raw[22:]))
	if next <= 8 || usize == 0 || usize > int(hdr.BlockSize) {
		return nil
	}
	raw = gather(data, x.Extents, 16+next)
	if len(raw) < 16+next {
		return nil
	}
	src := raw[24 : 16+next]
	var blk []byte
	var err error
	switch hdr.Type {
	case efs.CompressLZO:
		blk, err = lzo.Decompress(src, usize)
	case efs.CompressUCL:
		blk, err = ucl.DecompressNRV2B(src, usize)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	return blk[:min(len(blk), headSize)]
}

// InflatorInfo — заголовок сжатого файла EFS.
func (d *Document) InflatorInfo(x *efs.Entry) (efs.InflatorHeader, bool) {
	if x == nil || !x.Compressed {
		return efs.InflatorHeader{}, false
	}
	return efs.ParseInflatorHeader(gather(d.container, x.Extents, 16))
}
