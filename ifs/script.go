package ifs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ScriptType is the type byte of a boot script record.
type ScriptType uint8

// Record types of the compiled boot script.
const (
	ScriptExternal       ScriptType = 0 // run a program
	ScriptWaitfor        ScriptType = 1 // wait for a path
	ScriptReopen         ScriptType = 2 // reopen stdio on a path
	ScriptDisplayMsg     ScriptType = 3 // print a message
	ScriptProcmgrSymlink ScriptType = 4 // create a process manager link
	ScriptExtschedAPS    ScriptType = 5 // adaptive partition; kept opaque
)

// Flag bits of ScriptExternal records.
const (
	ScriptFlagExtsched   = 0x01
	ScriptFlagSession    = 0x02
	ScriptFlagSchedSet   = 0x04
	ScriptFlagCPUSet     = 0x08
	ScriptFlagBackground = 0x20
	ScriptFlagKdebug     = 0x40
)

// ErrBadScript reports a boot script that cannot be decoded.
var ErrBadScript = errors.New("bad boot script")

// ScriptRecord is one decoded boot script record.
//
// Which fields apply depends on Type. A record that does not
// re-encode to its own bytes (unknown type, odd padding) is Opaque:
// Data holds everything after the 4-byte header.
type ScriptRecord struct {
	Type  ScriptType
	Spare byte // fourth header byte

	// ScriptExternal.
	CPU, Flags       byte
	Extsched         [2]byte
	Policy, Priority byte
	Name             string   // program path or bare name
	Args             []string // argv, argv[0] included
	Env              []string // NAME=value

	Checks  uint16 // ScriptWaitfor, ScriptReopen: polls
	Path    string // ScriptWaitfor, ScriptReopen
	Message string // ScriptDisplayMsg
	Target  string // ScriptProcmgrSymlink: existing path
	Link    string // ScriptProcmgrSymlink: new name

	Opaque bool
	Data   []byte
}

// Script is a decoded compiled boot script.
type Script struct {
	Records []ScriptRecord
	Trailer []byte // terminator and after; nil writes a terminator
}

// ParseScript decodes a compiled boot script losslessly.
//
// Records are a size (low, high byte), a type and a spare byte,
// then type-specific bytes and NUL-terminated strings, padded with
// zeros to 4 bytes; a zero size ends the list. All fields are bytes
// or explicit low/high pairs, so order does not change decoding.
func ParseScript(data []byte, order binary.ByteOrder) (*Script, error) {
	_ = order
	s := &Script{}
	pos := 0
	for pos < len(data) {
		if pos+4 > len(data) {
			return nil, fmt.Errorf("%w: truncated record header at %#x", ErrBadScript, pos)
		}
		size := int(data[pos]) | int(data[pos+1])<<8
		if size == 0 {
			break
		}
		if size < 4 || pos+size > len(data) {
			return nil, fmt.Errorf("%w: record at %#x has size %d", ErrBadScript, pos, size)
		}
		raw := data[pos : pos+size]
		r := decodeRecord(raw)
		if enc, err := r.encode(); err != nil || !bytes.Equal(enc, raw) {
			r = ScriptRecord{Type: ScriptType(raw[2]), Spare: raw[3], Opaque: true, Data: append([]byte(nil), raw[4:]...)}
		}
		s.Records = append(s.Records, r)
		pos += size
	}
	s.Trailer = bytes.Clone(data[pos:])
	return s, nil
}

// cstrings splits NUL-terminated strings; ok is false on leftovers.
func cstrings(b []byte, n int) ([]string, []byte, bool) {
	var out []string
	for range n {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			return nil, nil, false
		}
		out = append(out, string(b[:i]))
		b = b[i+1:]
	}
	return out, b, true
}

