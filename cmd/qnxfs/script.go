package main

import (
	"errors"
	"fmt"
	"io"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// cmdScript prints the decoded boot script.
func cmdScript(args []string, sel *imageFlag, stdout, stderr io.Writer) error {
	fs, err := cmdFlags("script", args, sel, stderr, nil)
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
		return errors.New("EFS images have no boot script")
	}
	ed, err := qnxifs.NewEditor(l.img)
	if err != nil {
		return err
	}
	s, e, ok := ed.Script()
	if !ok {
		if e != nil {
			return fmt.Errorf("boot script /%s cannot be decoded", e.Path)
		}
		return errors.New("the image has no boot script (script_ino 0)")
	}
	fmt.Fprintf(stdout, "# /%s, %d records\n", e.Path, len(s.Records))
	for i := range s.Records {
		fmt.Fprintf(stdout, "%s\n", s.Records[i].String())
	}
	if t := s.Trailer; len(t) != 4 || t[0]|t[1]|t[2]|t[3] != 0 {
		fmt.Fprintf(stdout, "# trailer: % x\n", t)
	}
	return nil
}

// printRefs lists path references; limit 0 prints all.
func printRefs(w io.Writer, refs []qnxifs.PathRef, limit int) {
	for i, r := range refs {
		if limit > 0 && i == limit {
			fmt.Fprintf(w, "  ... %d more\n", len(refs)-limit)
			return
		}
		where := fmt.Sprintf("record %d", r.Record)
		if r.Field == "line" {
			where = fmt.Sprintf("line %d", r.Record)
		}
		state := "bare name, not rewritten"
		switch {
		case r.Applied:
			state = "updated"
		case r.Exact:
			state = "not updated"
		}
		fmt.Fprintf(w, "  /%s %s %s (%s): %q", r.File, where, r.Field, state, r.Old)
		if r.New != "" {
			fmt.Fprintf(w, " -> %q", r.New)
		}
		fmt.Fprintln(w)
	}
}
