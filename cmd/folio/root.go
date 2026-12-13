package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fabiomarini/folio"
)

type rasterizeOptions struct {
	output  string
	dpi     float64
	format  string
	quality int
	flat    bool
	pages   string
	list    bool
	detect  bool
}

// newRootCmd builds the root of the command tree. The root command itself
// rasterizes PDFs, so `folio document.pdf` keeps working unchanged.
func newRootCmd() *cobra.Command {
	return newRasterizeCmd()
}

// newRasterizeCmd builds the default folio command, which rasterizes each
// input PDF to PNG or JPEG images.
func newRasterizeCmd() *cobra.Command {
	opts := &rasterizeOptions{}
	var lib string

	cmd := &cobra.Command{
		Use:   "folio [flags] <input.pdf> [more.pdf ...]",
		Short: "Rasterize PDF pages to PNG or JPEG images",
		Long: `Rasterize each input PDF to one image per page.

By default pages are written to <output>/<stem>/page-NNN.png. With --flat the
files are written as <output>/<stem>-NNN.png instead. Use --list or --detect to
inspect a document without rendering it.`,
		Example: `  # Render a document at 300 DPI
  folio --dpi 300 -o out document.pdf

  # First 3 pages, flat layout, JPEG
  folio --pages 1-3 --flat --format jpeg -o out document.pdf

  # Print the page count and exit
  folio --list document.pdf`,
		Args:          cobra.MinimumNArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			r := folio.New(folio.Options{DPI: opts.dpi, LibPath: lib})
			return processFiles(args, func(in string) error {
				return process(r, in, opts.output, opts.format, opts.quality, opts.flat, opts.pages, opts.list, opts.detect)
			})
		},
	}

	cmd.PersistentFlags().StringVar(&lib, "lib", "", "path to libpdfium (default: auto-detect)")

	flags := cmd.Flags()
	flags.StringVarP(&opts.output, "output", "o", ".", "output directory")
	flags.Float64Var(&opts.dpi, "dpi", folio.DefaultDPI, "rasterization DPI")
	flags.StringVar(&opts.format, "format", "png", "output format: png or jpeg")
	flags.IntVar(&opts.quality, "quality", 90, "JPEG quality (1-100)")
	flags.BoolVar(&opts.flat, "flat", false, "flat naming <stem>-NNN.<ext> instead of <stem>/page-NNN.<ext>")
	flags.StringVar(&opts.pages, "pages", "", "page range (1-based), e.g. 1-5,8 (default: all)")
	flags.BoolVar(&opts.list, "list", false, "print page count and exit")
	flags.BoolVar(&opts.detect, "detect", false, "detect scanned vs digital pages (text layer) and exit")

	cmd.AddCommand(newMarkdownCmd(&lib))
	cmd.AddCommand(newEPUBCmd(&lib))
	return cmd
}

// process handles a single input file for the rasterize command.
func process(r *folio.Renderer, in, outDir, format string, quality int, flat bool, pagesSpec string, list bool, detect bool) error {
	doc, err := r.OpenDocument(in)
	if err != nil {
		return err
	}
	defer doc.Close()

	total := doc.PageCount()
	if list {
		fmt.Printf("%s: %d pages\n", in, total)
		return nil
	}
	if detect {
		return detectScan(doc, in)
	}

	pages, err := parsePages(pagesSpec, total)
	if err != nil {
		return err
	}

	stem := strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))
	ext := ".png"
	if format == "jpeg" || format == "jpg" {
		ext = ".jpg"
	}

	outSub := outDir
	if !flat {
		outSub = filepath.Join(outDir, stem)
	}
	if err := os.MkdirAll(outSub, 0o755); err != nil {
		return err
	}

	for _, p := range pages {
		img, err := doc.RenderPage(p - 1) // 0-based
		if err != nil {
			return fmt.Errorf("page %d: %w", p, err)
		}
		var name string
		if flat {
			name = fmt.Sprintf("%s-%03d%s", stem, p, ext)
		} else {
			name = fmt.Sprintf("page-%03d%s", p, ext)
		}
		outPath := filepath.Join(outSub, name)
		if err := writeImage(outPath, img, format, quality); err != nil {
			return err
		}
		fmt.Printf("wrote %s\n", outPath)
	}
	return nil
}

// detectScan prints a per-page scanned/digital classification plus a
// document rollup, using the text-layer detection in folio, and returns.
func detectScan(doc *folio.Document, in string) error {
	fmt.Printf("%s: %d pages\n", in, doc.PageCount())
	for i := 0; i < doc.PageCount(); i++ {
		info, err := doc.PageTextInfo(i)
		if err != nil {
			return err
		}
		kind := "scanned"
		if info.HasMeaningfulText {
			kind = "digital"
		}
		fmt.Printf("  page %d: %s (%d chars)\n", i+1, kind, info.CharCount)
	}

	s, err := doc.TextSummary()
	if err != nil {
		return err
	}
	class := "mixed"
	switch {
	case s.AllText:
		class = "all-digital"
	case s.AllScanned:
		class = "all-scanned"
	}
	fmt.Printf("  summary: %d digital, %d scanned (%s)\n", s.TextPages, s.ScannedPages, class)
	return nil
}
