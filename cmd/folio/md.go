package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fabiomarini/folio"
)

type markdownOptions struct {
	output     string
	toStdout   bool
	pages      string
	noMarkers  bool
	htmlTables bool
	tableMode  string
	imageMode  string
	imageDir   string
}

// newMarkdownCmd builds "folio md", which extracts the text layer of each
// input to Markdown.
func newMarkdownCmd(lib *string) *cobra.Command {
	opts := &markdownOptions{}

	cmd := &cobra.Command{
		Use:   "md [flags] <input.pdf> [more.pdf ...]",
		Short: "Extract the PDF text layer as Markdown",
		Long: `Extract the PDF text layer into Markdown.

Headings, paragraphs, bullet and numbered lists, GFM or HTML tables, and
running-header/footer removal are reconstructed from the text layer. Images can
be embedded as data URIs or written next to the Markdown. Each physical page is
preceded by a <!-- Page N --> marker unless --no-page-markers is set.`,
		Example: `  # Extract one guide next to the input file
  folio md -o out document.pdf

  # Inspect a page range on stdout
  folio md --pages 20-25 --stdout document.pdf

  # HTML tables and sidecar images
  folio md --html-tables --images sidecar -o out document.pdf`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r := folio.New(folio.Options{LibPath: *lib})
			return processFiles(args, func(in string) error {
				return markdownFile(r, in, opts.output, opts.pages, opts.toStdout, opts.noMarkers, opts.htmlTables, opts.tableMode, opts.imageMode, opts.imageDir)
			})
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&opts.output, "output", "o", ".", "output directory")
	flags.BoolVar(&opts.toStdout, "stdout", false, "write Markdown to stdout instead of a file")
	flags.StringVar(&opts.pages, "pages", "", "page range (1-based), e.g. 1-5,8 (default: all)")
	flags.BoolVar(&opts.noMarkers, "no-page-markers", false, "omit <!-- Page N --> comments")
	flags.StringVar(&opts.tableMode, "tables", "gfm", "table format: gfm, html, or auto (HTML only for tables with merged cells)")
	flags.BoolVar(&opts.htmlTables, "html-tables", false, "render tables as HTML (preserves rowspan/colspan); same as --tables html")
	flags.StringVar(&opts.imageMode, "images", "off", "image mode: off, embed, or sidecar")
	flags.StringVar(&opts.imageDir, "image-dir", "", "sidecar image directory (default <OUT>/<stem>-images)")

	return cmd
}

func markdownFile(r *folio.Renderer, in, outDir, pagesSpec string, toStdout, noMarkers, htmlTables bool, tableMode, imageMode, imageDir string) error {
	mode, err := parseImageMode(imageMode)
	if err != nil {
		return err
	}
	tables, err := parseTableMode(tableMode)
	if err != nil {
		return err
	}
	doc, err := r.OpenDocument(in)
	if err != nil {
		return err
	}
	defer doc.Close()

	selected, err := parsePages(pagesSpec, doc.PageCount())
	if err != nil {
		return err
	}
	stem := strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))
	opts := folio.MarkdownOptions{
		Pages:         selected,
		NoPageMarkers: noMarkers,
		Tables:        tables,
		Images:        mode,
	}
	if htmlTables {
		opts.Tables = folio.TableHTML
	}
	sidecarDir := ""
	if mode == folio.ImagesSidecar {
		sidecarDir = imageDir
		if sidecarDir == "" {
			sidecarDir = filepath.Join(outDir, stem+"-images")
		}
		link, err := filepath.Rel(outDir, sidecarDir)
		if err != nil {
			link = filepath.Base(sidecarDir)
		}
		opts.ImageDir = filepath.ToSlash(link)
	}
	result, err := doc.ExtractMarkdown(opts)
	if err != nil {
		return err
	}
	if mode == folio.ImagesSidecar {
		if err := writeMarkdownImages(sidecarDir, result.Images); err != nil {
			return err
		}
	}

	if toStdout {
		_, err := fmt.Print(result.Markdown)
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	outPath := filepath.Join(outDir, stem+".md")
	if err := os.WriteFile(outPath, []byte(result.Markdown), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s\n", outPath)
	return nil
}