func decodeRecord(raw []byte) ScriptRecord {
	r := ScriptRecord{Type: ScriptType(raw[2]), Spare: raw[3]}
	b := raw[4:]
	bad := ScriptRecord{Opaque: true}
	switch r.Type {
	case ScriptExternal:
		if len(b) < 8 {
			return bad
		}
		r.CPU, r.Flags = b[0], b[1]
		copy(r.Extsched[:], b[2:4])
		r.Policy, r.Priority = b[4], b[5]
		argc, envc := int(b[6]), int(b[7])
		s, _, ok := cstrings(b[8:], 1+argc+envc)
		if !ok {
			return bad
		}
		r.Name, r.Args, r.Env = s[0], s[1:1+argc], s[1+argc:]
	case ScriptWaitfor, ScriptReopen:
		if len(b) < 2 {
			return bad
		}
		r.Checks = uint16(b[0]) | uint16(b[1])<<8
		s, _, ok := cstrings(b[2:], 1)
		if !ok {
			return bad
		}
		r.Path = s[0]
	case ScriptDisplayMsg:
		s, _, ok := cstrings(b, 1)
		if !ok {
			return bad
		}
		r.Message = s[0]
	case ScriptProcmgrSymlink:
		s, _, ok := cstrings(b, 2)
		if !ok {
			return bad
		}
		r.Target, r.Link = s[0], s[1]
	default:
		return bad
	}
	return r
}

func putStrings(b []byte, s ...string) ([]byte, error) {
	for _, x := range s {
		if strings.IndexByte(x, 0) >= 0 {
			return nil, fmt.Errorf("%w: NUL in %q", ErrBadScript, x)
		}
		b = append(append(b, x...), 0)
	}
	return b, nil
}

// encode returns the record bytes, padded to 4.
func (r *ScriptRecord) encode() ([]byte, error) {
	b := []byte{0, 0, byte(r.Type), r.Spare}
	var err error
	switch {
	case r.Opaque:
		b = append(b, r.Data...)
	case r.Type == ScriptExternal:
		if len(r.Args) > 255 || len(r.Env) > 255 {
			return nil, fmt.Errorf("%w: too many arguments", ErrBadScript)
		}
		b = append(b, r.CPU, r.Flags, r.Extsched[0], r.Extsched[1], r.Policy, r.Priority, byte(len(r.Args)), byte(len(r.Env)))
		b, err = putStrings(b, append(append([]string{r.Name}, r.Args...), r.Env...)...)
	case r.Type == ScriptWaitfor || r.Type == ScriptReopen:
		b = append(b, byte(r.Checks), byte(r.Checks>>8))
		b, err = putStrings(b, r.Path)
	case r.Type == ScriptDisplayMsg:
		b, err = putStrings(b, r.Message)
	case r.Type == ScriptProcmgrSymlink:
		b, err = putStrings(b, r.Target, r.Link)
	default:
		return nil, fmt.Errorf("%w: type %d needs Opaque data", ErrBadScript, r.Type)
	}
	if err != nil {
		return nil, err
	}
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	if len(b) > 0xffff {
		return nil, fmt.Errorf("%w: record of %d bytes", ErrBadScript, len(b))
	}
	b[0], b[1] = byte(len(b)), byte(len(b)>>8)
	return b, nil
}

// Encode returns the script bytes or an error for an invalid record.
func (s *Script) Encode() ([]byte, error) {
	var out []byte
	for i := range s.Records {
		b, err := s.Records[i].encode()
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		out = append(out, b...)
	}
	if s.Trailer == nil {
		return append(out, 0, 0, 0, 0), nil
	}
	return append(out, s.Trailer...), nil
}

// Bytes returns the script bytes; invalid records give nil.
//
// A parsed, unchanged script gives back its input byte for byte.
func (s *Script) Bytes() []byte {
	b, err := s.Encode()
	if err != nil {
		return nil
	}
	return b
}

// Script returns the image's boot script and its entry.
func (ed *Editor) Script() (*Script, *Entry, bool) {
	e := ed.scriptEntry()
	if e == nil {
		return nil, nil, false
	}
	b, ok := ed.view.FileBytes(e)
	if !ok {
		return nil, nil, false
	}
	s, err := ParseScript(b, ed.view.Endian.order())
	if err != nil {
		return nil, e, false
	}
	return s, e, true
}

