package main

import (
	"strings"

	"github.com/oops1/qnxfs/efs"
	"github.com/oops1/qnxfs/lzo"
	"github.com/oops1/qnxfs/ucl"
)

// Синтетический флеш-образ EFS: little-endian, блоки 4 КиБ.
const (
	efsPow2     = 12
	efsAlign    = 2
	efsNull     = 0xffff
	efsChunk    = 700 // байт текста на экстент
	efsDemoTime = 1714557600
)

type efsBHead struct {
	typ        efs.ExtType
	off, size  int
	next, supr efs.ExtPtr
}

type efsUnit struct {
	logi  uint16
	buf   []byte
	heads []efsBHead
	top   int
}

// efsBuilder собирает флеш-образ из дерева.
type efsBuilder struct {
	units  []*efsUnit
	byLogi map[uint16]*efsUnit
	cur    uint16
	maxL   uint16
	root   efs.ExtPtr
	noECC  bool // headers without ECC (all FF)
}

// EFSNode — узел дерева демо-образа EFS.
type EFSNode struct {
	Name     string
	Mode     uint16
	Data     []byte
	Kids     []*EFSNode
	Compress bool
	UCL      bool // UCL instead of LZO
}

// newEFSBuilder: logi[i] — логический номер, 0xffff — запасной.
func newEFSBuilder(logi []uint16) *efsBuilder {
	b := &efsBuilder{byLogi: map[uint16]*efsUnit{}, cur: 1}
	for _, l := range logi {
		u := &efsUnit{logi: l, buf: make([]byte, 1<<efsPow2)}
		for i := range u.buf {
			u.buf[i] = 0xff
		}
		b.units = append(b.units, u)
		info := make([]byte, 16)
		le.PutUint16(info, 16)
		info[2], info[3] = 'L', 0xff
		le.PutUint16(info[4:], efsPow2)
		le.PutUint16(info[6:], 0xffff)
		le.PutUint32(info[8:], 7)
		le.PutUint16(info[12:], 1)
		le.PutUint16(info[14:], 2)
		b.place(u, efs.ExtSys, info)
		if l == efsNull {
			continue
		}
		b.byLogi[l] = u
		b.maxL = max(b.maxL, l)
		t := make([]byte, 24)
		le.PutUint16(t, 24)
		le.PutUint16(t[2:], l)
		le.PutUint32(t[4:], 1)
		for i := 8; i < 24; i++ {
			t[i] = byte(l) ^ byte(i)
		}
		b.place(u, efs.ExtSys, t)
	}
	b.place(b.byLogi[1], efs.ExtSys, make([]byte, 24)) // загрузочная запись
	return b
}

func alignUp(n, a int) int { return (n + a - 1) &^ (a - 1) }

func (b *efsBuilder) fits(u *efsUnit, n int) bool {
	off := alignUp(u.top, 1<<efsAlign)
	return off+n <= len(u.buf)-(len(u.heads)+1)*efs.HeadSize
}

func (b *efsBuilder) place(u *efsUnit, typ efs.ExtType, text []byte) int {
	off := alignUp(u.top, 1<<efsAlign)
	copy(u.buf[off:], text)
	u.top = off + len(text)
	u.heads = append(u.heads, efsBHead{typ: typ, off: off, size: len(text)})
	return len(u.heads) - 1
}

// add кладёт текст в первый блок с местом.
func (b *efsBuilder) add(typ efs.ExtType, text []byte) efs.ExtPtr {
	for ; b.cur <= b.maxL; b.cur++ {
		if u := b.byLogi[b.cur]; u != nil && b.fits(u, len(text)) {
			return efs.ExtPtr{Logical: b.cur, Index: uint16(b.place(u, typ, text))}
		}
	}
	panic("демо-образ EFS переполнен")
}

func (b *efsBuilder) head(p efs.ExtPtr) *efsBHead { return &b.byLogi[p.Logical].heads[p.Index] }

