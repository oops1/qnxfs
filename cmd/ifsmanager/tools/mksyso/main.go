// mksyso пишет COFF-ресурс Windows (значок и манифест) для go build.
//
//	go run ./tools/mksyso -icon icons/image.svg -o rsrc_windows_amd64.syso
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image/color"
	"image/png"
	"os"

	"github.com/oops1/headless-gui/v4/widget/svg"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="IFSManager" version="1.0.0.0"/>
  <description>IFS Manager</description>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtManifest  = 24
	langEnUS    = 0x0409
)

type res struct {
	typ, id uint32
	data    []byte
}

func main() {
	iconPath := flag.String("icon", "icons/image.svg", "SVG значка")
	out := flag.String("o", "rsrc_windows_amd64.syso", "выходной файл")
	arch := flag.String("arch", "amd64", "amd64 или arm64")
	flag.Parse()
	if err := run(*iconPath, *out, *arch); err != nil {
		fmt.Fprintln(os.Stderr, "mksyso:", err)
		os.Exit(1)
	}
}

func run(iconPath, out, arch string) error {
	src, err := os.ReadFile(iconPath)
	if err != nil {
		return err
	}
	doc, err := svg.Parse(src)
	if err != nil {
		return err
	}
	var list []res
	var group bytes.Buffer
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	le := binary.LittleEndian
	binary.Write(&group, le, [3]uint16{0, 1, uint16(len(sizes))})
	for i, s := range sizes {
		var p bytes.Buffer
		if err := png.Encode(&p, doc.Rasterize(s, s, color.RGBA{A: 255}, false)); err != nil {
			return err
		}
		id := uint32(i + 1)
		list = append(list, res{rtIcon, id, p.Bytes()})
		dim := byte(s)
		if s >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		binary.Write(&group, le, uint16(1))
		binary.Write(&group, le, uint16(32))
		binary.Write(&group, le, uint32(p.Len()))
		binary.Write(&group, le, uint16(id))
	}
	list = append(list, res{rtGroupIcon, 1, group.Bytes()}, res{rtManifest, 1, []byte(manifest)})
	obj, err := coff(list, arch)
	if err != nil {
		return err
	}
	return os.WriteFile(out, obj, 0o644)
}

// coff собирает объект с секцией .rsrc.
//
// Дерево: тип → id → язык → запись данных; типы и id по возрастанию.
func coff(list []res, arch string) ([]byte, error) {
	var machine, relType uint16
	switch arch {
	case "amd64":
		machine, relType = 0x8664, 3 // IMAGE_REL_AMD64_ADDR32NB
	case "arm64":
		machine, relType = 0xAA64, 2 // IMAGE_REL_ARM64_ADDR32NB
	case "386":
		machine, relType = 0x14C, 7 // IMAGE_REL_I386_DIR32NB
	default:
		return nil, fmt.Errorf("архитектура %q", arch)
	}
	var types []uint32
	byType := map[uint32][]int{}
	for i, r := range list {
		if _, ok := byType[r.typ]; !ok {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], i)
	}

	// размеры частей дерева
	const dirHdr, entry, dataEntry = 16, 8, 16
	rootSize := dirHdr + entry*len(types)
	off := rootSize
	typeDirOff := map[uint32]int{}
	for _, t := range types {
		typeDirOff[t] = off
		off += dirHdr + entry*len(byType[t])
	}
	langDirOff := make([]int, len(list))
	for _, t := range types {
		for _, i := range byType[t] {
			langDirOff[i] = off
			off += dirHdr + entry
		}
	}
	dataEntOff := make([]int, len(list))
	for i := range list {
		dataEntOff[i] = off
		off += dataEntry
	}
	blobOff := make([]int, len(list))
	for i, r := range list {
		off = (off + 7) &^ 7
		blobOff[i] = off
		off += len(r.data)
	}
	sec := make([]byte, (off+7)&^7)
	le := binary.LittleEndian
	dir := func(at, n int) { le.PutUint16(sec[at+14:], uint16(n)) }
	ent := func(at int, id uint32, target int, sub bool) {
		le.PutUint32(sec[at:], id)
		v := uint32(target)
		if sub {
			v |= 1 << 31
		}
		le.PutUint32(sec[at+4:], v)
	}
	dir(0, len(types))
	for k, t := range types {
		ent(dirHdr+k*entry, t, typeDirOff[t], true)
		dir(typeDirOff[t], len(byType[t]))
		for j, i := range byType[t] {
			ent(typeDirOff[t]+dirHdr+j*entry, list[i].id, langDirOff[i], true)
			dir(langDirOff[i], 1)
			ent(langDirOff[i]+dirHdr, langEnUS, dataEntOff[i], false)
		}
	}
	var relocs []int
	for i, r := range list {
		le.PutUint32(sec[dataEntOff[i]:], uint32(blobOff[i])) // RVA правит компоновщик
		le.PutUint32(sec[dataEntOff[i]+4:], uint32(len(r.data)))
		relocs = append(relocs, dataEntOff[i])
		copy(sec[blobOff[i]:], r.data)
	}

	const fileHdr, secHdr = 20, 40
	rawPtr := fileHdr + secHdr
	relPtr := rawPtr + len(sec)
	symPtr := relPtr + 10*len(relocs)
	var b bytes.Buffer
	binary.Write(&b, le, machine)
	binary.Write(&b, le, uint16(1))
	binary.Write(&b, le, uint32(0))
	binary.Write(&b, le, uint32(symPtr))
	binary.Write(&b, le, uint32(1))
	binary.Write(&b, le, uint16(0))
	binary.Write(&b, le, uint16(0))
	b.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&b, le, uint32(0))
	binary.Write(&b, le, uint32(0))
	binary.Write(&b, le, uint32(len(sec)))
	binary.Write(&b, le, uint32(rawPtr))
	binary.Write(&b, le, uint32(relPtr))
	binary.Write(&b, le, uint32(0))
	binary.Write(&b, le, uint16(len(relocs)))
	binary.Write(&b, le, uint16(0))
	binary.Write(&b, le, uint32(0x40000040)) // INITIALIZED_DATA | MEM_READ
	b.Write(sec)
	for _, r := range relocs {
		binary.Write(&b, le, uint32(r))
		binary.Write(&b, le, uint32(0))
		binary.Write(&b, le, relType)
	}
	b.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&b, le, uint32(0))
	binary.Write(&b, le, int16(1))
	binary.Write(&b, le, uint16(0))
	b.Write([]byte{3, 0}) // IMAGE_SYM_CLASS_STATIC, без доп. записей
	binary.Write(&b, le, uint32(4))
	return b.Bytes(), nil
}
