package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// loadIFS loads IMAGE; ok is false for EFS files.
func loadIFS(image string, sel *imageFlag, o *outputFlags) (*editSession, bool, error) {
	l, err := load(image, sel)
	if err != nil || l.efs != nil {
		return nil, false, err
	}
	ed, err := newEditSession(l, o)
	return ed, err == nil, err
}

// ifsAttrs converts the shared flags; -z has no IFS meaning.
func ifsAttrs(a *attrFlags, mtime uint32) (*qnxifs.NewAttrs, error) {
	if a.compress {
		return nil, usageError("-z applies to EFS images only; IFS images are compressed as a whole")
	}
	e, err := a.attrs(mtime)
	if err != nil {
		return nil, err
	}
	mode, err := parseELFMode(a.elf)
	if err != nil {
		return nil, err
	}
	return &qnxifs.NewAttrs{Mode: e.Mode, UID: e.UID, GID: e.GID, Mtime: e.Mtime, ELF: mode}, nil
}

func parseELFMode(s string) (qnxifs.ELFMode, error) {
	switch s {
	case "", "raw":
		return qnxifs.ELFRaw, nil
	case "process":
		return qnxifs.ELFProcess, nil
	case "auto":
		return qnxifs.ELFAuto, nil
	}
	return 0, usageError("-elf must be raw, process or auto")
}

// printELF reports ELF processing of one file.
func printELF(w io.Writer, p string, mode qnxifs.ELFMode, r qnxifs.ELFReport) {
	p = "/" + strings.Trim(p, "/")
	switch {
	case r.Processed:
		data := "copied to RAM"
		if r.DataInPlace {
			data = "used in place"
		}
		fmt.Fprintf(w, "elf %s: processed, %d sections removed, kept %v, %d bytes zeroed, text paddr %#x, data %s\n",
			p, len(r.Removed), r.Kept, r.ZeroedBytes, r.TextPaddr, data)
	case mode == qnxifs.ELFAuto && r.Reason != "" && !strings.Contains(r.Reason, qnxifs.ErrNotELF.Error()):
		fmt.Fprintf(w, "elf %s: stored raw: %s\n", p, r.Reason)
	}
}

// ifsIsDir reports a directory, with or without its own dirent.
func ifsIsDir(ed *editSession, p string) bool {
	if e, ok := ed.Lookup(p); ok {
		return e.Kind == qnxifs.KindDir
	}
	for _, e := range ed.Image().Entries {
		if strings.HasPrefix(e.Path, p+"/") {
			return true
		}
	}
	return p == ""
}

const ifsCaveat = "note: boot scripts are not updated\n"

func addIFS(ed *editSession, image, dest, local string, recursive bool, a *attrFlags, o *outputFlags, stdout, stderr io.Writer) error {
	if !recursive {
		content, err := os.ReadFile(local)
		if err != nil {
			return err
		}
		fi, err := os.Stat(local)
		if err != nil {
			return err
		}
		at, err := ifsAttrs(a, fileTime(fi))
		if err != nil {
			return err
		}
		info, err := ed.AddFile(dest, content, at)
		if err != nil {
			return fmt.Errorf("%w; nothing written", pathHint(err, dest))
		}
		fmt.Fprintf(stdout, "added /%s (%d bytes at %#x, %s)\n", strings.Trim(dest, "/"), info.Size, info.Offset, relocNote(ed, info))
		printELF(stderr, dest, at.ELF, info.ELF)
		fmt.Fprint(stderr, ifsCaveat)
		return ed.finish(image, o, stdout)
	}
	files, dirs, skipped, moved := 0, 0, 0, 0
	// One atomic batch: verified once at the end.
	err := ed.Batch(func() error {
		return filepath.WalkDir(local, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(local, p)
			target := strings.Trim(dest, "/")
			if rel != "." {
				target = strings.TrimPrefix(target+"/"+filepath.ToSlash(rel), "/")
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			at, err := ifsAttrs(a, fileTime(fi))
			if err != nil {
				return err
			}
			var info qnxifs.AddInfo
			switch {
			case d.IsDir():
				if ifsIsDir(ed, target) {
					return nil
				}
				if rel == "." {
					n, err := ed.MkdirAll(target, at)
					dirs += n
					return err
				}
				info, err = ed.Mkdir(target, at)
				dirs++
			case d.Type().IsRegular():
				content, err2 := os.ReadFile(p)
				if err2 != nil {
					return err2
				}
				info, err = ed.AddFile(target, content, at)
				if err == nil {
					printELF(stderr, target, at.ELF, info.ELF)
				}
				files++
			default:
				fmt.Fprintf(stderr, "skipping %s (not a regular file or directory)\n", p)
				skipped++
			}
			if info.Relocated {
				moved++
			}
			return err
		})
	})
	if err != nil {
		return fmt.Errorf("%w; nothing written", pathHint(err, dest))
	}
	fmt.Fprintf(stdout, "added %d files and %d directories under /%s, skipped %d", files, dirs, strings.Trim(dest, "/"), skipped)
	if moved > 0 {
		fmt.Fprintf(stdout, ", dirent table moved to %#x", ed.Image().Header.DirOffset)
	}
	fmt.Fprintln(stdout)
	fmt.Fprint(stderr, ifsCaveat)
	return ed.finish(image, o, stdout)
}

