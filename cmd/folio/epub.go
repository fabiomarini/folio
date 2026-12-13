package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fabiomarini/folio"
)

type epubOptions struct {
	output       string
	pages        string
	tableMode    string
	htmlTables   bool
	title        string
	author       string
	language     string
	chapterLevel int
	coverPage    int
	noImages     bool
}

// newEPUBCmd builds "folio epub", which converts the text layer and embedded
// images of each input to a reflowable EPUB 3 book.
func newEPUBCmd(lib *string) *cobra.Command {
	opts := &epubOptions{}

	cmd := &cobra.Command{
		Use:   "epub [flags] <input.pdf> [more.pdf ...]",
		Short: "Convert the PDF text layer and embedded images to EPUB",
		Long: `Convert a PDF to a reflowable EPUB 3 book.

The text layer is reconstructed with the same layout pipeline as "folio md"
(headings, paragraphs, lists, tables, running-header/footer removal) and the
PDF's embedded images are packaged inside the EPUB. Output is written to
<output>/<stem>.epub.

By default the first page of the PDF is rendered as the book cover; use
--cover-page to choose another page, or --cover-page 0 to omit the cover.
A PDF with no usable text layer is rejected: OCR is not supported.`,
		Example: `  # Convert one guide next to the input file (first PDF page as cover)
  folio epub -o out document.pdf

  # Split chapters on second-level headings and use page 3 as the cover
  folio epub --chapter-level 2 --cover-page 3 -o out document.pdf

  # Keep only a page range, with HTML tables and no cover
  folio epub --pages 20-45 --tables html --cover-page 0 -o out document.pdf`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r := folio.New(folio.Options{LibPath: *lib})
			return processFiles(args, func(in string) error {
				return epubFile(r, in, opts)
			})
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&opts.output, "output", "o", ".", "output directory")
	flags.StringVar(&opts.pages, "pages", "", "page range (1-based), e.g. 1-5,8 (default: all)")
	flags.StringVar(&opts.tableMode, "tables", "gfm", "table format: gfm, html, or auto")
	flags.BoolVar(&opts.htmlTables, "html-tables", false, "render tables as HTML (preserves rowspan/colspan); same as --tables html")
	flags.StringVar(&opts.title, "title", "", "book title (default: PDF metadata or file name)")
	flags.StringVar(&opts.author, "author", "", "book author (default: PDF metadata)")
	flags.StringVar(&opts.language, "language", "en", "book language tag, e.g. en or it")
	flags.IntVar(&opts.chapterLevel, "chapter-level", 1, "deepest heading level that starts a new chapter (1-6)")
	flags.IntVar(&opts.coverPage, "cover-page", 1, "1-based PDF page to use as the cover; 0 disables the cover")
	flags.BoolVar(&opts.noImages, "no-images", false, "omit embedded images from the EPUB")

	return cmd
}

func epubFile(r *folio.Renderer, in string, opts *epubOptions) error {
	if opts.coverPage < 0 {
		return fmt.Errorf("--cover-page must be 0 (no cover) or a positive page number")
	}
	tables, err := parseTableMode(opts.tableMode)
	if err != nil {
		return err
	}
	if opts.htmlTables {
		tables = folio.TableHTML
	}
	doc, err := r.OpenDocument(in)
	if err != nil {
		return err
	}
	defer doc.Close()

	selected, err := parsePages(opts.pages, doc.PageCount())
	if err != nil {
		return err
	}
	result, err := doc.ExtractEPUB(folio.EPUBOptions{
		Pages:        selected,
		Tables:       tables,
		Title:        opts.title,
		Author:       opts.author,
		Language:     opts.language,
		ChapterLevel: opts.chapterLevel,
		Cover:        opts.coverPage > 0,
		CoverPage:    opts.coverPage,
		NoImages:     opts.noImages,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opts.output, 0o755); err != nil {
		return err
	}
	stem := strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))
	outPath := filepath.Join(opts.output, stem+".epub")
	if err := os.WriteFile(outPath, result.Data, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d chapters, %d images)\n", outPath, result.Chapters, len(result.Images))
	return nil
}