func (ed *Editor) scriptEntry() *Entry {
	si := ed.view.Header.ScriptIno & inoNumberMask
	if si == 0 {
		return nil
	}
	for i := range ed.view.Entries {
		e := &ed.view.Entries[i]
		if e.Kind == KindFile && e.Ino&inoNumberMask == si {
			return e
		}
	}
	return nil
}

// String renders the record like a build file line.
func (r *ScriptRecord) String() string {
	if r.Opaque {
		return fmt.Sprintf("# record type %d, %d bytes: % x", r.Type, len(r.Data)+4, r.Data)
	}
	switch r.Type {
	case ScriptWaitfor, ScriptReopen:
		name := "waitfor"
		if r.Type == ScriptReopen {
			name = "reopen"
		}
		return fmt.Sprintf("%s %s %s", name, quoteArg(r.Path), checksText(r.Checks))
	case ScriptDisplayMsg:
		return "display_msg " + quoteArg(strings.TrimSuffix(r.Message, "\n"))
	case ScriptProcmgrSymlink:
		return fmt.Sprintf("procmgr_symlink %s %s", quoteArg(r.Target), quoteArg(r.Link))
	}
	var mods []string
	if r.Flags&ScriptFlagSession != 0 {
		mods = append(mods, "+session")
	}
	if r.Flags&ScriptFlagSchedSet != 0 {
		pol := map[byte]string{1: "f", 2: "r", 3: "o", 4: "s"}[r.Policy]
		if pol == "" {
			pol = fmt.Sprintf("/policy%d", r.Policy)
		}
		mods = append(mods, fmt.Sprintf("pri=%d%s", r.Priority, pol))
	}
	if r.Flags&ScriptFlagCPUSet != 0 {
		mods = append(mods, fmt.Sprintf("cpu=%d", r.CPU))
	}
	if r.Flags&ScriptFlagKdebug != 0 {
		mods = append(mods, "+kdebug")
	}
	if r.Flags&ScriptFlagExtsched != 0 || r.Extsched != [2]byte{} {
		mods = append(mods, fmt.Sprintf("extsched=%x", r.Extsched))
	}
	if rest := r.Flags &^ (ScriptFlagSession | ScriptFlagSchedSet | ScriptFlagCPUSet | ScriptFlagKdebug | ScriptFlagExtsched | ScriptFlagBackground); rest != 0 {
		mods = append(mods, fmt.Sprintf("flags=%#x", rest))
	}
	var w []string
	if len(mods) > 0 {
		w = append(w, "["+strings.Join(mods, " ")+"]")
	}
	for _, e := range r.Env {
		w = append(w, quoteArg(e))
	}
	w = append(w, quoteArg(r.Name))
	if len(r.Args) == 0 || r.Args[0] != baseName(r.Name) {
		a0 := "(none)"
		if len(r.Args) > 0 {
			a0 = quoteArg(r.Args[0])
		}
		w = append(w, "#argv0="+a0)
	}
	for _, a := range r.Args[min(1, len(r.Args)):] {
		w = append(w, quoteArg(a))
	}
	if r.Flags&ScriptFlagBackground != 0 {
		w = append(w, "&")
	}
	return strings.Join(w, " ")
}

// checksText shows polls as seconds, ten per second.
func checksText(c uint16) string {
	return strconv.FormatFloat(float64(c)/10, 'f', -1, 64)
}

func baseName(p string) string { return p[strings.LastIndexByte(p, '/')+1:] }

func quoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\"'\\#&[]") {
		return s
	}
	return strconv.Quote(s)
}

// String renders the script like a build file.
func (s *Script) String() string {
	var b strings.Builder
	for i := range s.Records {
		b.WriteString(s.Records[i].String())
		b.WriteByte('\n')
	}
	if !bytes.Equal(s.Trailer, []byte{0, 0, 0, 0}) {
		fmt.Fprintf(&b, "# trailer: % x\n", s.Trailer)
	}
	return b.String()
}
