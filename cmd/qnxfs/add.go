package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/oops1/qnxfs/efs"
)

// attrFlags are -mode, -uid and -gid of add and mkdir.
type attrFlags struct {
	mode     string
	uid, gid uint
	compress bool
	elf      string // IFS only; "" means raw
}

func (a *attrFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&a.mode, "mode", "", "permission bits in octal (default: like siblings)")
	fs.UintVar(&a.uid, "uid", 0, "owner (default: the parent directory's)")
	fs.UintVar(&a.gid, "gid", 0, "group (default: the parent directory's)")
}

// attrs builds NewAttrs; mtime 0 means the parent's.
func (a *attrFlags) attrs(mtime uint32) (*efs.NewAttrs, error) {
	r := &efs.NewAttrs{UID: uint32(a.uid), GID: uint32(a.gid), Mtime: mtime, Ctime: mtime, Compress: a.compress}
	if a.mode != "" {
		m, err := strconv.ParseUint(a.mode, 8, 32)
		if err != nil || m == 0 || m > 0o7777 {
			return nil, usageError("-mode must be octal permission bits, for example 0755")
		}
		r.Mode = uint32(m)
	}
	return r, nil
}

func fileTime(fi os.FileInfo) uint32 {
	t := fi.ModTime().Unix()
	if t < 0 || t > 0xffffffff {
		return 0
	}
	return uint32(t)
}

// editEFS loads IMAGE and opens an EFS editor.
func editEFS(image, what string, sel *imageFlag) (*efs.Editor, error) {
	l, err := load(image, sel)
	if err != nil {
		return nil, err
	}
	if l.efs == nil {
		return nil, fmt.Errorf("%s applies to EFS images only", what)
	}
	return openEFSEditor(l)
}

func addNote(info efs.AddInfo) string {
	s := fmt.Sprintf("%d extents, units %v", info.NewExtents, info.UnitsTouched)
	if info.Recompressed {
		s += ", compressed"
	}
	if info.Compacted {
		s += ", image compacted first"
	}
	return s
}

func cmdAdd(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	var a attrFlags
	var recursive bool
	flags, err := cmdFlags("add", args, sel, stderr, func(fs *flag.FlagSet) {
		o.register(fs)
		o.registerBoot(fs)
		a.register(fs)
		fs.BoolVar(&recursive, "r", false, "add a local directory tree (files and directories)")
		fs.BoolVar(&a.compress, "z", false, "store files UCL-compressed when that saves space")
		fs.StringVar(&a.elf, "elf", "", "IFS only: ELF handling raw|process|auto (default raw)")
	})
	if err != nil {
		return err
	}
	if flags.NArg() != 3 {
		return usageError("expected IMAGE DEST_PATH LOCAL_FILE")
	}
	image, dest, local := flags.Arg(0), flags.Arg(1), flags.Arg(2)
	fi, err := os.Stat(local)
	if err != nil {
		return err
	}
	if fi.IsDir() != recursive {
		if recursive {
			return fmt.Errorf("%s is not a directory", local)
		}
		return fmt.Errorf("%s is a directory (use -r)", local)
	}
	if ied, ok, err := loadIFS(image, sel, &o); err != nil || ok {
		if err != nil {
			return err
		}
		return addIFS(ied, image, dest, local, recursive, &a, &o, stdout, stderr)
	}
	if a.elf != "" {
		return usageError("-elf applies to IFS images only")
	}
	ed, err := editEFS(image, "add", sel)
	if err != nil {
		return err
	}
	if !recursive {
		content, err := os.ReadFile(local)
		if err != nil {
			return err
		}
		at, err := a.attrs(fileTime(fi))
		if err != nil {
			return err
		}
		info, err := ed.AddFile(dest, content, at)
		if err != nil {
			return fmt.Errorf("%w; nothing written", pathHint(err, dest))
		}
		fmt.Fprintf(stdout, "added /%s (%d bytes, %s)\n", strings.Trim(dest, "/"), len(content), addNote(info))
		return saveEFS(ed, image, &o, stdout)
	}
	files, dirs, skipped := 0, 0, 0
	// One atomic batch: verified once at the end.
	err = ed.Batch(func() error {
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
			at, err := a.attrs(fileTime(fi))
			if err != nil {
				return err
			}
			switch {
			case d.IsDir():
				if e, ok := ed.Lookup(target); ok && e.Kind == efs.KindDir {
					return nil
				}
				if rel == "." {
					n, err := ed.MkdirAll(target, at)
					dirs += n
					return err
				}
				_, err = ed.Mkdir(target, at)
				dirs++
				return err
			case d.Type().IsRegular():
				content, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				if _, err = ed.AddFile(target, content, at); err != nil {
					return err
				}
				files++
			default:
				fmt.Fprintf(stderr, "skipping %s (not a regular file or directory)\n", p)
				skipped++
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("%w; nothing written", err)
	}
	fmt.Fprintf(stdout, "added %d files and %d directories under /%s, skipped %d\n", files, dirs, strings.Trim(dest, "/"), skipped)
	return saveEFS(ed, image, &o, stdout)
}

func cmdMkdir(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	var a attrFlags
	var parents bool
	flags, err := cmdFlags("mkdir", args, sel, stderr, func(fs *flag.FlagSet) {
		o.register(fs)
		a.register(fs)
		fs.BoolVar(&parents, "p", false, "create missing parents; an existing directory is not an error")
	})
	if err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return usageError("expected IMAGE PATH")
	}
	image, dest := flags.Arg(0), flags.Arg(1)
	at, err := a.attrs(0)
	if err != nil {
		return err
	}
	if ied, ok, err := loadIFS(image, sel, &o); err != nil || ok {
		if err != nil {
			return err
		}
		return mkdirIFS(ied, image, dest, parents, &a, &o, stdout)
	}
	ed, err := editEFS(image, "mkdir", sel)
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
		return saveEFS(ed, image, &o, stdout)
	}
	info, err := ed.Mkdir(dest, at)
	if errors.Is(err, efs.ErrNotFound) {
		return fmt.Errorf("%w (use -p); nothing written", err)
	}
	if err != nil {
		return fmt.Errorf("%w; nothing written", pathHint(err, dest))
	}
	fmt.Fprintf(stdout, "created %s (%s)\n", name, addNote(info))
	return saveEFS(ed, image, &o, stdout)
}
