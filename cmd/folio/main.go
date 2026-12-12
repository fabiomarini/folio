// Command folio rasterizes PDF documents to per-page PNG (or JPEG) images
// using the folio library (PDFium via purego), and extracts their text layer
// as Markdown.
//
// Usage:
//
//	folio [flags] <input.pdf> [more.pdf ...]
//	folio md [flags] <input.pdf> [more.pdf ...]
//
// Output layout (default): <output>/<stem>/page-NNN.png
// With --flat:             <output>/<stem>-NNN.png
// Markdown output:         <output>/<stem>.md
package main

import (
	"bufio"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/fabiomarini/folio"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "md" {
		os.Exit(runMarkdown(os.Args[2:]))
	}
	os.Exit(runRasterize(os.Args[1:]))
}

func runRasterize(args []string) int {
	fs := flag.NewFlagSet("folio", flag.ExitOnError)
	var (
		output  = fs.String("o", ".", "output directory")
		dpi     = fs.Float64("dpi", folio.DefaultDPI, "rasterization DPI")
		format  = fs.String("format", "png", "output format: png or jpeg")
		quality = fs.Int("quality", 90, "JPEG quality (1-100)")
		lib     = fs.String("lib", "", "path to libpdfium (default: auto-detect)")
		flat    = fs.Bool("flat", false, "flat naming <stem>-NNN.<ext> instead of <stem>/page-NNN.<ext>")
		pages   = fs.String("pages", "", "page range (1-based), e.g. 1-5,8 (default: all)")
		list    = fs.Bool("list", false, "print page count and exit")
		detect  = fs.Bool("detect", false, "detect scanned vs digital pages (text layer) and exit")
	)
	fs.Parse(args)

	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: folio [flags] <input.pdf> [more.pdf ...]")
		fs.PrintDefaults()
		return 2
	}

	r := folio.New(folio.Options{DPI: *dpi, LibPath: *lib})

	status := 0
	for _, in := range fs.Args() {
		if err := process(r, in, *output, *format, *quality, *flat, *pages, *list, *detect); err != nil {
			fmt.Fprintf(os.Stderr, "folio: %s: %v\n", in, err)
			status = 1
		}
	}
	return status
}

// runMarkdown implements "folio md": extract the text layer of each input to
// Markdown. It is a subcommand so the original rasterize invocation keeps its
// flags unchanged.
func runMarkdown(args []string) int {
	fs := flag.NewFlagSet("folio md", flag.ExitOnError)
	var (
		output     = fs.String("o", ".", "output directory")
		toStdout   = fs.Bool("stdout", false, "write Markdown to stdout instead of a file")
		lib        = fs.String("lib", "", "path to libpdfium (default: auto-detect)")
		pages      = fs.String("pages", "", "page range (1-based), e.g. 1-5,8 (default: all)")
		noMarkers  = fs.Bool("no-page-markers", false, "omit <!-- Page N --> comments")
		htmlTables = fs.Bool("html-tables", false, "render tables as HTML (preserves rowspan/colspan); same as --tables html")
		tableMode  = fs.String("tables", "gfm", "table format: gfm, html, or auto (HTML only for tables with merged cells)")
		imageMode  = fs.String("images", "off", "image mode: off, embed, or sidecar")
		imageDir   = fs.String("image-dir", "", "sidecar image directory (default <OUT>/<stem>-images)")
	)
	fs.Parse(args)

	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: folio md [flags] <input.pdf> [more.pdf ...]")
		fs.PrintDefaults()
		return 2
	}

	r := folio.New(folio.Options{LibPath: *lib})
	status := 0
	for _, in := range fs.Args() {
		if err := markdownFile(r, in, *output, *pages, *toStdout, *noMarkers, *htmlTables, *tableMode, *imageMode, *imageDir); err != nil {
			fmt.Fprintf(os.Stderr, "folio: %s: %v\n", in, err)
			status = 1
		}
	}
	return status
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

func parseTableMode(s string) (folio.TableMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "gfm":
		return folio.TableGFM, nil
	case "html":
		return folio.TableHTML, nil
	case "auto":
		return folio.TableAuto, nil
	}
	return folio.TableGFM, fmt.Errorf("unknown table mode %q (want gfm, html or auto)", s)
}

func parseImageMode(s string) (folio.ImageMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off", "none":
		return folio.ImagesOff, nil
	case "embed":
		return folio.ImagesEmbed, nil
	case "sidecar":
		return folio.ImagesSidecar, nil
	default:
		return folio.ImagesOff, fmt.Errorf("bad --images %q (use off, embed, or sidecar)", s)
	}
}

func writeMarkdownImages(dir string, images []folio.MarkdownImage) error {
	if len(images) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, img := range images {
		if err := os.WriteFile(filepath.Join(dir, img.Name), img.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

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

func writeImage(path string, img image.Image, format string, quality int) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	// A failed Close on a written file can signal a flush/disk-full error that
	// Encode alone won't catch, so surface it when nothing else already failed.
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	w := bufio.NewWriter(f)
	switch format {
	case "png":
		err = png.Encode(w, img)
	case "jpeg", "jpg":
		err = jpeg.Encode(w, img, &jpeg.Options{Quality: quality})
	default:
		return fmt.Errorf("unsupported format %q (use png or jpeg)", format)
	}
	if err != nil {
		return err
	}
	return w.Flush()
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

// parsePages parses a 1-based page spec like "1-5,8" into a sorted, de-duped
// list of page numbers. An empty spec means all pages.
func parsePages(spec string, total int) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		all := make([]int, total)
		for i := range all {
			all[i] = i + 1
		}
		return all, nil
	}

	seen := make(map[int]bool)
	var out []int
	add := func(p int) error {
		if p < 1 || p > total {
			return fmt.Errorf("page %d out of range [1,%d]", p, total)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
		return nil
	}

	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			a, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return nil, fmt.Errorf("bad page range %q", part)
			}
			b, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return nil, fmt.Errorf("bad page range %q", part)
			}
			if a > b {
				a, b = b, a
			}
			for p := a; p <= b; p++ {
				if err := add(p); err != nil {
					return nil, err
				}
			}
		} else {
			a, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("bad page %q", part)
			}
			if err := add(a); err != nil {
				return nil, err
			}
		}
	}
	sort.Ints(out)
	return out, nil
}