func (b *efsBuilder) data(content []byte) efs.ExtPtr {
	var first, prev efs.ExtPtr
	for len(content) > 0 {
		n := min(len(content), efsChunk)
		p := b.add(efs.ExtFile, content[:n])
		content = content[n:]
		if first.IsNull() {
			first = p
		} else {
			b.head(prev).next = p
		}
		prev = p
	}
	return first
}

func (b *efsBuilder) dirent(name string, mode uint16, first efs.ExtPtr) []byte {
	n := len(name) + 1
	nl := alignUp(n, 4)
	t := make([]byte, 8+nl+20)
	le.PutUint16(t, 8)
	t[3] = byte(n)
	le.PutUint16(t[4:], first.Logical)
	le.PutUint16(t[6:], first.Index)
	copy(t[8:], name)
	st := t[8+nl:]
	le.PutUint16(st, 20)
	le.PutUint16(st[2:], mode)
	le.PutUint32(st[4:], 0)
	le.PutUint32(st[8:], 0)
	le.PutUint32(st[12:], efsDemoTime)
	le.PutUint32(st[16:], efsDemoTime-86400)
	return t
}

// build пишет поддерево; возвращает указатель на dirent.
func (b *efsBuilder) build(n *EFSNode) efs.ExtPtr {
	first := efs.ExtPtr{Logical: efsNull, Index: efsNull}
	if n.Mode&0xf000 == 0x4000 {
		var prev efs.ExtPtr
		for i, k := range n.Kids {
			p := b.build(k)
			if i == 0 {
				first = p
			} else {
				b.head(prev).next = p
			}
			prev = p
		}
	} else if len(n.Data) > 0 {
		data := n.Data
		if n.Compress {
			data = inflatorPack(data, 1024, n.UCL)
		}
		first = b.data(data)
	}
	return b.add(efs.ExtDir, b.dirent(n.Name, n.Mode, first))
}

// bytes отдаёт готовый образ.
func (b *efsBuilder) bytes() []byte {
	u1 := b.byLogi[1]
	h := u1.heads[2]
	boot := u1.buf[h.off : h.off+h.size]
	le.PutUint16(boot, 24)
	boot[2], boot[3] = 3, 0
	copy(boot[4:], efs.Signature)
	le.PutUint16(boot[12:], 0)
	le.PutUint16(boot[14:], uint16(len(b.units)))
	le.PutUint16(boot[16:], 1)
	le.PutUint16(boot[18:], efsAlign)
	le.PutUint16(boot[20:], b.root.Logical)
	le.PutUint16(boot[22:], b.root.Index)
	var out []byte
	for _, u := range b.units {
		for i, h := range u.heads {
			hb := u.buf[len(u.buf)-efs.HeadSize*(i+1):][:efs.HeadSize]
			f := uint16(0xfcff) | uint16(h.typ)<<8
			f = f&^0x0070 | uint16(efs.CondAlloc)<<4
			f &^= 0x0001 // записан
			if i != len(u.heads)-1 {
				f &^= 0x0080
			}
			next, supr := h.next, h.supr
			if next.IsNull() {
				next = efs.ExtPtr{Logical: efsNull, Index: efsNull}
			} else {
				f &^= 0x0002
			}
			if supr.IsNull() {
				supr = efs.ExtPtr{Logical: efsNull, Index: efsNull}
			} else {
				f &^= 0x0004
			}
			for k := 0; k < 3; k++ {
				le.PutUint32(hb[4*k:], uint32(f))
			}
			for k := 12; k < 19; k++ {
				hb[k] = 0xff
			}
			raw := uint32(h.off >> efsAlign)
			hb[19] = byte(raw >> 16)
			le.PutUint16(hb[20:], uint16(raw))
			le.PutUint16(hb[22:], uint16(h.size))
			le.PutUint16(hb[24:], next.Logical)
			le.PutUint16(hb[26:], next.Index)
			le.PutUint16(hb[28:], supr.Logical)
			le.PutUint16(hb[30:], supr.Index)
			if !b.noECC {
				ecc := efs.HeaderECC(hb)
				copy(hb[12:15], ecc[:])
			}
		}
		out = append(out, u.buf...)
	}
	return out
}

