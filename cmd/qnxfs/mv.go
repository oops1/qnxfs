package main

import (
	"flag"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/oops1/qnxfs/efs"
	qnxifs "github.com/oops1/qnxfs/ifs"
)

func cmdMv(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	var o outputFlags
	var ro qnxifs.RenameOptions
	flags, err := cmdFlags("mv", args, sel, stderr, func(fs *flag.FlagSet) {
		o.register(fs)
		o.registerBoot(fs)
		fs.BoolVar(&ro.UpdateScript, "script", false, "IFS: update paths in the boot script")
		fs.BoolVar(&ro.UpdateTextFiles, "text", false, "IFS: update paths in text scripts in the image")
		fs.BoolVar(&ro.DryRun, "n", false, "IFS: list path references, change nothing")
	})
	if err != nil {
		return err
	}
	if flags.NArg() != 3 {
		return usageError("expected IMAGE SRC DST")
	}
	image, src, dst := flags.Arg(0), strings.Trim(flags.Arg(1), "/"), strings.Trim(flags.Arg(2), "/")
	if ied, ok, err := loadIFS(image, sel, &o); err != nil || ok {
		if err != nil {
			return err
		}
		return mvIFS(ied, image, src, dst, ro, &o, stdout, stderr)
	}
	if ro != (qnxifs.RenameOptions{}) {
		return usageError("-script, -text and -n apply to IFS images only")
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
