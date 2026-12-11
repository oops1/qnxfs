package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

// openEFSEditor opens an editor over a loaded EFS file.
func openEFSEditor(l *loaded) (*efs.Editor, error) {
	ed, err := efs.OpenEditor(l.data)
	if err != nil {
		return nil, fmt.Errorf("EFS: %w", err)
	}
	if err := ed.Image().Check(); err != nil {
		return nil, fmt.Errorf("EFS image cannot be edited: %w", err)
	}
	return ed, nil
}

// saveEFS re-checks the result and writes it.
func saveEFS(ed *efs.Editor, image string, o *outputFlags, stdout io.Writer) error {
	data := ed.Bytes()
	img, err := efs.Parse(data)
	if err == nil {
		err = img.Check()
	}
	if err != nil {
		return fmt.Errorf("result fails verification: %w; nothing written", err)
	}
	fmt.Fprintf(stdout, "free space for file content: %d bytes, reclaimable by compact: %d\n", ed.Free(), ed.Reclaimable())
	return o.save(image, data, stdout)
}

// replaceEFS stores new content for an EFS file.
func replaceEFS(l *loaded, image, path string, content []byte, o *outputFlags, stdout io.Writer) error {
	e, err := findEFS(l.efs, path)
	if err != nil {
		return err
	}
	if e.Kind != efs.KindFile {
		return fmt.Errorf("%s: not a regular file (%s)", path, e.Kind)
	}
	ed, err := openEFSEditor(l)
	if err != nil {
		return err
	}
	info, err := ed.Replace(path, content)
	if errors.Is(err, efs.ErrNoSpace) {
		return fmt.Errorf("%w; nothing written", err)
	}
	if err != nil {
		return fmt.Errorf("%w; nothing written", err)
	}
	if info.Compacted {
		fmt.Fprintf(stdout, "compacted the image first: %d bytes regained\n", info.Reclaimed)
	}
	if info.InPlace {
		fmt.Fprintf(stdout, "replaced /%s in place (%d bytes, %d extents: %s)\n", e.Path, e.Size, len(e.Extents), ptrList(e.Extents))
	} else {
		note := ""
		if info.Recompressed {
			note = ", recompressed"
		} else if e.Compressed {
			note = ", stored uncompressed"
		}
		fmt.Fprintf(stdout, "replaced /%s: %d -> %d bytes, %d new extents, %d extents freed, units %v%s\n",
			e.Path, info.OldSize, info.NewSize, info.NewExtents, info.FreedExtents, info.UnitsTouched, note)
	}
	return saveEFS(ed, image, o, stdout)
}

func ptrList(ex []efs.ExtentRef) string {
	var ptrs []string
	for i, x := range ex {
		if i == 8 {
			ptrs = append(ptrs, fmt.Sprintf("... +%d", len(ex)-i))
			break
		}
		ptrs = append(ptrs, x.Ptr.String())
	}
	return strings.Join(ptrs, " ")
}

// rmEFS marks entries deleted.
func rmEFS(l *loaded, image string, paths []string, recursive bool, o *outputFlags, stdout io.Writer) error {
	ed, err := openEFSEditor(l)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if _, err := findEFS(ed.Image(), p); err != nil {
			return err
		}
		if recursive {
			n, err := ed.DeleteTree(p)
			if err != nil {
				return fmt.Errorf("%w; nothing written", err)
			}
			fmt.Fprintf(stdout, "removed %s (%d entries)\n", p, n)
			continue
		}
		if err := ed.Delete(p); err != nil {
			if errors.Is(err, efs.ErrDirNotEmpty) {
				return fmt.Errorf("%w (use -r); nothing written", err)
			}
			return fmt.Errorf("%w; nothing written", err)
		}
		fmt.Fprintf(stdout, "removed %s\n", p)
	}
	return saveEFS(ed, image, o, stdout)
}

