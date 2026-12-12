package main

import (
	"bytes"
	"encoding/binary"
	"strings"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// DemoEntry — запись синтетического образа.
type DemoEntry struct {
	Path   string
	Mode   uint32
	Ino    uint32
	Data   []byte // файл
	Target string // ссылка
	Dev    uint32 // устройство
	Rdev   uint32
}

var le = binary.LittleEndian

func align4(n int) int { return (n + 3) &^ 3 }

// BuildImagefs собирает голый little-endian imagefs без сжатия.
func BuildImagefs(entries []DemoEntry, mountpoint string, bootIno, scriptIno uint32, mtime uint32) []byte {
	hdrLen := align4(qnxifs.ImageHeaderSize + len(mountpoint) + 1)
	sizeOf := func(e DemoEntry) int {
		switch e.Mode & qnxifs.SIfmt {
		case qnxifs.SIfreg:
			return align4(32 + len(e.Path) + 1)
		case qnxifs.SIfdir:
			return align4(24 + len(e.Path) + 1)
		case qnxifs.SIflnk:
			return align4(28 + len(e.Path) + 1 + len(e.Target) + 1)
		default:
			return align4(32 + len(e.Path) + 1)
		}
	}
	dirLen := 0
	for _, e := range entries {
		dirLen += sizeOf(e)
	}
	hdrDirSize := hdrLen + dirLen + 4
	offsets := make([]int, len(entries))
	cur := hdrDirSize
	for i, e := range entries {
		if e.Mode&qnxifs.SIfmt == qnxifs.SIfreg {
			offsets[i] = cur
			cur = align4(cur + len(e.Data))
		}
	}
	imageSize := cur + 4
	fs := make([]byte, imageSize)

	copy(fs, qnxifs.ImageSignature)
	fs[7] = 0 // little-endian
	le.PutUint32(fs[8:], uint32(imageSize))
	le.PutUint32(fs[12:], uint32(hdrDirSize))
	le.PutUint32(fs[16:], uint32(hdrLen))
	le.PutUint32(fs[20:], bootIno)
	le.PutUint32(fs[36:], scriptIno)
	copy(fs[qnxifs.ImageHeaderSize:], mountpoint)

	pos := hdrLen
	for i, e := range entries {
		size := sizeOf(e)
		d := fs[pos : pos+size]
		le.PutUint16(d[0:], uint16(size))
		le.PutUint32(d[4:], e.Ino)
		le.PutUint32(d[8:], e.Mode)
		le.PutUint32(d[20:], mtime)
		switch e.Mode & qnxifs.SIfmt {
		case qnxifs.SIfreg:
			le.PutUint32(d[24:], uint32(offsets[i]))
			le.PutUint32(d[28:], uint32(len(e.Data)))
			copy(d[32:], e.Path)
			copy(fs[offsets[i]:], e.Data)
		case qnxifs.SIfdir:
			copy(d[24:], e.Path)
		case qnxifs.SIflnk:
			le.PutUint16(d[24:], uint16(len(e.Path)+1))
			le.PutUint16(d[26:], uint16(len(e.Target)+1))
			copy(d[28:], e.Path)
			copy(d[28+len(e.Path)+1:], e.Target)
		default:
			le.PutUint32(d[24:], e.Dev)
			le.PutUint32(d[28:], e.Rdev)
			copy(d[32:], e.Path)
		}
		pos += size
		if e.Ino == bootIno && e.Mode&qnxifs.SIfmt == qnxifs.SIfreg {
			bindBoot(fs[offsets[i]:offsets[i]+len(e.Data)], demoImagePaddr+demoStartup+uint32(offsets[i]))
		}
	}
	sum := qnxifs.ChecksumRegion(fs[:imageSize-4], qnxifs.LittleEndian)
	le.PutUint32(fs[imageSize-4:], sum)
	return fs
}

// Адрес образа демо: image_paddr и размер startup.
const (
	demoImagePaddr = 0x0010_0000
	demoStartup    = 256
)

// bindBoot привязывает сегменты ELF32 LE к адресу addr, как mkifs.
func bindBoot(b []byte, addr uint32) {
	if len(b) < 52 || string(b[:5]) != "\x7fELF\x01" || b[5] != 1 {
		return
	}
	phoff, n := int(le.Uint32(b[28:])), int(le.Uint16(b[44:]))
	for i := 0; i < n && phoff+(i+1)*32 <= len(b); i++ {
		p := b[phoff+i*32:]
		if le.Uint32(p) == 1 {
			le.PutUint32(p[12:], addr+le.Uint32(p[4:]))
		}
	}
}

// WrapStartup добавляет startup-заголовок без сжатия.
func WrapStartup(fs []byte) []byte {
	const startupSize = demoStartup
	out := make([]byte, startupSize, startupSize+len(fs))
	copy(out, []byte{0xEB, 0x7E, 0xFF, 0x00})
	le.PutUint16(out[4:], 1)  // version
	out[6] = 0                // flags1: LE, без сжатия
	le.PutUint16(out[8:], 64) // header_size
	le.PutUint16(out[10:], 3) // machine
	le.PutUint32(out[12:], 0x0010_0100)
	le.PutUint32(out[20:], demoImagePaddr)
	le.PutUint32(out[24:], 0x0010_0000)
	le.PutUint32(out[28:], 0x0040_0000)
	le.PutUint32(out[32:], startupSize)
	le.PutUint32(out[36:], uint32(startupSize+len(fs)))
	le.PutUint32(out[40:], 0x0010_0000+startupSize)
	le.PutUint32(out[44:], uint32(len(fs)))
	copy(out[64:], "QNX demo startup code")
	sum := qnxifs.ChecksumRegion(out[:startupSize-4], qnxifs.LittleEndian)
	le.PutUint32(out[startupSize-4:], sum)
	return append(out, fs...)
}

func demoBinary(n int, seed uint32) []byte {
	b := make([]byte, n)
	copy(b, "\x7fELF\x01\x01\x01")
	x := seed
	for i := 24; i < n; i++ {
		x = x*1664525 + 1013904223
		b[i] = byte(x >> 24)
	}
	if n >= 24 {
		copy(b[16:], []byte{2, 0, 62, 0, 1, 0, 0, 0}) // EXEC, x86-64
	}
	return b
}

// demoELF — программа ELF32 LE: два сегмента, два раздела.
func demoELF(machine, typ uint16, seed byte) []byte {
	const hdr, ph, sh = 52, 32, 40
	phEnd := hdr + 2*ph
	textEnd := phEnd + 400
	dataEnd := textEnd + 120
	b := make([]byte, dataEnd)
	for i := phEnd; i < dataEnd; i++ {
		b[i] = byte(i*7) + seed
	}
	copy(b, "\x7fELF\x01\x01\x01")
	vbase := uint32(0x08048000)
	if typ == 3 {
		vbase = 0
	}
	le.PutUint16(b[16:], typ)
	le.PutUint16(b[18:], machine)
	le.PutUint32(b[20:], 1)
	le.PutUint32(b[24:], vbase+uint32(phEnd))
	le.PutUint32(b[28:], hdr)
	le.PutUint16(b[40:], hdr)
	le.PutUint16(b[42:], ph)
	le.PutUint16(b[44:], 2)
	put := func(at int, v ...uint32) {
		for k, x := range v {
			le.PutUint32(b[at+k*4:], x)
		}
	}
	put(hdr, 1, 0, vbase, vbase, uint32(textEnd), uint32(textEnd), 5, 0x1000)
	dva := vbase + 0x1000 + uint32(textEnd)
	put(hdr+ph, 1, uint32(textEnd), dva, dva, 120, 200, 6, 0x1000)
	secs := []struct {
		name string
		body []byte
	}{{".comment", []byte("demo builder\x00")}, {"QNX_info", []byte("DESCRIPTION=demo\x00")}}
	strtab := []byte{0}
	var names, offs []int
	for _, s := range secs {
		names = append(names, len(strtab))
		strtab = append(append(strtab, s.name...), 0)
		offs = append(offs, len(b))
		b = append(b, s.body...)
	}
	shName := len(strtab)
	strtab = append(strtab, ".shstrtab\x00"...)
	strOff := len(b)
	b = append(b, strtab...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	shoff, n := len(b), len(secs)+2
	b = append(b, make([]byte, n*sh)...)
	for i, s := range secs {
		put(shoff+(i+1)*sh, uint32(names[i]), 1, 0, 0, uint32(offs[i]), uint32(len(s.body)), 0, 0, 1, 0)
	}
	put(shoff+(n-1)*sh, uint32(shName), 3, 0, 0, uint32(strOff), uint32(len(strtab)), 0, 0, 1, 0)
	le.PutUint32(b[32:], uint32(shoff))
	le.PutUint16(b[46:], sh)
	le.PutUint16(b[48:], uint16(n))
	le.PutUint16(b[50:], uint16(n-1))
	return b
}

// demoScript — скомпилированный загрузочный сценарий демо.
func demoScript() []byte {
	path := []string{"PATH=/proc/boot:/bin"}
	s := &qnxifs.Script{Records: []qnxifs.ScriptRecord{
		{Type: qnxifs.ScriptDisplayMsg, Message: "Demo image starting\n"},
		{Type: qnxifs.ScriptExternal, Flags: qnxifs.ScriptFlagBackground, Name: "/proc/boot/devc-con", Args: []string{"devc-con", "-n2"}, Env: path},
		{Type: qnxifs.ScriptWaitfor, Path: "/dev/con1", Checks: 50},
		{Type: qnxifs.ScriptReopen, Path: "/dev/con1", Checks: 50},
		{Type: qnxifs.ScriptExternal, Flags: qnxifs.ScriptFlagBackground, Name: "logd", Args: []string{"logd"}, Env: path},
		{Type: qnxifs.ScriptProcmgrSymlink, Target: "/proc/boot/libc.so.6", Link: "/usr/lib/ldqnx.so.2"},
		{Type: qnxifs.ScriptExternal, Name: "/proc/boot/ksh", Args: []string{"ksh", "/etc/rc.d/rc.local"}, Env: path},
		{Type: qnxifs.ScriptExternal, Flags: qnxifs.ScriptFlagSession | qnxifs.ScriptFlagBackground, Name: "/proc/boot/ksh", Args: []string{"sh"}, Env: path},
	}}
	b, err := s.Encode()
	if err != nil {
		panic(err)
	}
	return b
}

// DemoEntries — содержимое встроенного демо-образа.
func DemoEntries() []DemoEntry {
	script := demoScript()
	rc := "#!/proc/boot/ksh\n/proc/boot/devc-con -n4 &\necho started\n"
	hosts := "127.0.0.1   localhost\n192.168.1.10 target\n"
	passwd := "root::0:0:Superuser:/root:/bin/sh\n"
	motd := "Добро пожаловать в демо-образ QNX!\nЭтот файл — проверка текста UTF-8.\n"
	readme := strings.Repeat("Строка журнала загрузки.\n", 40)
	return []DemoEntry{
		{Path: "", Mode: 0o040755, Ino: 1},
		{Path: "proc", Mode: 0o040755, Ino: 2},
		{Path: "proc/boot", Mode: 0o040755, Ino: 3},
		{Path: "proc/boot/procnto-smp-instr", Mode: 0o100755, Ino: 10, Data: demoELF(3, 2, 1)},
		{Path: "proc/boot/.script", Mode: 0o100644, Ino: 11, Data: script},
		{Path: "proc/boot/libc.so.6", Mode: 0o100755, Ino: 12, Data: demoBinary(70000, 2)},
		{Path: "proc/boot/libc.so", Mode: 0o120777, Ino: 13, Target: "libc.so.6"},
		{Path: "proc/boot/devc-con", Mode: 0o100755, Ino: 14, Data: demoBinary(3000, 3)},
		{Path: "proc/boot/ksh", Mode: 0o100755, Ino: 15, Data: demoBinary(2500, 9)},
		{Path: "proc/boot/logd", Mode: 0o100755, Ino: 16, Data: demoBinary(1500, 10)},
		{Path: "etc", Mode: 0o040755, Ino: 4},
		{Path: "etc/rc.d/rc.local", Mode: 0o100755, Ino: 23, Data: []byte(rc)},
		{Path: "etc/hosts", Mode: 0o100644, Ino: 20, Data: []byte(hosts)},
		{Path: "etc/passwd", Mode: 0o100600, Ino: 21, Data: []byte(passwd)},
		{Path: "etc/motd", Mode: 0o100644, Ino: 22, Data: []byte(motd)},
		{Path: "dev/con1", Mode: 0o020666, Ino: 30, Dev: 1, Rdev: 0x0401},
		{Path: "dev/hd0", Mode: 0o060640, Ino: 31, Dev: 1, Rdev: 0x0800},
		{Path: "usr/share/doc/boot.log", Mode: 0o100444, Ino: 40, Data: []byte(readme)},
		{Path: "bin/sh", Mode: 0o120777, Ino: 41, Target: "/proc/boot/ksh"},
		{Path: "tmp", Mode: 0o041777, Ino: 5},
	}
}

// DemoImage — встроенный образ: startup + imagefs.
func DemoImage() []byte {
	fs := BuildImagefs(DemoEntries(), "/", 10, 11, 1714557600)
	return WrapStartup(fs)
}

// DemoPadding — заполнитель 0xFF между образами демо-контейнера.
const DemoPadding = 2048

// DemoEntries2 — второй образ контейнера.
func DemoEntries2() []DemoEntry {
	return []DemoEntry{
		{Path: "", Mode: 0o040755, Ino: 1},
		{Path: "proc/boot/procnto-instr", Mode: 0o100755, Ino: 10, Data: demoELF(3, 2, 7)},
		{Path: "proc/boot/.script", Mode: 0o100644, Ino: 11, Data: []byte("[+script] .script = {\n    display_msg Образ восстановления\n}\n")},
		{Path: "etc/version", Mode: 0o100644, Ino: 12, Data: []byte("recovery 2.1\n")},
	}
}

// DemoContainer — файл с двумя загрузочными образами без сжатия.
func DemoContainer() []byte {
	first := WrapStartup(BuildImagefs(DemoEntries(), "/", 10, 11, 1714557600))
	second := WrapStartup(BuildImagefs(DemoEntries2(), "/", 10, 11, 1714557600))
	out := append([]byte(nil), first...)
	out = append(out, bytes.Repeat([]byte{0xFF}, DemoPadding)...)
	return append(out, second...)
}
