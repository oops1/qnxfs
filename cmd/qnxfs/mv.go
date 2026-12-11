package main

import (
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/oops1/qnxfs/efs"
)

func cmdMv(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	flags, err := cmdFlags("mv", args, sel, stderr, o.register)
	if err != nil {
		return err
	}
	if flags.NArg() != 3 {
		return usageError("expected IMAGE SRC DST")
	}
	image, src, dst := flags.Arg(0), strings.Trim(flags.Arg(1), "/"), strings.Trim(flags.Arg(2), "/")
	if ied, ok, err := loadIFS(image, sel); err != nil || ok {
		if err != nil {
			return err
		}
		return mvIFS(ied, image, src, dst, &o, stdout, stderr)
	}
	ed, err := editEFS(image, "mv", sel)
	if err != nil {
		return err
	}
	if _, ok := ed.Lookup(src); !ok || src == "" {
		return fmt.Errorf("%w: /%s; nothing written", efs.ErrNotFound, src)
	}
	// Like mv: into an existing directory, keeping the name.
	if e, ok := ed.Lookup(dst); ok && e.Kind == efs.KindDir && dst != src {
		dst = strings.TrimPrefix(dst+"/"+path.Base(src), "/")
	}
	info, err := ed.Move(src, dst)
	if err != nil {
		return fmt.Errorf("%w; nothing written", err)
	}
	if !ed.Dirty() {
		fmt.Fprintf(stdout, "/%s is already there; nothing written\n", src)
		return nil
	}
	note := ""
	if info.Compacted {
		note = ", image compacted first"
	}
	fmt.Fprintf(stdout, "moved /%s -> /%s (units %v%s)\n", src, dst, info.UnitsTouched, note)
	return saveEFS(ed, image, &o, stdout)
}