func infoEFS(w io.Writer, img *efs.Image) {
	st := img.Stats()
	b := img.Boot
	fmt.Fprintln(w, "format:           EFS (flash filesystem)")
	fmt.Fprintf(w, "endian:           %s\n", img.Endian)
	fmt.Fprintf(w, "unit size:        %d bytes (%#x)\n", img.UnitSize, img.UnitSize)
	fmt.Fprintf(w, "units:            %d (data %d, spare %d, erased %d, invalid %d)\n",
		st.Units, st.DataUnits, st.SpareUnits, st.ErasedUnits, st.InvalidUnits)
	fmt.Fprintf(w, "alignment:        %d bytes (2^%d)\n", 1<<img.AlignPow2, img.AlignPow2)
	fmt.Fprintf(w, "boot revision:    %d.%d\n", b.RevMajor, b.RevMinor)
	fmt.Fprintf(w, "boot location:    %s\n", b.Location)
	fmt.Fprintf(w, "mountpoint:       %q\n", img.Mountpoint)
	fmt.Fprintf(w, "root pointer:     %s\n", b.Root)
	fmt.Fprintf(w, "entries:          %d, dirs %d, files %d, symlinks %d, other %d\n",
		len(img.Entries), st.Dirs, st.Files, st.Symlinks, st.Others)
	unc := 0
	for i := range img.Entries {
		unc += img.Entries[i].UncompressedSize
	}
	fmt.Fprintf(w, "compressed files: %d\n", st.Compressed)
	fmt.Fprintf(w, "stored bytes:     %d\n", st.StoredBytes)
	fmt.Fprintf(w, "uncompressed:     %d\n", unc)
	fmt.Fprintf(w, "extents:          %d (live %d, system %d, deleted %d, superseded %d, bad %d, orphan %d)\n",
		st.Extents, st.LiveExtents, st.SysExtents, st.DeletedExtents, st.SupersededExtents, st.BadExtents, st.OrphanExtents)
	fmt.Fprintf(w, "space:            used %d, free %d, reclaimable %d, erased %d\n",
		st.UsedBytes, st.FreeBytes, st.ReclaimableBytes, st.ErasedBytes)
	nh := 0
	for i := range img.Units {
		nh += len(img.Units[i].Heads)
	}
	valid, bad, none := img.ECCStats()
	fmt.Fprintf(w, "header ECC:       %d headers: %d valid, %d bad, %d without ECC\n", nh, valid, bad, none)
	check := "ok"
	if err := img.Check(); err != nil {
		check = err.Error()
	}
	fmt.Fprintf(w, "consistency:      %s\n", check)
	fmt.Fprintf(w, "free for content: %d bytes, reclaimable %d\n", img.Free(), img.Reclaimable())
	fmt.Fprintf(w, "omitted dirents:  %d\n", len(img.Omitted))
	for i, o := range img.Omitted {
		if i == 10 {
			fmt.Fprintf(w, "  ... and %d more\n", len(img.Omitted)-i)
			break
		}
		fmt.Fprintf(w, "  /%s %s: %v\n", o.Parent, o.Ptr, o.Err)
	}
	fmt.Fprintf(w, "trailing bytes:   %d\n", img.Trailing)
}

func efsKindLetter(k efs.Kind) byte {
	switch k {
	case efs.KindDir:
		return 'd'
	case efs.KindFile:
		return '-'
	case efs.KindSymlink:
		return 'l'
	case efs.KindChar:
		return 'c'
	case efs.KindBlock:
		return 'b'
	case efs.KindFifo:
		return 'p'
	case efs.KindNamed:
		return 'n'
	case efs.KindSocket:
		return 's'
	}
	return '?'
}

// lsEFS prints columns: mode uid gid size z path.
func lsEFS(w io.Writer, img *efs.Image) {
	for i := range img.Entries {
		e := &img.Entries[i]
		size, z := "", " "
		if e.Kind == efs.KindFile {
			size = fmt.Sprint(e.UncompressedSize)
			if e.Compressed {
				z = "z"
			}
		}
		name := "/" + e.Path
		if e.Kind == efs.KindSymlink {
			name += " -> " + e.Target
		}
		fmt.Fprintf(w, "%s %5d %5d %10s %s %s\n", modeText(efsKindLetter(e.Kind), e.Mode), e.UID, e.GID, size, z, name)
	}
}

func findEFS(img *efs.Image, p string) (*efs.Entry, error) {
	want := strings.Trim(p, "/")
	for i := range img.Entries {
		if img.Entries[i].Path == want {
			return &img.Entries[i], nil
		}
	}
	return nil, pathHint(fmt.Errorf("%w: %s", qnxifs.ErrNotFound, p), p)
}

func catEFS(stdout io.Writer, img *efs.Image, p string, raw bool) error {
	e, err := findEFS(img, p)
	if err != nil {
		return err
	}
	if e.Kind != efs.KindFile {
		return fmt.Errorf("%s: not a regular file (%s)", p, e.Kind)
	}
	read := img.ReadFile
	if raw {
		read = img.ReadFileRaw
	}
	data, err := read(e)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	_, err = stdout.Write(data)
	return err
}

func extractEFS(stdout, stderr io.Writer, img *efs.Image, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files, skipped := 0, 0
	for i := range img.Entries {
		e := &img.Entries[i]
		target, err := safePath(dir, e.Path)
		if err != nil {
			fmt.Fprintf(stderr, "skipping: %v\n", err)
			skipped++
			continue
		}
		switch e.Kind {
		case efs.KindDir:
			err = os.MkdirAll(target, 0o755)
		case efs.KindFile:
			var data []byte
			if data, err = img.ReadFile(e); err != nil {
				return fmt.Errorf("%s: %w", e.Path, err)
			}
			if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
				err = os.WriteFile(target, data, os.FileMode(e.Mode&0o755|0o600))
			}
			files++
		case efs.KindSymlink:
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

func cmdCompact(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	fs, err := cmdFlags("compact", args, sel, stderr, o.register)
	if err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError("expected IMAGE")
	}
	image := fs.Arg(0)
	l, err := load(image, sel)
	if err != nil {
		return err
	}
	if l.efs == nil {
		return errors.New("compact applies to EFS images only; IFS edits leave no space to reclaim")
	}
	ed, err := openEFSEditor(l)
	if err != nil {
		return err
	}
	info, err := ed.Compact()
	if err != nil {
		return fmt.Errorf("%w; nothing written", err)
	}
	if len(info.Units) == 0 {
		fmt.Fprintln(stdout, "nothing to compact; nothing written")
		return nil
	}
	fmt.Fprintf(stdout, "compacted %d units %v: %d bytes regained, %d header slots freed; free for content %d -> %d bytes\n",
		len(info.Units), info.Units, info.Reclaimed, info.HeadersFreed, info.FreeBefore, info.FreeAfter)
	return saveEFS(ed, image, &o, stdout)
}
