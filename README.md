# folio

Rasterize PDF pages to PNG/JPEG images, extract the text layer as Markdown, or
build a reflowable EPUB 3 book from pure Go, by driving the **PDFium** C library
directly through [purego](https://github.com/ebitengine/purego) — **no cgo**.
It builds with `CGO_ENABLED=0` and cross-compiles cleanly.

This is a self-contained library with a small, stable public API, designed to
be embedded as a package in larger Go projects or used standalone via the CLI.

```
folio/
├── doc.go              package documentation
├── errors.go           sentinel errors
├── pdfium.go           PDFium C bindings (purego) — all C-API detail lives here
├── bitmap.go           BGRA buffer -> image.NRGBA (pure Go, unit-tested)
├── renderer.go         public API: Options, Renderer, Document
├── markdown.go         PDF text layer -> Markdown layout pipeline
├── markdown_table.go   text-column table fallback
├── table_grid.go       rectangle-grid table reconstruction (GFM/HTML)
├── outline.go          bookmarks -> heading levels, index-page detection
├── images.go           image filtering, encoding and Markdown links
├── epub.go             EPUB 3 packaging, metadata, navigation and cover
├── epub_markdown.go    Markdown subset -> XHTML chapters
├── epub_math.go        LaTeX subset -> reader-friendly XHTML math
├── *_test.go           unit + integration tests
├── scripts/            get-pdfium.sh — fetch the PDFium shared library
└── cmd/folio/          thin CLI wrapper
```

## Why purego + pdfium

- **Single static binary.** No cgo, no CGO toolchain, no `.so` linking at build
  time. The pdfium shared library is loaded at runtime.
- **Uses a standard prebuilt `libpdfium.{dylib,so,dll}`** (see [Obtaining the
  PDFium library](#obtaining-the-pdfium-library)) — no native dependency to
  build or link.
- **In-process.** No subprocess, no IPC; rendering returns an `image.Image`.
- **BSD 3-Clause** (PDFium) — permissive, and compatible with this project's
  MIT license.

The pattern is proven in the wild: `go-fitz` (PyMuPDF's Go port) uses purego in
its `nocgo` build mode.

## Building

```sh
cd folio
CGO_ENABLED=0 go build -o folio ./cmd/folio
```

The pdfium shared library is located at runtime (see [Library location](#library-location)).

## Obtaining the PDFium library

folio does not bundle PDFium — it loads a shared library at runtime. Fetch a
prebuilt one with the helper script:

```sh
scripts/get-pdfium.sh                 # latest release, current platform
scripts/get-pdfium.sh chromium/8009   # pin a specific release tag
```

The script downloads the right binary for your platform from
[bblanchon/pdfium-binaries](https://github.com/bblanchon/pdfium-binaries) and
places it in `pdfium/` together with its BSD 3-Clause license files. It honours
`GOOS`/`GOARCH` when Go is installed, so it also works for cross-compilation
targets. Supported: darwin / linux / windows × amd64 / arm64 / 386.

Prefer to manage the library yourself? Any of these work:

- `--lib /path/to/libpdfium.dylib` (CLI flag), or
- `PDFIUM_LIB=/path/to/libpdfium.dylib` (environment variable), or
- drop `libpdfium.{dylib,so,dll}` in the current directory, `./pdfium/`, or
  next to the executable.

> PDFium is **BSD 3-Clause**. Keep the `LICENSE` / `licenses/` files the script
> writes alongside the library when you redistribute it.

## CLI

```
folio [flags] <input.pdf> [more.pdf ...]
folio md [flags] <input.pdf> [more.pdf ...]
folio epub [flags] <input.pdf> [more.pdf ...]
```

Run `folio --help`, `folio help md` or `folio help epub` for the full command
tree and flags.

### Rasterize (default)

| flag | default | description |
|------|---------|-------------|
| `-o`, `--output` | `.` | output directory |
| `--dpi` | `150` | rasterization DPI (`scale = DPI/72`) |
| `--format` | `png` | `png` or `jpeg` |
| `--quality` | `90` | JPEG quality (1–100) |
| `--lib` | auto | explicit path to `libpdfium` |
| `--flat` | off | flat naming `<stem>-NNN.<ext>` |
| `--pages` | all | 1-based range, e.g. `1-5,8` |
| `--list` | off | print page count and exit |
| `--detect` | off | classify scanned vs digital pages and exit |

Output layout (default): `<output>/<stem>/page-NNN.png`. With `--flat`:
`<output>/<stem>-NNN.png`.

```sh
# Render a document at 300 DPI
folio --dpi 300 -o out document.pdf

# First 3 pages, flat layout, JPEG
folio --pages 1-3 --flat --format jpeg -o out document.pdf
```

### Markdown (`folio md`)

`folio md` extracts the PDF's **text layer** into Markdown: headings,
paragraphs, bullet and numbered lists, GFM or HTML tables, running-header/footer
removal, optional images, and a `<!-- Page N -->` marker before each physical
page. Headings use the PDF outline when present and fall back to font-size
tiers.

| flag | default | description |
|------|---------|-------------|
| `-o`, `--output` | `.` | output directory; writes `<DIR>/<stem>.md` |
| `--stdout` | off | write Markdown to stdout instead of a file |
| `--lib` | auto | explicit path to `libpdfium` |
| `--pages` | all | 1-based range, e.g. `1-5,8` |
| `--no-page-markers` | off | omit the `<!-- Page N -->` comments |
| `--tables` | `gfm` | `gfm`, `html` (preserves rowspan/colspan), or `auto` (HTML only for tables whose merged cells carry text) |
| `--html-tables` | off | same as `--tables html` |
| `--images` | `off` | `off`, `embed` (data URI), or `sidecar` |
| `--image-dir` | `<OUT>/<stem>-images` | sidecar image directory |

```sh
# Extract one guide next to the input file
folio md -o out document.pdf

# Inspect a page range on stdout
folio md --pages 20-25 --stdout document.pdf

# HTML tables and sidecar screenshots
folio md --html-tables --images sidecar -o out document.pdf
```

When `--images sidecar` is used, the Markdown links to
`<stem>-images/page-NNN-N.png` and the CLI writes those files next to the
Markdown. `--images embed` puts a PNG data URI directly in the Markdown.

A PDF with no usable text layer (a scan) fails with an explicit **“no text
layer (OCR is not supported)”** error. folio never returns an empty document
and never runs OCR.

### EPUB (`folio epub`)

`folio epub` turns the same text reconstruction into a reflowable **EPUB 3**
book and packages the PDF's embedded images inside it — ready for an e-ink
tablet or any EPUB reader. Tables, lists, emphasis and page-break markers are
carried over; images use the same extraction and repeated-logo filtering as
`--images`. TeX math is rendered as ordinary XHTML (italic variables,
superscripts/subscripts, Unicode operators and upright function names) rather
than shown as raw LaTeX, so it displays on readers without MathML support.

| flag | default | description |
|------|---------|-------------|
| `-o`, `--output` | `.` | output directory; writes `<DIR>/<stem>.epub` |
| `--lib` | auto | explicit path to `libpdfium` |
| `--pages` | all | 1-based range, e.g. `1-5,8` |
| `--tables` | `gfm` | `gfm`, `html` (preserves rowspan/colspan), or `auto` |
| `--html-tables` | off | same as `--tables html` |
| `--title` | PDF metadata | EPUB title |
| `--author` | PDF metadata | EPUB author |
| `--language` | `en` | EPUB language tag |
| `--chapter-level` | `1` | deepest heading level that starts a new XHTML file |
| `--cover-page` | `1` | 1-based PDF page used as the cover; `0` disables the cover |
| `--no-images` | off | omit embedded images |

By default the **first page of the PDF** is rendered as the cover, so the book
has a thumbnail in the reader's library. `--cover-page N` picks a different
1-based page, and `--cover-page 0` omits the cover.

```sh
# One book next to the input file (page 1 is the cover)
folio epub -o out document.pdf

# Chapter per H2, with page 3 as the cover
folio epub --chapter-level 2 --cover-page 3 -o out document.pdf

# A page range with HTML tables and no cover
folio epub --pages 20-45 --html-tables --cover-page 0 -o out document.pdf
```

The archive contains an `mimetype` entry first (stored, as OCF requires), an
EPUB 3 `nav.xhtml` plus a `toc.ncx` fallback, one XHTML document per chapter,
the stylesheet, and `images/page-NNN-N.png`. CSS makes images responsive and
tables print cleanly in grayscale; `<!-- Page N -->` markers become invisible
`epub:type="pagebreak"` anchors so a citation still points at the PDF page.
Output validates against EPUB 3.3 with `epubcheck` (zero errors and warnings)
on the sample documents.

## Library

Add it as a dependency, then import and use it:

```sh
go get github.com/fabiomarini/folio
```

```go
import "github.com/fabiomarini/folio"

r := folio.New(folio.Options{
    DPI:     150,                    // 0 -> default (150)
    LibPath: "libpdfium.dylib",      // "" -> auto-detect
})

doc, err := r.OpenDocument("file.pdf")
if err != nil {
    // ErrNoLibrary if the lib can't be found; other errors if the PDF is bad
}
defer doc.Close()

for i := 0; i < doc.PageCount(); i++ {
    img, err := doc.RenderPage(i)    // image.Image (concretely *image.NRGBA)
    if err != nil {
        // ...
    }
    // encode img to PNG/JPEG, feed a VLM, etc.
}
```

The API follows the `io.Reader` / `database.Conn` resource pattern: `New` makes
a reusable `Renderer` (the pdfium library is loaded once, lazily, on first use);
`OpenDocument` opens a `Document` that you `Close` when done.

### Detecting scanned vs text pages

Every page can be classified as digital (has a usable text layer) or scanned
(no extractable text, e.g. an image-only page) **in-process, without OCR**:

```go
doc, _ := r.OpenDocument("invoice.pdf")
defer doc.Close()

info, _ := doc.PageTextInfo(0)   // per page
if info.HasMeaningfulText {
    // digital page — route to the fast text path
} else {
    // scanned page — route to VLM/OCR
}

summary, _ := doc.TextSummary()  // whole document: AllText / AllScanned / Mixed
```

The signal is the PDFium text layer (`FPDFText_CountChars`). A non-zero count
means Chromium's text engine decoded real glyphs (including ToUnicode/CID/CJK
fonts). `HasMeaningfulText` requires ≥ 10 chars so a page carrying only a
watermark, page number, or stray glyph is not mistaken for a digital page;
route those to VLM. Detection is separate from extraction: `ExtractMarkdown`
reuses this classification and rejects a document with no usable text layer.

### Extracting Markdown

`Document.ExtractMarkdown` runs the text-layer layout pipeline and returns the
Markdown plus page counts:

```go
doc, _ := r.OpenDocument("guide.pdf")
defer doc.Close()

result, err := doc.ExtractMarkdown(folio.MarkdownOptions{
    // Pages: []int{1, 2, 10},  // 1-based physical pages; empty = all
    NoPageMarkers: false,       // keep <!-- Page N -->
    Tables:        folio.TableGFM,   // or TableHTML
    Images:        folio.ImagesOff,  // or ImagesEmbed / ImagesSidecar
    ImageDir:      "guide-images",   // link prefix for sidecar mode
})
if errors.Is(err, folio.ErrNoTextLayer) {
    // scanned PDF: OCR is a separate, explicit step
}
fmt.Print(result.Markdown)
fmt.Println("printed labels:", result.PageLabels)
```

`MarkdownResult` also exposes `Title`, `PageLabels` (physical page →
`/PageLabels` value) and `Images` (the PNG bytes, names and bounds for
`ImagesSidecar` or `ImagesEmbed`). Page markers stay physical; printed page
numbers are metadata only.

### Extracting EPUB

`Document.ExtractEPUB` runs the same pipeline and returns a complete EPUB 3
archive in memory:

```go
book, err := doc.ExtractEPUB(folio.EPUBOptions{
    // Pages:        []int{11, 12, 13}, // 1-based; empty = all pages
    Tables:       folio.TableHTML,   // or TableGFM / TableAuto
    ChapterLevel: 2,                 // split chapters on H1/H2; 0 = 1
    Cover:        true,              // add a cover image
    CoverPage:    1,                 // 1-based PDF page; 0 defaults to 1
})
if errors.Is(err, folio.ErrNoTextLayer) {
    // scanned PDF: OCR is a separate, explicit step
}
if err := os.WriteFile("book.epub", book.Data, 0o644); err != nil {
    // ...
}
fmt.Println(book.Title, book.Chapters, len(book.Images))
```

Images are always included (set `NoImages: true` for a text-only book). The
`EPUBResult` also carries `Title`, `Author`, `Language`, `Pages`, `TextPages`,
`Chapters` and the packaged `Images`. `EPUBOptions` can override metadata with
`Title`, `Author` and `Language`, and `CSS` is appended to the built-in
e-ink-friendly stylesheet. The identifier is derived from the content, so
regenerating the same PDF yields the same `dc:identifier`.

The extractor uses PDFium's per-character API (`FPDFText_GetUnicode`,
`GetCharOrigin`, `GetCharBox`, `GetFontSize`, `GetFontInfo`) and normalises
PDF user-space coordinates so Y increases bottom-to-top. PDFium reports a
glyph's ink box, not its advance width, so on a line with explicit spaces the
distance to the next glyph is used as the advance; this keeps letter-spaced
headings and fixed-pitch index codes from sprouting spaces between characters.

What the layout stage does:

1. Classify first (`TextSummary`); reject a scan with `ErrNoTextLayer`.
2. Use the PDF bookmark tree for heading levels (up to H6) when available;
   match titles to visible lines and fall back to character-weighted font-size
   tiers for documents without a usable outline.
3. Group glyphs into baseline lines, preserving PDF text-object boundaries for
   overlapping/letter-spaced layouts; merge adjacent same-font runs.
4. Drop running headers/footers in scaled top/bottom bands when they repeat
   (digits normalised), are page numbers, match the document title, or are a
   short `Chapter N`/`Appendix A` label — including their wrapped tail.
5. Attach superscript/subscript runs to their surrounding line.
6. Apply bold/italic from PDFium font names, flags and weight (weights
   outside 100–1000, which some embedded CID fonts report, are ignored). Font
   sizes are the rendered size: the nominal size scaled by the text matrix.
7. Join wrapped paragraphs; keep a line-end hyphen before a lowercase
   continuation (`pop-` + `up` → `pop-up`).
8. Normalise bullets (including Symbol/Wingdings private-use bullets) and
   numbered steps (`13.Set up` → `13. Set up`), indent list continuations,
   and promote short bold numbered lines (`1 DEFINITIONS`, `2.1 Scope`) to
   headings by numbering depth.
9. Collapse TOC dot leaders to ` ... ` and drop U+FFFD replacement markers.
10. Reconstruct ruled tables from vector paths. Every path is split into
    subpaths, so 0.5pt filled border rectangles (Word, LibreOffice), stroked
    lines and multi-rectangle paths all become ruling lines; white cell-padding
    fills are ignored. Collinear border pieces are merged, line ends snapped
    to the rule they meet, and text underlines dropped. Each grid row records
    the column edges its own rules use; consecutive compatible rows form one
    table, so a form that stacks boxes with different column layouts becomes
    several tables with no phantom columns. A row without a rule at an edge is
    still split there when its text sits on both sides; a missing rule
    between two cells is a rowspan. Lines are placed in rows by their vertical
    centre, so a caption above a table stays out of it. Rows and columns with
    no text are pruned.
11. Detect borderless tables from whitespace gutters: columns are the gaps
    that run down every row (with a second pass that splits narrow columns
    such as `Pos.`/`No.`), cells are filled run by run, rows start at the key
    column, and the block ends at a line that bridges a gutter or at a ruled
    box border. Numbered headings and two-column prose are rejected; a table
    needs three rows with two filled cells (two inside a ruled box). Unruled
    rows inside a ruled box take their columns from text alignment.
12. Detect two-column index/TOC pages and two-column running text and render
    their columns in reading order instead of treating them as one wide
    table; side-by-side boxes in one ruled row are read box by box.
13. Optionally render image objects to PNG, filter repeated logos/icons, and
    insert sidecar links or data URIs.
14. Emit `<!-- Page N -->` before each page's content.

Known limitations:

- **Navigation index/TOC.** The extractor now renders index pages column by
  column, but a pathological index can still split a wrapped entry. The index
  is navigation, not knowledge; skip it with `--pages` when extracting content.
- **Merged cells / rowspan.** GFM has no rowspan; merged cells become empty
  cells. Use `--tables html` to preserve rowspan/colspan in HTML, or
  `--tables auto` to switch to HTML only for tables that need it. A rowspan is
  inferred from a missing border, so a border painted over in white still
  reads as two cells.
- **Bold in obfuscated CID fonts** (`CIDFont+F1`) with no usable weight is not
  detected; folio prefers missing emphasis to bolding every line.
- **Images** are off by default. With `--images`, screenshots and diagrams are
  preserved, but text inside them is not OCRed. Repeated logos are filtered.
- **In-cell bullet lists** become inline content in GFM. `--html-tables`
  preserves them as HTML lists inside the cell.
- **Heading levels** use the outline up to H6; without an outline the font-size
  fallback can only infer relative depth.
- **Superscripts/subscripts** are attached by baseline proximity; a marker
  raised far above its line can still be treated separately.
- Page numbers are physical PDF pages; printed page numbers are exposed only in
  `MarkdownResult.PageLabels`.
- A scanned PDF is rejected with an explicit "no text layer" error.
- EPUB inherits the layout limitations above. It packages the PDF's embedded
  raster images; a diagram drawn entirely as vector paths is not rasterized
  into a figure.

### Concurrency

- A `Renderer` is safe to share across goroutines.
- A `Document` is **not** safe for concurrent use — render one page at a time
  from a single goroutine.
- folio serializes every call into PDFium behind a process-wide lock, so it is
  **safe to open and render different documents from many goroutines** — but
  rendering is *serialized, not parallel*. The bundled `libpdfium` is not built
  with `enable_thread_safety`, so two concurrent PDFium calls would crash the
  process (`SIGSEGV`/`SIGBUS` inside `FPDF_RenderPageBitmapWithMatrix`); the
  internal lock prevents that and bounds memory to a single in-flight render.

Scale throughput by parallelising the CPU work you do on the rendered image
(barcode decoding, OCR, hashing) across workers, not by rendering concurrently.
Footprint is dominated by the full-page RGBA buffer (~35 MB for A4 at 300 DPI):
folio reuses one buffer across renders, and you keep memory flat by decoding and
releasing each page before rendering the next.

## Library location

`Options.LibPath` is used if set. Otherwise the library is searched (in order):

1. the `PDFIUM_LIB` environment variable,
2. `./libpdfium.{dylib,so,so.0}` and `./pdfium/…`,
3. the directory of the running executable (and its `pdfium/` subdir).

Set `--lib` or `PDFIUM_LIB` for an explicit path.

## Rendering model

Each page is rendered as follows:

1. Load the document and page.
2. Read the page size in points (CropBox, falling back to MediaBox).
3. `target = round(points * DPI/72)`; `scale = target / points` (so the page
   fills the bitmap exactly — using the raw `DPI/72` leaves a sub-pixel drift).
4. Create a BGRA bitmap, clear it to opaque white.
5. `FPDF_RenderPageBitmapWithMatrix` with a scale matrix and a full-bounds clip
   rect in device coords, `FPDF_ANNOT` flag.
6. Convert the BGRA buffer to `image.NRGBA` (swap R↔B).

### PDFium gotchas (verified against this lib)

These are non-obvious and cost real debugging time — keep them in mind:

- **Clip rect must be the full bitmap `(0,0,w,h)`, not NULL.** A NULL clip
  renders *nothing* (the page comes out blank).
- **`FPDFBitmap_Destroy` takes the handle by value**, not a pointer
  (`void FPDFBitmap_Destroy(FPDF_BITMAP)`). Passing `&handle` intermittently
  crashes (SIGTRAP) because the pointer is treated as a garbage handle.
- **`FPDFPage_GetCropBox`/`GetMediaBox` out-params are `left, bottom, right,
  top`** — not `left, bottom, width, height`. Compute `width = right-left`,
  `height = top-bottom` (they coincide only when the box origin is `(0,0)`).
- **`FPDF_RenderPageBitmapWithMatrix` returns `void`** in this build (not
  `BOOL`).
- The document-close symbol is **`FPDF_CloseDocument`** (older naming), not
  `FPDF_DestroyDocument`.

## Validation

Rendered output was compared pixel-for-pixel against a reference PDFium-based
rasterizer (using the *same* `libpdfium`) at 300 DPI, across a set of
multi-page sample documents. Every page matched to within **≤0.63/255** mean
per-channel difference with **99%+** near-identical pixels; one document
matched exactly (**0.00/255**, 100%).

The residual difference is font anti-aliasing (sub-pixel glyph rendering) and
is immaterial for downstream VLM/OCR use.

## Tests

```sh
go test ./...
```

- `bitmap_test.go` — pure-Go unit tests for the BGRA→NRGBA conversion (channel
  swap, stride/padding). No native library required.
- `renderer_test.go` — integration tests that build a minimal PDF in-memory,
  render it, and assert on size and pixel color. **Skipped** automatically if
  the pdfium library isn't found (set `PDFIUM_LIB` to enable).
- `markdown_test.go` — synthetic-PDF golden tests for heading tiers, paragraph
  joining/hyphenation, lists, a three-column table with a wrapped cell,
  header/footer removal and page markers; plus the explicit no-text-layer
  error. Also skipped when pdfium is unavailable.
- `markdown_features_test.go` — synthetic PDFs with bookmarks, page labels,
  rectangle-grid tables (GFM and HTML), and image objects (off/embed/sidecar).
- `epub_test.go` — Markdown→XHTML conversion (escaping, lists, tables, math,
  images, chapter/nav splitting) and an end-to-end EPUB that checks the OCF
  mimetype, package document, chapters, well-formed XHTML and packaged PNGs;
  also skipped when pdfium is unavailable.
- `cmd/folio/main_test.go` — command tree, page-range parser and mode tests.

## Licensing

- **folio** (this code): **MIT** — see [LICENSE](LICENSE).
- **PDFium** (`libpdfium.{dylib,so,dll}`): **BSD 3-Clause**. It is *not* part
  of this module — you provide the shared library at runtime (see
  [Library location](#library-location)). Because BSD 3-Clause is permissive it
  is fully compatible with MIT, but when you distribute the library alongside
  folio you must preserve PDFium's copyright notice and license text.
