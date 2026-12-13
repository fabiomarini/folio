// Command folio rasterizes PDF documents to per-page PNG (or JPEG) images
// using the folio library (PDFium via purego), extracts their text layer as
// Markdown, and converts text plus embedded images to EPUB.
//
// Usage:
//
//	folio [flags] <input.pdf> [more.pdf ...]
//	folio md [flags] <input.pdf> [more.pdf ...]
//	folio epub [flags] <input.pdf> [more.pdf ...]
//
// Output layout (default): <output>/<stem>/page-NNN.png
// With --flat:             <output>/<stem>-NNN.png
// Markdown output:         <output>/<stem>.md
// EPUB output:             <output>/<stem>.epub
package main

import (
	"errors"
	"fmt"
	"os"
)

// errPartialFailure marks a run in which at least one input failed. The
// per-file error has already been printed, so the caller only needs to set a
// non-zero exit code without reporting the failure again.
var errPartialFailure = errors.New("one or more inputs failed")

func main() {
	os.Exit(run(os.Args[1:]))
}

// run executes the command tree and converts the outcome into a process exit
// code: 0 on success, 1 when any input failed, 2 on usage errors.
func run(args []string) int {
	root := newRootCmd()
	root.SetArgs(args)

	executed, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	if errors.Is(err, errPartialFailure) {
		return 1
	}
	fmt.Fprintf(os.Stderr, "%s %v\n\n", root.ErrPrefix(), err)
	fmt.Fprintln(os.Stderr, executed.UsageString())
	return 2
}

// processFiles runs fn for every input and reports each failure without
// aborting the rest of the batch.
func processFiles(inputs []string, fn func(string) error) error {
	failed := false
	for _, in := range inputs {
		if err := fn(in); err != nil {
			fmt.Fprintf(os.Stderr, "folio: %s: %v\n", in, err)
			failed = true
		}
	}
	if failed {
		return errPartialFailure
	}
	return nil
}
