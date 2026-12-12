// Command qnxfs inspects and edits QNX IFS and EFS images.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

const usage = `usage:
  qnxfs [-format F] [-image N] info    [-image N] IMAGE
  qnxfs [-format F] [-image N] ls      [-image N] IMAGE
  qnxfs [-format F] [-image N] cat     [-image N] [-raw] IMAGE PATH
  qnxfs [-format F] [-image N] extract [-image N] IMAGE DIR
  qnxfs [-format F] [-image N] rm      [-image N] [-r] [-o OUT] [-no-backup] [-force-boot] IMAGE PATH...
  qnxfs [-format F] [-image N] replace [-image N] [-o OUT] [-no-backup] [-elf E] [-force-boot] IMAGE PATH FILE
  qnxfs             [-image N] mark    [-image N] [-o OUT] [-no-backup] [-kind K] [-version N] [-raw W] IMAGE
  qnxfs [-format F]            compact [-o OUT] [-no-backup] IMAGE
  qnxfs [-format F] [-image N] add     [-image N] [-o OUT] [-no-backup] [-mode M] [-uid N] [-gid N] [-z] [-elf E] [-r] [-force-boot] IMAGE DEST LOCAL
  qnxfs [-format F] [-image N] mkdir   [-image N] [-o OUT] [-no-backup] [-mode M] [-uid N] [-gid N] [-p] IMAGE PATH
  qnxfs [-format F] [-image N] mv      [-image N] [-o OUT] [-no-backup] [-script] [-text] [-n] [-force-boot] IMAGE SRC DST
  qnxfs             [-image N] script  [-image N] IMAGE

-format auto|ifs|efs selects the image format (default auto: EFS flash
filesystems are detected by content, anything else is read as IFS).
-image N selects the N-th bootable image of an IFS file (default 1);
an EFS file holds one filesystem, so N must be 1.
-raw (cat, EFS only) writes stored bytes instead of decompressed content.
EFS edits keep the file length: replace refills the file's extents
and appends new ones in free unit space (UCL-compressed files are
recompressed, LZO ones stored uncompressed); rm marks extents deleted.
compact (EFS only) repacks units to regain that space; replace and add
compact by themselves when needed. add and mkdir create entries: add
copies LOCAL (a file, or with -r a directory tree) to DEST with the
local modification time; -z (EFS only) stores files UCL-compressed;
-mode, -uid and -gid default to the siblings' mode and the parent's
owner; mkdir -p creates missing parents. mv renames or moves an entry
with its subtree; a DST that is a directory receives SRC under its own
name, like mv. In IFS images new data is appended, the dirent table
grows in place or moves to the image end. IFS mv warns about paths
naming SRC in the boot script and in text scripts; -script and -text
rewrite them in the same atomic edit, -n only lists them. script (IFS
only) prints the compiled boot script like a build file. -elf (IFS add and replace) handles ELF programs and libraries:
raw (default) stores them as given; process prepares them like mkifs
(sections stripped, placed and addressed to run in place) or fails;
auto processes ELF files of the image's machine and stores the rest raw.
mark (IFS only) prints the image mark kept by some boot loaders in the
startup header; -kind application|emergency|none, -version N or -raw W
(whole word) set it. Only the mark and the checksum words change.
The boot program (procnto) is bound by mkifs to its address in the
image: replace accepts only a file bound to the same addresses that
fits in place, rm refuses it and the boot script, and -elf never
processes it. -force-boot (rm, replace, add, mv) lifts the first two.
IFS edits write the whole file back. Flags go before positional arguments.
PATH may omit the leading "/" (Git Bash rewrites /etc/... into a Windows path).
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// imageFlag is the 1-based image index and whether it was given.
type imageFlag struct {
	n      int
	set    bool
	format string
}

// formatFlag is the -format value stored in an imageFlag.
type formatFlag struct{ f *imageFlag }

func (v formatFlag) String() string {
	if v.f == nil || v.f.format == "" {
		return "auto"
	}
	return v.f.format
}

func (v formatFlag) Set(s string) error {
	switch s {
	case "auto", "ifs", "efs":
		v.f.format = s
		return nil
	}
	return errors.New("must be auto, ifs or efs")
}

func (f *imageFlag) String() string {
	if f == nil {
		return "1"
	}
	return strconv.Itoa(f.n)
}

func (f *imageFlag) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return errors.New("must be a positive number")
	}
	f.n, f.set = n, true
	return nil
}

// run executes one command and returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	sel := &imageFlag{n: 1, format: "auto"}
	global := newFlags("qnxfs", stderr)
	global.Var(sel, "image", "bootable image number, 1-based")
	global.Var(formatFlag{sel}, "format", "image format: auto, ifs or efs")
	if err := global.Parse(args); err != nil {
		fmt.Fprint(stderr, usage)
		return 2
	}
	args = global.Args()
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmds := map[string]func([]string, *imageFlag, io.Writer, io.Writer) error{
		"info": cmdInfo, "ls": cmdLs, "cat": cmdCat, "extract": cmdExtract,
		"rm": cmdRm, "replace": cmdReplace, "compact": cmdCompact, "mark": cmdMark,
		"add": cmdAdd, "mkdir": cmdMkdir, "mv": cmdMv, "script": cmdScript,
	}
	fn, ok := cmds[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "unknown command %q\n%s", args[0], usage)
		return 2
	}
	if err := fn(args[1:], sel, stdout, stderr); err != nil {
		var ue usageError
		if errors.As(err, &ue) {
			fmt.Fprintf(stderr, "%s\n%s", err, usage)
			return 2
		}
		fmt.Fprintf(stderr, "qnxfs %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

type usageError string

func (u usageError) Error() string { return string(u) }

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// cmdFlags parses a subcommand's flags, including -image.
func cmdFlags(name string, args []string, sel *imageFlag, stderr io.Writer, extra func(*flag.FlagSet)) (*flag.FlagSet, error) {
	fs := newFlags(name, stderr)
	fs.Var(sel, "image", "bootable image number, 1-based")
	fs.Var(formatFlag{sel}, "format", "image format: auto, ifs or efs")
	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, usageError(err.Error())
	}
	return fs, nil
}

// loaded is a file with the selected image parsed.
type loaded struct {
	data  []byte
	locs  []qnxifs.ImageLocation
	index int // 0-based into locs; -1 when bare
	img   *qnxifs.Image
	efs   *efs.Image // set for EFS files
}

// load reads a file and parses the selected image.
func load(path string, sel *imageFlag) (*loaded, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	l := &loaded{data: data, index: -1}
	if sel.format == "efs" || sel.format != "ifs" && efs.Detect(data) {
		if sel.n != 1 {
			return nil, errors.New("-image applies to IFS files only; an EFS file holds one filesystem")
		}
		if l.efs, err = efs.Parse(data); err != nil {
			return nil, fmt.Errorf("EFS: %w", err)
		}
		return l, nil
	}
	if !bytes.HasPrefix(data, []byte(qnxifs.ImageSignature)) {
		l.locs = qnxifs.ScanImages(data)
	}
	if len(l.locs) == 0 {
		if sel.n != 1 {
			return nil, fmt.Errorf("image %d requested, but the file has no bootable images", sel.n)
		}
		img, err := qnxifs.Parse(data)
		if err != nil {
			bare, err2 := qnxifs.ParseImagefs(data)
			if err2 != nil {
				return nil, err
			}
			img = bare
		}
		l.img = img
		return l, nil
	}
	if sel.n > len(l.locs) {
		return nil, fmt.Errorf("image %d requested, but the file has %d", sel.n, len(l.locs))
	}
	l.index = sel.n - 1
	if l.img, err = qnxifs.ParseAt(data, l.locs[l.index].Offset); err != nil {
		return nil, fmt.Errorf("image %d: %w", sel.n, err)
	}
	return l, nil
}

// padAfter counts 0xFF/0x00 filler after image i up to the next one.
func (l *loaded) padAfter(i int) int {
	end, next := l.locs[i].End, len(l.data)
	if i+1 < len(l.locs) {
		next = l.locs[i+1].Offset
	}
	gap := l.data[end:next]
	if len(gap) == 0 || gap[0] != 0xFF && gap[0] != 0x00 {
		return 0
	}
	n := 1
	for n < len(gap) && gap[n] == gap[0] {
		n++
	}
	return n
}

func positional(args []string, n int, what string) error {
	if len(args) != n {
		return usageError("expected " + what)
	}
	return nil
}

func cmdInfo(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	fs, err := cmdFlags("info", args, sel, stderr, nil)
	if err != nil {
		return err
	}
	if err := positional(fs.Args(), 1, "IMAGE"); err != nil {
		return err
	}
	l, err := load(fs.Arg(0), sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		infoEFS(stdout, l.efs)
		return nil
	}
	w := stdout
	if !sel.set && len(l.locs) > 0 {
		fmt.Fprintf(w, "bootable images:  %d\n", len(l.locs))
		for i, loc := range l.locs {
			fmt.Fprintf(w, "  #%d offset %#x end %#x, %s, stored %#x, padding after %#x\n",
				i+1, loc.Offset, loc.End, loc.Startup.Compress, loc.Startup.StoredSize, l.padAfter(i))
		}
		fmt.Fprintf(w, "image #%d:\n", l.index+1)
	}
	img := l.img
	if s := img.Startup; s != nil {
		fmt.Fprintf(w, "startup header:   offset %#x, %s endian, machine %d\n", img.StartupOffset, s.Endian, s.Machine)
		fmt.Fprintf(w, "  compression:    %s%s\n", s.Compress, map[bool]string{true: " (gzip framing)"}[img.GzipFramed])
		fmt.Fprintf(w, "  startup_size:   %#x\n  stored_size:    %#x\n  imagefs_size:   %#x\n", s.StartupSize, s.StoredSize, s.ImagefsSize)
		fmt.Fprintf(w, "  ram_paddr:      %#x\n  ram_size:       %#x\n  image_paddr:    %#x\n", s.RamPaddr, s.RamSize, s.ImagePaddr)
		if s.Zero0 != 0 || s.Reserved != [3]uint32{} {
			fmt.Fprintf(w, "  reserved:       %#x %#x %#x %#x\n", s.Zero0, s.Reserved[0], s.Reserved[1], s.Reserved[2])
		}
		fmt.Fprintf(w, "  mark:           %s\n", markText(*s))
		if c, ok := img.StartupChecksum(); ok {
			fmt.Fprintf(w, "  checksum:       %s\n", checksumText(c))
		}
		if c, ok := img.StoredChecksum(); ok {
			fmt.Fprintf(w, "  stored sum:     %s\n", checksumText(c))
		}
		if ed, err := qnxifs.NewEditor(img); err == nil {
			fmt.Fprintf(w, "  slack:          %s\n", slackText(ed))
		}
	} else {
		fmt.Fprintln(w, "startup header:   none (bare imagefs)")
	}
	h := img.Header
	fmt.Fprintf(w, "image header:     offset %#x, %s endian, flags %#x\n", img.HeaderOffset, img.Endian, h.Flags)
	fmt.Fprintf(w, "  image_size:     %#x\n  hdr_dir_size:   %#x\n  dir_offset:     %#x\n", h.ImageSize, h.HdrDirSize, h.DirOffset)
	fmt.Fprintf(w, "  mountpoint:     %q\n  boot_ino:       %v\n  script_ino:     %d\n", h.Mountpoint, h.BootIno, h.ScriptIno)
	if c, ok := img.ImageChecksum(); ok {
		fmt.Fprintf(w, "  checksum:       %s\n", checksumText(c))
	}
	if ed, err := qnxifs.NewEditor(img); err == nil {
		printBoot(w, ed)
	}
	counts := map[qnxifs.EntryKind]int{}
	for _, e := range img.Entries {
		counts[e.Kind]++
	}
	fmt.Fprintf(w, "entries:          %d", len(img.Entries))
	for k := qnxifs.KindDir; k <= qnxifs.KindSocket; k++ {
		if counts[k] > 0 {
			fmt.Fprintf(w, ", %s %d", k, counts[k])
		}
	}
	fmt.Fprintf(w, "\nomitted dirents:  %d\n", len(img.Omitted))
	return nil
}

// printBoot lists boot entries and their bound addresses.
func printBoot(w io.Writer, ed *qnxifs.Editor) {
	for _, e := range ed.BootEntries() {
		fmt.Fprintf(w, "boot program:     /%s, ino %#x, offset %#x, %d bytes\n", e.Path, e.Ino, e.Offset, e.Size)
		for i, sl := range ed.BootSlots(&e) {
			note := ""
			if sl.Formula {
				note = ", at its image address"
			}
			fmt.Fprintf(w, "  segment %d:      file %#x, paddr %#x, vaddr %#x, size %#x%s\n", i, sl.Offset, sl.Paddr, sl.Vaddr, sl.Filesz, note)
		}
	}
}

// slackText describes room for growth before following data.
func slackText(ed *qnxifs.Editor) string {
	s, bounded := ed.Slack()
	if !bounded {
		return "unbounded (image ends at end of file)"
	}
	return fmt.Sprintf("%d bytes of padding before following data", s)
}

func checksumText(c qnxifs.Checksums) string {
	state := "valid"
	if !c.Valid() {
		state = "INVALID"
	}
	return fmt.Sprintf("stored %#08x computed %#08x (%s)", c.Stored, c.Computed, state)
}

func modeString(e *qnxifs.Entry) string {
	t := map[qnxifs.EntryKind]byte{
		qnxifs.KindDir: 'd', qnxifs.KindFile: '-', qnxifs.KindSymlink: 'l', qnxifs.KindChar: 'c',
		qnxifs.KindBlock: 'b', qnxifs.KindFifo: 'p', qnxifs.KindNamed: 'n', qnxifs.KindSocket: 's',
	}[e.Kind]
	return modeText(t, e.Mode)
}

// modeText renders a type letter and permission bits.
func modeText(t byte, mode uint32) string {
	b := []byte{t}
	const rwx = "rwxrwxrwx"
	for i := 0; i < 9; i++ {
		if mode&(1<<(8-i)) != 0 {
			b = append(b, rwx[i])
		} else {
			b = append(b, '-')
		}
	}
	return string(b)
}

func cmdLs(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	fs, err := cmdFlags("ls", args, sel, stderr, nil)
	if err != nil {
		return err
	}
	if err := positional(fs.Args(), 1, "IMAGE"); err != nil {
		return err
	}
	l, err := load(fs.Arg(0), sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		lsEFS(stdout, l.efs)
		return nil
	}
	img := l.img
	for i := range img.Entries {
		e := &img.Entries[i]
		size, off := "", ""
		if e.Kind == qnxifs.KindFile {
			size, off = fmt.Sprint(e.Size), fmt.Sprintf("%#x", e.Offset)
		}
		name := "/" + e.Path
		if e.Kind == qnxifs.KindSymlink {
			name += " -> " + e.Target
		}
		fmt.Fprintf(stdout, "%s %5d %5d %10s %10s %s\n", modeString(e), e.UID, e.GID, size, off, name)
	}
	return nil
}

func cmdCat(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var raw bool
	fs, err := cmdFlags("cat", args, sel, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&raw, "raw", false, "EFS only: write stored (compressed) bytes")
	})
	if err != nil {
		return err
	}
	if err := positional(fs.Args(), 2, "IMAGE PATH"); err != nil {
		return err
	}
	l, err := load(fs.Arg(0), sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		return catEFS(stdout, l.efs, fs.Arg(1), raw)
	}
	if raw {
		return errors.New("-raw applies to EFS images only")
	}
	ed, err := qnxifs.NewEditor(l.img)
	if err != nil {
		return err
	}
	data, err := ed.ReadFile(fs.Arg(1))
	if err != nil {
		return pathHint(err, fs.Arg(1))
	}
	_, err = stdout.Write(data)
	return err
}

// safePath maps an image path below dir or reports why not.
func safePath(dir, p string) (string, error) {
	if p == "" {
		return dir, nil
	}
	if strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\:\x00") {
		return "", fmt.Errorf("unsafe path %q", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "." || part == "" {
			return "", fmt.Errorf("unsafe path %q", p)
		}
	}
	out := filepath.Join(dir, filepath.FromSlash(p))
	rel, err := filepath.Rel(dir, out)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("unsafe path %q", p)
	}
	return out, nil
}

// pathHint explains MSYS path rewriting on lookup failures.
func pathHint(err error, p string) error {
	if errors.Is(err, qnxifs.ErrBootEntry) {
		switch m := err.Error(); {
		case strings.Contains(m, "ELF-processed"):
		case strings.Contains(m, "boot script"):
			return fmt.Errorf("%w (the image does not start without it; -force-boot overrides)", err)
		default:
			return fmt.Errorf("%w (mkifs binds the boot program to its address; -force-boot overrides)", err)
		}
	}
	if errors.Is(err, qnxifs.ErrNotFound) && strings.Contains(p, ":") {
		return fmt.Errorf("%w (Git Bash rewrote a leading-slash path? write it without the leading /)", err)
	}
	return err
}

func cmdExtract(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	fs, err := cmdFlags("extract", args, sel, stderr, nil)
	if err != nil {
		return err
	}
	if err := positional(fs.Args(), 2, "IMAGE DIR"); err != nil {
		return err
	}
	l, err := load(fs.Arg(0), sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		return extractEFS(stdout, stderr, l.efs, fs.Arg(1))
	}
	img, dir := l.img, fs.Arg(1)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files, skipped := 0, 0
	seen := map[string]int{}
	for i := range img.Entries {
		e := &img.Entries[i]
		target, err := safePath(dir, e.Path)
		if err != nil {
			fmt.Fprintf(stderr, "skipping: %v\n", err)
			skipped++
			continue
		}
		switch e.Kind {
		case qnxifs.KindDir:
			err = os.MkdirAll(target, 0o755)
		case qnxifs.KindFile:
			data, ok := img.FileBytes(e)
			if !ok {
				return fmt.Errorf("%s: data out of bounds", e.Path)
			}
			// duplicate paths get a numbered suffix
			seen[e.Path]++
			if n := seen[e.Path]; n > 1 {
				target = fmt.Sprintf("%s (%d)", target, n)
				fmt.Fprintf(stderr, "duplicate path /%s saved as %s\n", e.Path, filepath.Base(target))
			}
			if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
				err = os.WriteFile(target, data, os.FileMode(e.Mode&0o755|0o600))
			}
			files++
		case qnxifs.KindSymlink:
			fmt.Fprintf(stderr, "skipping symlink /%s -> %s\n", e.Path, e.Target)
			skipped++
		default:
			fmt.Fprintf(stderr, "skipping %s /%s\n", e.Kind, e.Path)
			skipped++
		}
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "extracted %d files to %s, skipped %d entries\n", files, dir, skipped)
	return nil
}

// outputFlags are shared by editing commands.
type outputFlags struct {
	out       string
	noBackup  bool
	forceBoot bool
}

// registerBoot adds -force-boot to commands that may touch it.
func (o *outputFlags) registerBoot(fs *flag.FlagSet) {
	fs.BoolVar(&o.forceBoot, "force-boot", false, "IFS: allow moving, re-binding or removing the boot program and boot script")
}

func (o *outputFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&o.out, "o", "", "output file (default: edit IMAGE in place)")
	fs.BoolVar(&o.noBackup, "no-backup", false, "do not keep IMAGE.bak on in-place edits")
}

// save writes data to OUT or atomically over image.
func (o *outputFlags) save(image string, data []byte, stdout io.Writer) error {
	if o.out != "" {
		if err := os.WriteFile(o.out, data, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "wrote %s (%d bytes)\n", o.out, len(data))
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(image), filepath.Base(image)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	if !o.noBackup {
		if err := os.Rename(image, image+".bak"); err != nil {
			os.Remove(name)
			return err
		}
	}
	if err := os.Rename(name, image); err != nil {
		if !o.noBackup {
			os.Rename(image+".bak", image)
		}
		os.Remove(name)
		return err
	}
	fmt.Fprintf(stdout, "wrote %s (%d bytes)", image, len(data))
	if !o.noBackup {
		fmt.Fprintf(stdout, ", backup %s.bak", image)
	}
	fmt.Fprintln(stdout)
	return nil
}

// editSession is an editor over the selected image of a file.
type editSession struct {
	*qnxifs.Editor
	l *loaded
}

func newEditSession(l *loaded, o *outputFlags) (*editSession, error) {
	ed, err := qnxifs.NewEditor(l.img)
	if err != nil {
		return nil, err
	}
	ed.AllowBootEdits(o.forceBoot)
	return &editSession{ed, l}, nil
}

// finish builds the whole file, reports sizes and saves it.
func (s *editSession) finish(image string, o *outputFlags, stdout io.Writer) error {
	name := "image"
	if s.l.index >= 0 {
		name = fmt.Sprintf("image #%d", s.l.index+1)
	}
	data, err := s.Bytes()
	if errors.Is(err, qnxifs.ErrNoSpace) {
		return fmt.Errorf("%s does not fit before the data that follows it: %w; nothing written", name, err)
	}
	if err != nil {
		return err
	}
	if st := s.l.img.Startup; st != nil {
		n, _ := s.StoredSize()
		fmt.Fprintf(stdout, "%s: stored size %#x -> %#x (%+d bytes)", name, st.StoredSize, n, n-st.StoredSize)
		if r, total := s.ReusedChunks(); total > 0 {
			fmt.Fprintf(stdout, ", reused %d of %d compressed chunks", r, total)
		}
		fmt.Fprintf(stdout, ", slack %s\n", slackText(s.Editor))
	}
	return o.save(image, data, stdout)
}

func cmdRm(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var recursive bool
	var o outputFlags
	fs, err := cmdFlags("rm", args, sel, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&recursive, "r", false, "remove directories and their contents")
		o.register(fs)
		o.registerBoot(fs)
	})
	if err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return usageError("expected IMAGE PATH...")
	}
	image := fs.Arg(0)
	l, err := load(image, sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		return rmEFS(l, image, fs.Args()[1:], recursive, &o, stdout)
	}
	ed, err := newEditSession(l, &o)
	if err != nil {
		return err
	}
	// One atomic batch: verified once at the end.
	err = ed.Batch(func() error {
		for _, p := range fs.Args()[1:] {
			if recursive {
				n, err := ed.DeleteTree(p)
				if err != nil {
					return pathHint(err, p)
				}
				fmt.Fprintf(stdout, "removed %s (%d entries)\n", p, n)
			} else {
				if err := ed.Delete(p); err != nil {
					if errors.Is(err, qnxifs.ErrDirNotEmpty) {
						return fmt.Errorf("%w (use -r)", err)
					}
					return pathHint(err, p)
				}
				fmt.Fprintf(stdout, "removed %s\n", p)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return ed.finish(image, &o, stdout)
}

func cmdReplace(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	var elf string
	fs, err := cmdFlags("replace", args, sel, stderr, func(fs *flag.FlagSet) {
		o.register(fs)
		o.registerBoot(fs)
		fs.StringVar(&elf, "elf", "", "IFS only: ELF handling raw|process|auto (default raw)")
	})
	if err != nil {
		return err
	}
	if fs.NArg() != 3 {
		return usageError("expected IMAGE PATH FILE")
	}
	image, path := fs.Arg(0), fs.Arg(1)
	l, err := load(image, sel)
	if err != nil {
		return err
	}
	content, err := os.ReadFile(fs.Arg(2))
	if err != nil {
		return err
	}
	if l.efs != nil {
		if elf != "" {
			return usageError("-elf applies to IFS images only")
		}
		return replaceEFS(l, image, path, content, &o, stdout)
	}
	mode, err := parseELFMode(elf)
	if err != nil {
		return err
	}
	ed, err := newEditSession(l, &o)
	if err != nil {
		return err
	}
	info, err := ed.ReplaceWith(path, content, qnxifs.ReplaceOptions{ELF: mode})
	if err != nil {
		return pathHint(err, path)
	}
	printELF(stderr, path, mode, info.ELF)
	if info.InPlace {
		fmt.Fprintf(stdout, "replaced %s in place at %#x (%d -> %d bytes)\n", path, info.NewOffset, info.OldSize, info.NewSize)
	} else {
		fmt.Fprintf(stdout, "replaced %s: moved %#x -> %#x (%d -> %d bytes)\n", path, info.OldOffset, info.NewOffset, info.OldSize, info.NewSize)
	}
	if info.BootFile {
		fmt.Fprintf(stderr, "warning: %s is a boot file; the boot program is bound to its address in the image\n", path)
	}
	return ed.finish(image, &o, stdout)
}

// markText describes the startup image mark.
func markText(s qnxifs.StartupHeader) string {
	m, ok := s.Mark()
	if !ok {
		return "none (0)"
	}
	where := "offset 68"
	if s.OldMark() {
		where = "offset 52, old placement"
	}
	return fmt.Sprintf("%s [%s]", m, where)
}

func parseMarkKind(s string) (qnxifs.MarkKind, error) {
	switch strings.ToLower(s) {
	case "application", "app":
		return qnxifs.MarkApplication, nil
	case "emergency":
		return qnxifs.MarkEmergency, nil
	case "none", "unmarked":
		return qnxifs.MarkUnmarked, nil
	}
	return 0, usageError("-kind must be application, emergency or none")
}

func cmdMark(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	var kind, version, raw string
	fs, err := cmdFlags("mark", args, sel, stderr, func(fs *flag.FlagSet) {
		o.register(fs)
		fs.StringVar(&kind, "kind", "", "set kind: application, emergency or none")
		fs.StringVar(&version, "version", "", "set version (low 28 bits)")
		fs.StringVar(&raw, "raw", "", "set the whole mark word, e.g. 0x30000018")
	})
	if err != nil {
		return err
	}
	if err := positional(fs.Args(), 1, "IMAGE"); err != nil {
		return err
	}
	if raw != "" && (kind != "" || version != "") {
		return usageError("-raw cannot be combined with -kind or -version")
	}
	image := fs.Arg(0)
	l, err := load(image, sel)
	if err != nil {
		return err
	}
	if l.efs != nil {
		return errors.New("EFS images have no startup header, so no image mark")
	}
	if l.img.Startup == nil {
		return errors.New("bare imagefs has no startup header, so no image mark")
	}
	ed, err := newEditSession(l, &o)
	if err != nil {
		return err
	}
	if kind == "" && version == "" && raw == "" {
		fmt.Fprintf(stdout, "mark: %s\n", markText(*l.img.Startup))
		return nil
	}
	cur, _ := ed.Mark()
	next := cur
	if raw != "" {
		v, err := strconv.ParseUint(raw, 0, 32)
		if err != nil {
			return usageError("-raw must be a 32-bit number")
		}
		next = qnxifs.Mark(v)
	} else {
		k, v := cur.Kind(), cur.Version()
		if kind != "" {
			if k, err = parseMarkKind(kind); err != nil {
				return err
			}
		}
		if version != "" {
			n, err := strconv.ParseUint(version, 0, 32)
			if err != nil {
				return usageError("-version must be a number")
			}
			v = uint32(n)
		}
		if next, err = qnxifs.NewMark(k, v); err != nil {
			return err
		}
	}
	if next == cur {
		fmt.Fprintf(stdout, "mark unchanged: %s; nothing written\n", markText(*l.img.Startup))
		return nil
	}
	if err := ed.SetMark(next); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "mark: %s -> %s\n", markText(*l.img.Startup), markText(*ed.Image().Startup))
	return ed.finish(image, &o, stdout)
}
