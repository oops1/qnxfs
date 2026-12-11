package main

import (
	"bytes"
	"embed"
	"encoding/binary"
	"image"
	"image/color"
	"path"
	"strings"
	"sync"

	"github.com/oops1/headless-gui/v4/widget/svg"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

//go:embed icons/*.svg
var iconFS embed.FS

// Имена значков.
const (
	IconFolder     = "folder"
	IconFolderOpen = "folder-open"
	IconFile       = "file"
	IconText       = "text"
	IconScript     = "script"
	IconExec       = "exec"
	IconLib        = "lib"
	IconLink       = "link"
	IconDevice     = "device"
	IconBoot       = "boot"
	IconImage      = "image"
)

var (
	iconMu   sync.Mutex
	iconDocs = map[string]*svg.Document{}
)

// Icon растеризует значок; fg — цвет currentColor.
func Icon(name string, size int, fg color.RGBA) image.Image {
	iconMu.Lock()
	doc, ok := iconDocs[name]
	if !ok {
		data, err := iconFS.ReadFile("icons/" + name + ".svg")
		if err == nil {
			doc, err = svg.Parse(data)
		}
		if err != nil {
			doc = nil
		}
		iconDocs[name] = doc
	}
	iconMu.Unlock()
	if doc == nil {
		return image.NewRGBA(image.Rect(0, 0, size, size))
	}
	return doc.RasterizeCached(size, size, fg, false)
}

// DimIcon — бледный серый значок недоступной кнопки.
func DimIcon(name string, size int, fg color.RGBA) image.Image {
	src := Icon(name, size, fg)
	b := src.Bounds()
	out := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, al := src.At(x, y).RGBA()
			if al == 0 {
				continue
			}
			out.SetNRGBA(x, y, color.NRGBA{fg.R, fg.G, fg.B, uint8(al >> 8 * 2 / 5)})
		}
	}
	return out
}

// IconNames — все значки набора.
func IconNames() []string {
	ents, _ := iconFS.ReadDir("icons")
	var out []string
	for _, e := range ents {
		out = append(out, strings.TrimSuffix(e.Name(), ".svg"))
	}
	return out
}

// FileClass — распознанный вид записи: значок и ключ типа.
type FileClass struct {
	Icon    string
	TypeKey string // ключ строки «Тип»
}

var (
	textExts   = map[string]bool{".txt": true, ".conf": true, ".cfg": true, ".ini": true, ".xml": true, ".json": true, ".log": true, ".csv": true, ".htm": true, ".html": true, ".md": true, ".properties": true}
	scriptExts = map[string]bool{".sh": true, ".script": true, ".ksh": true, ".bash": true, ".py": true, ".lua": true}
)

// IsLibName — имя разделяемой библиотеки (.so, .so.N).
func IsLibName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".so") || strings.Contains(name, ".so.")
}

// Classify определяет значок и тип по записи и началу данных.
func Classify(n *Node, head []byte, boot bool) FileClass {
	if n.IsDir() {
		return FileClass{IconFolder, "kind.dir"}
	}
	e := n.Entry
	switch e.Kind {
	case qnxifs.KindSymlink:
		return FileClass{IconLink, "kind.symlink"}
	case qnxifs.KindChar:
		return FileClass{IconDevice, "kind.char"}
	case qnxifs.KindBlock:
		return FileClass{IconDevice, "kind.block"}
	case qnxifs.KindFifo:
		return FileClass{IconDevice, "kind.fifo"}
	case qnxifs.KindNamed:
		return FileClass{IconDevice, "kind.named"}
	case qnxifs.KindSocket:
		return FileClass{IconDevice, "kind.socket"}
	case qnxifs.KindFile:
	default:
		return FileClass{IconFile, "kind.unknown"}
	}
	if boot {
		return FileClass{IconBoot, "type.boot"}
	}
	ext := strings.ToLower(path.Ext(n.Name))
	elf := bytes.HasPrefix(head, []byte("\x7fELF"))
	exe := e.Mode&0o111 != 0
	switch {
	case IsLibName(n.Name) || elf && elfType(head) == 3 && !exe:
		return FileClass{IconLib, "type.lib"}
	case elf:
		return FileClass{IconExec, "type.exec"}
	case bytes.HasPrefix(head, []byte("#!")) || scriptExts[ext]:
		return FileClass{IconScript, "type.script"}
	case textExts[ext] || IsTextHead(head):
		return FileClass{IconText, "type.text"}
	case exe && !isDataMagic(head):
		return FileClass{IconExec, "type.exec"}
	}
	return FileClass{IconFile, "kind.file"}
}

var dataMagics = []string{"RIFF", "\x89PNG", "\xff\xd8\xff", "GIF8", "PK\x03\x04", "\x1f\x8b", "BM", "ID3", "OggS", "fLaC", "%PDF"}

// isDataMagic — начало известного формата данных, не программы.
func isDataMagic(head []byte) bool {
	for _, m := range dataMagics {
		if bytes.HasPrefix(head, []byte(m)) {
			return true
		}
	}
	return false
}

// headOf — первые байты файла записи.
func headOf(d *Document, n *Node) []byte {
	return d.Head(n.Entry)
}

func elfOrder(h []byte) binary.ByteOrder {
	if len(h) > 5 && h[5] == 2 {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

func elfType(h []byte) int {
	if len(h) < 18 {
		return 0
	}
	return int(elfOrder(h).Uint16(h[16:]))
}

var elfMachines = map[int]string{3: "x86", 8: "MIPS", 20: "PowerPC", 40: "ARM", 42: "SuperH", 62: "x86-64", 183: "AArch64", 243: "RISC-V"}

// DescribeContent — что лежит в файле, для свойств.
func DescribeContent(data []byte) string {
	if len(data) == 0 {
		return T("det.empty")
	}
	if bytes.HasPrefix(data, []byte("\x7fELF")) && len(data) >= 20 {
		bits := 32
		if data[4] == 2 {
			bits = 64
		}
		endian := "little-endian"
		if data[5] == 2 {
			endian = "big-endian"
		}
		m := int(elfOrder(data).Uint16(data[18:]))
		mach, ok := elfMachines[m]
		if !ok {
			mach = Tf("det.machine", m)
		}
		var typ string
		switch t := elfType(data); t {
		case 1:
			typ = T("det.rel")
		case 2:
			typ = T("det.exec")
		case 3:
			typ = T("det.dyn")
		case 4:
			typ = T("det.core")
		default:
			typ = Tf("det.otherType", t)
		}
		return Tf("det.elf", bits, endian, mach, typ)
	}
	if bytes.HasPrefix(data, []byte("#!")) {
		line, _, _ := strings.Cut(string(data[:min(len(data), 200)]), "\n")
		return Tf("det.script", strings.TrimSpace(line[2:]))
	}
	if IsText(data[:min(len(data), 4096)]) {
		return T("det.text")
	}
	return T("det.data")
}
