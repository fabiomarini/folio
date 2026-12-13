// Package folio rasterizes PDF pages to images and extracts a text-layer PDF
// to Markdown or EPUB by driving the PDFium C library directly from Go via
// purego — no cgo, so it builds with CGO_ENABLED=0 and cross-compiles cleanly.
//
// It is a self-contained prototype designed to be embedded later as a library
// or internal package. The public surface is intentionally small:
//
//	r := folio.New(folio.Options{LibPath: "libpdfium.dylib"})
//	doc, err := r.OpenDocument("file.pdf")
//	if err != nil { ... }
//	defer doc.Close()
//	for i := 0; i < doc.PageCount(); i++ {
//	    img, err := doc.RenderPage(i) // image.Image (RGBA)
//	    // encode img to PNG/JPEG ...
//	}
//
// Rendering: each page is drawn into a white-cleared BGRA bitmap at the
// requested DPI (scale = DPI/72) with annotations, then converted to an RGBA
// image.
//
// Markdown: ExtractMarkdown converts the text layer to headings, paragraphs,
// bullet and numbered lists, GFM or HTML tables, optional images and physical
// page markers:
//
//	result, err := doc.ExtractMarkdown(folio.MarkdownOptions{
//	    Pages:  []int{11, 12, 13}, // 1-based; empty = all pages
//	    Tables: folio.TableGFM,    // or TableHTML / TableAuto
//	    Images: folio.ImagesOff,   // or ImagesEmbed / ImagesSidecar
//	})
//	if errors.Is(err, folio.ErrNoTextLayer) {
//	    // scanned PDF — folio does not OCR
//	}
//	fmt.Print(result.Markdown)
//	fmt.Println(result.PageLabels) // physical page -> printed /PageLabels value
//
// EPUB: ExtractEPUB builds a reflowable EPUB 3 book from the same text-layer
// layout and packages the PDF's embedded images inside it:
//
//	book, err := doc.ExtractEPUB(folio.EPUBOptions{
//	    Pages:        []int{11, 12, 13},
//	    Tables:       folio.TableHTML,
//	    ChapterLevel: 2,    // split chapters on H1/H2
//	    Cover:        true, // add a cover image
//	    CoverPage:    1,    // 1-based PDF page; 0 defaults to 1
//	})
//	os.WriteFile("book.epub", book.Data, 0o644)
//
// EPUB output includes an EPUB 3 navigation document plus a toc.ncx fallback,
// a print-friendly stylesheet (responsive images, bordered tables), and
// invisible page-break markers for citing the physical PDF page. TeX math is
// converted to XHTML with superscript/subscript elements and Unicode
// operators, so it stays readable without MathML support.
//
// The extractor classifies the document first with TextSummary/PageTextInfo. A
// PDF with no usable text layer is rejected with ErrNoTextLayer instead of
// returning an empty document; OCR is a separate, explicit capability and is
// not performed. Pages are marked with "<!-- Page N -->" (physical page
// number) unless MarkdownOptions.NoPageMarkers is set.
//
// Headings use the PDF bookmark tree when available and fall back to
// character-weighted font-size tiers. Ruled tables are rebuilt from the vector
// paths' subpaths (border rectangles, stroked lines, cell fills); a form that
// stacks boxes with different column layouts becomes several tables, and empty
// rows and columns are pruned. Borderless tables are found from whitespace
// gutters, with numbered headings and two-column prose rejected. Image extraction is opt-in: sidecar mode returns the PNG assets in
// MarkdownResult.Images and writes relative links, while embed mode uses data
// URIs. Printed page labels are metadata only; page markers stay physical.
//
// TeX math (Computer Modern faces) is emitted as $...$ or $$...$$ with
// scripts recovered from the baseline offsets. Stacked fractions and radicals
// whose bar or vinculum is only in the vector layer remain separate blocks.
//
// Layout limitations: rotated text (a margin stamp, a rotated figure's
// labels) is ignored; a pathological navigation index/TOC can still split a
// wrapped entry; GFM has no rowspan, so merged cells become empty cells unless
// TableHTML (or TableAuto, for tables that need it) is selected; images are ignored unless requested and text inside
// them is not OCRed; in-cell bullet lists are flattened under GFM and preserved
// as lists under HTML; heading depth without an outline is inferred from font
// size; a superscript raised far from its baseline can still be treated
// separately. Page numbers are physical PDF pages, not printed page numbers.
//
// The PDFium shared library (libpdfium.{dylib,so,dll}) is loaded at runtime;
// see Options.LibPath and findLibrary for how it is located.
//
// CLI:
//
//	folio [flags] <input.pdf> [more.pdf ...]      # rasterize (PNG/JPEG)
//	folio md [flags] <input.pdf> [more.pdf ...]   # extract text layer to Markdown
//	folio epub [flags] <input.pdf> [more.pdf ...] # convert text + images to EPUB
//
// "folio md" also accepts --tables=gfm|html|auto (--html-tables is the same as
// --tables=html), --images=off|embed|sidecar and --image-dir DIR. "folio epub"
// accepts --chapter-level, --cover-page (default 1; 0 disables the cover),
// --no-images, --title, --author and --language in addition to the shared
// table and page flags.
package folio