// inflatorPack упаковывает данные в формат inflator.
func inflatorPack(content []byte, blk int, useUCL bool) []byte {
	out := make([]byte, 16)
	copy(out, efs.InflatorSignature)
	le.PutUint32(out[8:], uint32(len(content)))
	le.PutUint16(out[12:], uint16(blk))
	out[14] = efs.CompressLZO
	if useUCL {
		out[14] = efs.CompressUCL
	}
	var prevNext, prevU uint16
	for len(content) > 0 {
		n := min(len(content), blk)
		c := lzo.Compress(content[:n])
		if useUCL {
			c = ucl.CompressNRV2B(content[:n])
		}
		h := make([]byte, 8)
		next := uint16(len(c) + 8)
		le.PutUint16(h, prevNext)
		le.PutUint16(h[2:], next)
		le.PutUint16(h[4:], prevU)
		le.PutUint16(h[6:], uint16(n))
		out = append(append(out, h...), c...)
		prevNext, prevU = next, uint16(n)
		content = content[n:]
	}
	if useUCL {
		end := make([]byte, 8)
		le.PutUint16(end, prevNext)
		le.PutUint16(end[4:], prevU)
		out = append(out, end...)
	}
	return out
}

// BuildEFS собирает флеш-образ из дерева root.
func BuildEFS(root *EFSNode, logi []uint16) []byte {
	return buildEFS(root, logi, false)
}

func buildEFS(root *EFSNode, logi []uint16, noECC bool) []byte {
	b := newEFSBuilder(logi)
	b.noECC = noECC
	b.root = b.build(root)
	return b.bytes()
}

// DemoEFSText — содержимое сжатого файла демо-образа.
func DemoEFSText() string {
	return strings.Repeat("Параметр конфигурации: значение по умолчанию.\n", 60)
}

// DemoEFSTree — дерево демо-образа EFS.
func DemoEFSTree() *EFSNode {
	dir := func(name string, kids ...*EFSNode) *EFSNode {
		return &EFSNode{Name: name, Mode: 0o040755, Kids: kids}
	}
	file := func(name string, mode uint16, data []byte) *EFSNode {
		return &EFSNode{Name: name, Mode: 0o100000 | mode, Data: data}
	}
	packed := file("settings.conf", 0o644, []byte(DemoEFSText()))
	packed.Compress = true
	defaults := file("defaults.ucl", 0o644, []byte(strings.Repeat("ключ = значение по умолчанию\n", 40)))
	defaults.Compress, defaults.UCL = true, true
	return dir("/mnt/flash",
		dir("bin",
			file("tool", 0o755, demoBinary(1800, 5)),
			&EFSNode{Name: "sh", Mode: 0o120777, Data: []byte("/proc/boot/ksh")},
		),
		dir("etc",
			file("motd", 0o644, []byte("Демо-образ флеш-файловой системы QNX.\nТолько чтение.\n")),
			file("hosts", 0o644, []byte("127.0.0.1 localhost\n")),
			packed,
			defaults,
		),
		dir("lib", file("libdemo.so.1", 0o755, demoBinary(1200, 6))),
		dir("tmp"),
	)
}

// DemoEFS — встроенный флеш-образ: 6 блоков, один запасной.
func DemoEFS() []byte {
	return BuildEFS(DemoEFSTree(), demoEFSUnits)
}

var demoEFSUnits = []uint16{1, 2, 3, 4, 5, efsNull}

// DemoEFSNoECC — тот же образ без ECC в заголовках.
func DemoEFSNoECC() []byte {
	return buildEFS(DemoEFSTree(), demoEFSUnits, true)
}