func relocNote(ed *editSession, info qnxifs.AddInfo) string {
	s := fmt.Sprintf("ino %d", info.Ino)
	if info.Relocated {
		s += fmt.Sprintf(", dirent table moved to %#x", ed.Image().Header.DirOffset)
	}
	return s
}

func mkdirIFS(ed *editSession, image, dest string, parents bool, a *attrFlags, o *outputFlags, stdout io.Writer) error {
	at, err := ifsAttrs(a, 0)
	if err != nil {
		return err
	}
	name := "/" + strings.Trim(dest, "/")
	if parents {
		n, err := ed.MkdirAll(dest, at)
		if err != nil {
			return fmt.Errorf("%w; nothing written", pathHint(err, dest))
		}
		if n == 0 {
			fmt.Fprintf(stdout, "%s exists; nothing written\n", name)
			return nil
		}
		fmt.Fprintf(stdout, "created %s (%d directories)\n", name, n)
		return ed.finish(image, o, stdout)
	}
	info, err := ed.Mkdir(dest, at)
	if errors.Is(err, qnxifs.ErrNotFound) {
		return fmt.Errorf("%w (use -p); nothing written", err)
	}
	if err != nil {
		return fmt.Errorf("%w; nothing written", pathHint(err, dest))
	}
	fmt.Fprintf(stdout, "created %s (%s)\n", name, relocNote(ed, info))
	return ed.finish(image, o, stdout)
}

func mvIFS(ed *editSession, image, src, dst string, ro qnxifs.RenameOptions, o *outputFlags, stdout, stderr io.Writer) error {
	src, dst = strings.Trim(src, "/"), strings.Trim(dst, "/")
	if dst != src && ifsIsDir(ed, dst) {
		dst = strings.TrimPrefix(dst+"/"+path.Base(src), "/")
	}
	var found []qnxifs.PathRef
	if ro == (qnxifs.RenameOptions{}) {
		found = ed.FindPathRefs(src)
	}
	if ro.DryRun {
		ro.UpdateTextFiles = true
	}
	refs, err := ed.MoveEx(src, dst, ro)
	if err != nil {
		return fmt.Errorf("%w; nothing written", pathHint(err, src))
	}
	if ro.DryRun {
		fmt.Fprintf(stdout, "would move /%s -> /%s; %d path references\n", src, dst, len(refs))
		printRefs(stdout, refs, 0)
		return nil
	}
	if !ed.Dirty() {
		fmt.Fprintf(stdout, "/%s is already there; nothing written\n", src)
		return nil
	}
	fmt.Fprintf(stdout, "moved /%s -> /%s\n", src, dst)
	if ro.UpdateScript || ro.UpdateTextFiles {
		printRefs(stdout, refs, 0)
	} else if len(found) > 0 {
		fmt.Fprintf(stderr, "warning: %d path references to /%s were not updated (use -script, -text; -n lists them):\n", len(found), src)
		printRefs(stderr, found, 5)
	}
	return ed.finish(image, o, stdout)
}
