package folio

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"sync"
	"unsafe"
)

// DefaultDPI is used when Options.DPI is zero. 150 DPI puts an A4 page at
// ~1240×1754 px, right around the "large" VLM resolution budget.
const DefaultDPI = 150

// Options configures a Renderer. Zero values are replaced with defaults.
type Options struct {
	// DPI is the rasterization resolution (default DefaultDPI). scale = DPI/72.
	DPI float64
	// LibPath is the path to the pdfium shared library. If empty, common
	// locations are searched (see findLibrary).
	LibPath string
}

// Renderer renders PDF pages to images. A Renderer is safe to share; the
// pdfium library is loaded once, lazily, on first use.
type Renderer struct {
	dpi     float64
	libPath string
}

// pdfiumMu serializes every call into the pdfium C library.
//
// The prebuilt libpdfium is NOT built with enable_thread_safety (this build
// does not even export FPDF_GetFeatureList, so the capability cannot be
// detected at runtime). Its caches and default allocator are process-global,
// so two concurrent FFI calls — even on different documents — race and crash
// the process (SIGSEGV/SIGBUS inside FPDF_RenderPageBitmapWithMatrix).
//
// Holding this lock across each public operation makes folio safe to call from
// multiple goroutines and bounds memory to a single in-flight render: scale
// throughput by parallelising the CPU work you do on the returned image
// (decoding, OCR), not by rendering pages concurrently.
var pdfiumMu sync.Mutex

// renderScratch is the reusable bitmap buffer for RenderPage. Because renders
// are serialized by pdfiumMu, one buffer serves the whole process; it is grown
// on demand and reused, eliminating the per-render multi-megabyte allocation.
// bgraToImage copies the pixels into the returned image, so the scratch is
// free to reuse as soon as RenderPage returns.
var renderScratch []byte

// New creates a Renderer, applying defaults to zero-valued options.
func New(opts Options) *Renderer {
	dpi := opts.DPI
	if dpi <= 0 {
		dpi = DefaultDPI
	}
	return &Renderer{dpi: dpi, libPath: opts.LibPath}
}

// Document is an open PDF ready for page rendering. Callers must Close it.
// A Document is not safe for concurrent use.
type Document struct {
	r     *Renderer
	doc   unsafe.Pointer
	path  string // original file path, for Markdown title/metadata
	pages int    // cached at open; FFI page count is stable and costly to re-fetch
}

// OpenDocument opens the PDF at path for rendering. It loads the pdfium
// library on first use. The caller must Close the returned Document.
func (r *Renderer) OpenDocument(path string) (*Document, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	libPath, err := r.resolveLib()
	if err != nil {
		return nil, err
	}
	if err := bind(libPath); err != nil {
		return nil, err
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	doc := fpdfLoadDocument(path, nil)
	if doc == nil {
		return nil, fmt.Errorf("open %q: pdfium failed to load document (encrypted or corrupt?)", path)
	}
	return &Document{r: r, doc: doc, path: path, pages: fpdfGetPageCount(doc)}, nil
}

// PageCount returns the number of pages in the document.
func (d *Document) PageCount() int {
	return d.pages
}

// RenderPage renders the 0-based page i to an RGBA image, upright: the page's
// /Rotate is applied, so a landscape page stored with /Rotate 90 or 270 comes
// back with swapped (portrait) dimensions. pdfium rotates the content itself;
// the bitmap must be sized to the rotated (displayed) box, or the rotated
// content overflows the unrotated box and renders clipped.
func (d *Document) RenderPage(i int) (image.Image, error) {
	n := d.PageCount()
	if i < 0 || i >= n {
		return nil, fmt.Errorf("page %d out of range [0,%d)", i, n)
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	page := fpdfLoadPage(d.doc, i)
	if page == nil {
		return nil, fmt.Errorf("load page %d: pdfium failed", i)
	}
	defer fpdfClosePage(page)

	wPt, hPt, err := pageSize(page)
	if err != nil {
		return nil, err
	}
	// FPDFPage_GetRotation returns 0/1/2/3 for 0/90/180/270 degrees clockwise.
	// 90 and 270 swap the displayed width and height.
	if r := fpdfPageRotation(page); r == 1 || r == 3 {
		wPt, hPt = hPt, wPt
	}
	base := d.r.dpi / 72.0
	w := clamp1(int(math.Round(wPt * base)))
	h := clamp1(int(math.Round(hPt * base)))
	// Use the exact scale that maps the page onto the rounded target size so
	// the page fills the bitmap precisely (using the raw dpi/72 leaves a
	// sub-pixel drift that misaligns text).
	sx := float64(w) / wPt
	sy := float64(h) / hPt

	stride := w * 4
	need := stride * h
	if cap(renderScratch) < need {
		renderScratch = make([]byte, need)
	}
	buf := renderScratch[:need]
	bmp := fpdfBmpCreateEx(w, h, bitmapBGRA, buf, stride)
	if bmp == nil {
		return nil, fmt.Errorf("create %dx%d bitmap: pdfium failed", w, h)
	}
	defer fpdfBmpDestroy(bmp)

	// Opaque white background, then render the page (with annotations) scaled
	// to the target size. The clip rect is the full bitmap in device coords;
	// passing nil clips the render to nothing.
	fpdfBmpFillRect(bmp, 0, 0, w, h, 0xFFFFFFFF)
	m := fpdfMatrix{A: float32(sx), D: float32(sy)}
	clip := fpdfRectF{Left: 0, Top: 0, Right: float32(w), Bottom: float32(h)}
	fpdfRenderMatrix(bmp, page, &m, &clip, renderAnnot)
	return bgraToImage(buf, w, h, stride), nil
}

// Close releases the document's native resources. It is idempotent.
func (d *Document) Close() error {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	if d.doc != nil {
		fpdfDestroyDoc(d.doc)
		d.doc = nil
	}
	return nil
}

// resolveLib returns the pdfium library path, using the configured path or
// searching common locations.
func (r *Renderer) resolveLib() (string, error) {
	if r.libPath != "" {
		return r.libPath, nil
	}
	return findLibrary()
}

// pageSize returns the page's width and height in points, using the CropBox
// and falling back to the MediaBox. The box out-params are left, bottom,
// right, top, so width = right-left and height = top-bottom.
func pageSize(page unsafe.Pointer) (float64, float64, error) {
	var l, b, r, t float32
	if fpdfPageCropBox(page, &l, &b, &r, &t) != 0 && r > l && t > b {
		return float64(r - l), float64(t - b), nil
	}
	if fpdfPageMediaBox(page, &l, &b, &r, &t) != 0 && r > l && t > b {
		return float64(r - l), float64(t - b), nil
	}
	if w, h := float64(fpdfGetPageWidthF(page)), float64(fpdfGetPageHeightF(page)); w > 0 && h > 0 {
		return w, h, nil
	}
	return 0, 0, fmt.Errorf("determine page size: pdfium returned no box")
}

// findLibrary locates the pdfium shared library, searching (in order) the
// PDFIUM_LIB environment variable, the current directory, ./pdfium/, and the
// directory of the running executable.
func findLibrary() (string, error) {
	names := []string{"libpdfium.dylib", "libpdfium.so", "libpdfium.so.0", "pdfium.dll"}

	if p := os.Getenv("PDFIUM_LIB"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}

	dirs := []string{".", "./pdfium"}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		dirs = append(dirs, exeDir, filepath.Join(exeDir, "pdfium"))
	}
	for _, dir := range dirs {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", ErrNoLibrary
}

func clamp1(v int) int {
	if v < 1 {
		return 1
	}
	return v
}
