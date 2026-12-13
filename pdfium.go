package folio

import (
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
)

// PDFium constants (fpdfview.h).
const (
	bitmapBGRA  = 3 // FPDFBitmap_BGRA: 4 bytes/pixel, B,G,R,A
	renderAnnot = 1 // FPDF_ANNOT: render annotations
)

// FPDF_PAGEOBJ_* types (fpdf_edit.h).
const (
	pageObjectText  = 1
	pageObjectPath  = 2
	pageObjectImage = 3
	pageObjectShade = 4
	pageObjectForm  = 5
)

// fpdfMatrix mirrors pdfium's FPDF_MATRIX (CPDF_Matrix): six float32, no
// padding. It maps page coordinates to device (bitmap) coordinates.
type fpdfMatrix struct{ A, B, C, D, E, F float32 }

// fpdfRectF mirrors pdfium's FPDF_RECTF: four float32 in device or page
// coordinates, in the order left, top, right, bottom (this order is the
// on-memory layout pdfium reads).
type fpdfRectF struct{ Left, Top, Right, Bottom float32 }

// FPDF function pointers, bound against the loaded library. They are
// process-global: pdfium is a single shared library per process.
var (
	fpdfInitLibrary    func()
	fpdfLoadDocument   func(path string, password *byte) unsafe.Pointer
	fpdfGetPageCount   func(doc unsafe.Pointer) int
	fpdfDestroyDoc     func(doc unsafe.Pointer)
	fpdfLoadPage       func(doc unsafe.Pointer, index int) unsafe.Pointer
	fpdfClosePage      func(page unsafe.Pointer)
	fpdfPageCropBox    func(page unsafe.Pointer, l, b, w, h *float32) int
	fpdfPageMediaBox   func(page unsafe.Pointer, l, b, w, h *float32) int
	fpdfPageRotation   func(page unsafe.Pointer) int
	fpdfGetPageWidthF  func(page unsafe.Pointer) float32
	fpdfGetPageHeightF func(page unsafe.Pointer) float32
	fpdfBmpCreateEx    func(w, h, format int, buf []byte, stride int) unsafe.Pointer
	fpdfBmpFillRect    func(bmp unsafe.Pointer, l, t, w, h int, color uint32)
	fpdfBmpDestroy     func(bmp unsafe.Pointer)
	fpdfRenderMatrix   func(bmp, page unsafe.Pointer, m *fpdfMatrix, clip *fpdfRectF, flags int)

	// FPDFText_* — text-page API (fpdf_text.h).
	fpdfTextLoadPage      func(page unsafe.Pointer) unsafe.Pointer // FPDFText_LoadPage
	fpdfTextClosePage     func(textpage unsafe.Pointer)            // FPDFText_ClosePage
	fpdfTextCountChars    func(textpage unsafe.Pointer) int        // FPDFText_CountChars
	fpdfTextGetUnicode    func(textpage unsafe.Pointer, index int) uint32
	fpdfTextGetCharBox    func(textpage unsafe.Pointer, index int, left, right, bottom, top *float64) int
	fpdfTextGetCharOrigin func(textpage unsafe.Pointer, index int, x, y *float64) int
	// fpdfTextGetLooseCharBox is optional (nil on a libpdfium that lacks
	// FPDFText_GetLooseCharBox): its box spans the glyph's advance, from the
	// origin to where the next glyph starts.
	fpdfTextGetLooseCharBox func(textpage unsafe.Pointer, index int, rect *fpdfRectF) int
	fpdfTextGetFontSize     func(textpage unsafe.Pointer, index int) float64
	fpdfTextGetFontInfo     func(textpage unsafe.Pointer, index int, buffer unsafe.Pointer, buflen uintptr, flags *int) uintptr
	fpdfTextGetFontWeight   func(textpage unsafe.Pointer, index int) int
	fpdfTextGetTextObject   func(textpage unsafe.Pointer, index int) unsafe.Pointer
	fpdfTextGetMatrix       func(textpage unsafe.Pointer, index int, matrix *fpdfMatrix) int

	// Document metadata, outlines and page labels (fpdf_doc.h).
	fpdfGetMetaText          func(doc unsafe.Pointer, tag string, buffer unsafe.Pointer, buflen uintptr) uintptr
	fpdfGetPageLabel         func(doc unsafe.Pointer, index int, buffer unsafe.Pointer, buflen uintptr) uintptr
	fpdfBookmarkGetFirst     func(doc, bookmark unsafe.Pointer) unsafe.Pointer
	fpdfBookmarkGetNext      func(doc, bookmark unsafe.Pointer) unsafe.Pointer
	fpdfBookmarkGetTitle     func(bookmark unsafe.Pointer, buffer unsafe.Pointer, buflen uintptr) uintptr
	fpdfBookmarkGetDest      func(doc, bookmark unsafe.Pointer) unsafe.Pointer
	fpdfBookmarkGetAction    func(bookmark unsafe.Pointer) unsafe.Pointer
	fpdfActionGetDest        func(doc, action unsafe.Pointer) unsafe.Pointer
	fpdfDestGetDestPageIndex func(doc, dest unsafe.Pointer) int

	// Page objects (fpdf_edit.h).
	fpdfPageCountObjects          func(page unsafe.Pointer) int
	fpdfPageGetObject             func(page unsafe.Pointer, index int) unsafe.Pointer
	fpdfPageObjGetType            func(obj unsafe.Pointer) int
	fpdfPageObjGetBounds          func(obj unsafe.Pointer, left, bottom, right, top *float32) int
	fpdfPathCountSegments         func(path unsafe.Pointer) int
	fpdfPathGetPathSegment        func(path unsafe.Pointer, index int) unsafe.Pointer
	fpdfPathSegmentGetPoint       func(segment unsafe.Pointer, x, y *float32) int32
	fpdfPathSegmentGetType        func(segment unsafe.Pointer) int32
	fpdfPathSegmentGetClose       func(segment unsafe.Pointer) int32
	fpdfPathGetDrawMode           func(path unsafe.Pointer, fillmode *int32, stroke *int32) int32
	fpdfPageObjGetMatrix          func(obj unsafe.Pointer, matrix *fpdfMatrix) int32
	fpdfPageObjGetFillColor       func(obj unsafe.Pointer, r, g, b, a *uint32) int32
	fpdfPageObjGetStrokeColor     func(obj unsafe.Pointer, r, g, b, a *uint32) int32
	fpdfFormObjCountObjects       func(form unsafe.Pointer) int
	fpdfFormObjGetObject          func(form unsafe.Pointer, index uint32) unsafe.Pointer
	fpdfImageObjGetRenderedBitmap func(doc, page, obj unsafe.Pointer) unsafe.Pointer
	fpdfImageObjGetBitmap         func(obj unsafe.Pointer) unsafe.Pointer
	fpdfImageObjGetPixelSize      func(obj unsafe.Pointer, width, height *uint32) int
	fpdfBitmapGetBuffer           func(bitmap unsafe.Pointer) unsafe.Pointer
	fpdfBitmapGetWidth            func(bitmap unsafe.Pointer) int
	fpdfBitmapGetHeight           func(bitmap unsafe.Pointer) int
	fpdfBitmapGetStride           func(bitmap unsafe.Pointer) int
	fpdfBitmapGetFormat           func(bitmap unsafe.Pointer) int
)

var (
	bindOnce sync.Once
	bindErr  error
)

// bind loads the pdfium shared library at libPath and registers the FPDF
// symbols. It is idempotent — the first call wins and later calls return the
// same result. libPath must be non-empty and resolvable.
func bind(libPath string) error {
	bindOnce.Do(func() {
		handle, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			bindErr = fmt.Errorf("load pdfium %q: %w", libPath, err)
			return
		}
		purego.RegisterLibFunc(&fpdfInitLibrary, handle, "FPDF_InitLibrary")
		purego.RegisterLibFunc(&fpdfLoadDocument, handle, "FPDF_LoadDocument")
		purego.RegisterLibFunc(&fpdfGetPageCount, handle, "FPDF_GetPageCount")
		purego.RegisterLibFunc(&fpdfDestroyDoc, handle, "FPDF_CloseDocument")
		purego.RegisterLibFunc(&fpdfLoadPage, handle, "FPDF_LoadPage")
		purego.RegisterLibFunc(&fpdfClosePage, handle, "FPDF_ClosePage")
		purego.RegisterLibFunc(&fpdfPageCropBox, handle, "FPDFPage_GetCropBox")
		purego.RegisterLibFunc(&fpdfPageMediaBox, handle, "FPDFPage_GetMediaBox")
		purego.RegisterLibFunc(&fpdfPageRotation, handle, "FPDFPage_GetRotation")
		purego.RegisterLibFunc(&fpdfGetPageWidthF, handle, "FPDF_GetPageWidthF")
		purego.RegisterLibFunc(&fpdfGetPageHeightF, handle, "FPDF_GetPageHeightF")
		purego.RegisterLibFunc(&fpdfBmpCreateEx, handle, "FPDFBitmap_CreateEx")
		purego.RegisterLibFunc(&fpdfBmpFillRect, handle, "FPDFBitmap_FillRect")
		purego.RegisterLibFunc(&fpdfBmpDestroy, handle, "FPDFBitmap_Destroy")
		purego.RegisterLibFunc(&fpdfRenderMatrix, handle, "FPDF_RenderPageBitmapWithMatrix")
		purego.RegisterLibFunc(&fpdfTextLoadPage, handle, "FPDFText_LoadPage")
		purego.RegisterLibFunc(&fpdfTextClosePage, handle, "FPDFText_ClosePage")
		purego.RegisterLibFunc(&fpdfTextCountChars, handle, "FPDFText_CountChars")
		purego.RegisterLibFunc(&fpdfTextGetUnicode, handle, "FPDFText_GetUnicode")
		purego.RegisterLibFunc(&fpdfTextGetCharBox, handle, "FPDFText_GetCharBox")
		purego.RegisterLibFunc(&fpdfTextGetCharOrigin, handle, "FPDFText_GetCharOrigin")
		if _, err := purego.Dlsym(handle, "FPDFText_GetLooseCharBox"); err == nil {
			purego.RegisterLibFunc(&fpdfTextGetLooseCharBox, handle, "FPDFText_GetLooseCharBox")
		}
		purego.RegisterLibFunc(&fpdfTextGetFontSize, handle, "FPDFText_GetFontSize")
		purego.RegisterLibFunc(&fpdfTextGetFontInfo, handle, "FPDFText_GetFontInfo")
		purego.RegisterLibFunc(&fpdfTextGetFontWeight, handle, "FPDFText_GetFontWeight")
		purego.RegisterLibFunc(&fpdfTextGetTextObject, handle, "FPDFText_GetTextObject")
		purego.RegisterLibFunc(&fpdfTextGetMatrix, handle, "FPDFText_GetMatrix")
		purego.RegisterLibFunc(&fpdfGetMetaText, handle, "FPDF_GetMetaText")
		purego.RegisterLibFunc(&fpdfGetPageLabel, handle, "FPDF_GetPageLabel")
		purego.RegisterLibFunc(&fpdfBookmarkGetFirst, handle, "FPDFBookmark_GetFirstChild")
		purego.RegisterLibFunc(&fpdfBookmarkGetNext, handle, "FPDFBookmark_GetNextSibling")
		purego.RegisterLibFunc(&fpdfBookmarkGetTitle, handle, "FPDFBookmark_GetTitle")
		purego.RegisterLibFunc(&fpdfBookmarkGetDest, handle, "FPDFBookmark_GetDest")
		purego.RegisterLibFunc(&fpdfBookmarkGetAction, handle, "FPDFBookmark_GetAction")
		purego.RegisterLibFunc(&fpdfActionGetDest, handle, "FPDFAction_GetDest")
		purego.RegisterLibFunc(&fpdfDestGetDestPageIndex, handle, "FPDFDest_GetDestPageIndex")
		purego.RegisterLibFunc(&fpdfPageCountObjects, handle, "FPDFPage_CountObjects")
		purego.RegisterLibFunc(&fpdfPageGetObject, handle, "FPDFPage_GetObject")
		purego.RegisterLibFunc(&fpdfPageObjGetType, handle, "FPDFPageObj_GetType")
		purego.RegisterLibFunc(&fpdfPageObjGetBounds, handle, "FPDFPageObj_GetBounds")
		purego.RegisterLibFunc(&fpdfPathCountSegments, handle, "FPDFPath_CountSegments")
		purego.RegisterLibFunc(&fpdfPathGetPathSegment, handle, "FPDFPath_GetPathSegment")
		purego.RegisterLibFunc(&fpdfPathSegmentGetPoint, handle, "FPDFPathSegment_GetPoint")
		purego.RegisterLibFunc(&fpdfPathSegmentGetType, handle, "FPDFPathSegment_GetType")
		purego.RegisterLibFunc(&fpdfPathSegmentGetClose, handle, "FPDFPathSegment_GetClose")
		purego.RegisterLibFunc(&fpdfPathGetDrawMode, handle, "FPDFPath_GetDrawMode")
		purego.RegisterLibFunc(&fpdfPageObjGetMatrix, handle, "FPDFPageObj_GetMatrix")
		purego.RegisterLibFunc(&fpdfPageObjGetFillColor, handle, "FPDFPageObj_GetFillColor")
		purego.RegisterLibFunc(&fpdfPageObjGetStrokeColor, handle, "FPDFPageObj_GetStrokeColor")
		purego.RegisterLibFunc(&fpdfFormObjCountObjects, handle, "FPDFFormObj_CountObjects")
		purego.RegisterLibFunc(&fpdfFormObjGetObject, handle, "FPDFFormObj_GetObject")
		purego.RegisterLibFunc(&fpdfImageObjGetRenderedBitmap, handle, "FPDFImageObj_GetRenderedBitmap")
		purego.RegisterLibFunc(&fpdfImageObjGetBitmap, handle, "FPDFImageObj_GetBitmap")
		purego.RegisterLibFunc(&fpdfImageObjGetPixelSize, handle, "FPDFImageObj_GetImagePixelSize")
		purego.RegisterLibFunc(&fpdfBitmapGetBuffer, handle, "FPDFBitmap_GetBuffer")
		purego.RegisterLibFunc(&fpdfBitmapGetWidth, handle, "FPDFBitmap_GetWidth")
		purego.RegisterLibFunc(&fpdfBitmapGetHeight, handle, "FPDFBitmap_GetHeight")
		purego.RegisterLibFunc(&fpdfBitmapGetStride, handle, "FPDFBitmap_GetStride")
		purego.RegisterLibFunc(&fpdfBitmapGetFormat, handle, "FPDFBitmap_GetFormat")
		fpdfInitLibrary()
	})
	return bindErr
}

// pdfGlyph is one character as PDFium reports it, normalised to folio's layout
// convention: X grows right, Y grows up from the bottom of the crop box (the
// PDF "user space" PDFium returns, shifted so the crop-box bottom is zero).
type pdfGlyph struct {
	text   string
	font   string
	size   float64
	x, y   float64 // x is the glyph origin; y is the baseline
	w      float64 // advance (char-box width)
	ink    float64 // ink-box width, before advances were smoothed
	bold   bool
	italic bool
	// rotated marks text whose direction is not horizontal: a rotated stamp
	// in the margin, a landscape figure's labels. Its glyphs share neither a
	// baseline nor a reading order with the page, so the layout ignores them.
	rotated bool
	obj     unsafe.Pointer // PDFium text object, to preserve run boundaries
}

// pdfRect is a rectangle in folio's normalised page coordinates: X grows
// right from the crop-box left, Y grows up from the crop-box bottom.
type pdfRect struct {
	Left, Bottom, Right, Top float64
}

func (r pdfRect) Width() float64  { return r.Right - r.Left }
func (r pdfRect) Height() float64 { return r.Top - r.Bottom }
func (r pdfRect) Area() float64   { return r.Width() * r.Height() }

// pdfHLine is a horizontal ruling line in normalised page coordinates.
type pdfHLine struct {
	Y, X1, X2 float64
}

// pdfVLine is a vertical ruling line in normalised page coordinates.
type pdfVLine struct {
	X, Y1, Y2 float64
}

// pdfImageRef is an image object's geometry. Data is filled only when the
// caller has asked for image extraction and the image survived filtering.
type pdfImageRef struct {
	Index       int
	Rect        pdfRect
	PixelWidth  int
	PixelHeight int
	Key         string
	Data        []byte
	Name        string
}

// pageData is one page's text glyphs and drawable objects, extracted during a
// single PDFium page load.
type pageData struct {
	Width  float64
	Height float64
	Glyphs []pdfGlyph
	Rects  []pdfRect
	HLines []pdfHLine
	VLines []pdfVLine
	Images []pdfImageRef
}

// pdfBookmark is one outline entry. Page is 1-based; 0 means the bookmark has
// no usable destination.
type pdfBookmark struct {
	Title string
	Depth int
	Page  int
	Order int
}

// extractPageData extracts page i (0-based) as glyphs plus the path rectangles
// and image metadata the Markdown layout uses. Coordinates are normalised so
// the crop-box left/bottom is (0,0).
func (d *Document) extractPageData(i int) (pageData, error) {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	page := fpdfLoadPage(d.doc, i)
	if page == nil {
		return pageData{}, fmt.Errorf("folio: load page %d for text failed", i)
	}
	defer fpdfClosePage(page)

	left, bottom, right, top, ok := pageBox(page)
	var pd pageData
	if ok {
		pd.Width = right - left
		pd.Height = top - bottom
	}
	if pd.Width <= 0 || pd.Height <= 0 {
		// Some presentation PDFs have a page box that FPDFPage_GetCropBox and
		// GetMediaBox cannot read in this PDFium build, while the page-size
		// accessors still work.
		pd.Width = float64(fpdfGetPageWidthF(page))
		pd.Height = float64(fpdfGetPageHeightF(page))
	}

	pd.Rects, pd.HLines, pd.VLines, pd.Images = pageObjects(page, left, bottom)

	tp := fpdfTextLoadPage(page)
	if tp == nil {
		return pd, nil
	}
	defer fpdfTextClosePage(tp)

	n := fpdfTextCountChars(tp)
	if n <= 0 {
		return pd, nil
	}

	// A text object is one text-showing operator with one font and size, so
	// font metadata can be cached per object. This cuts three FFI calls per
	// character on dense pages.
	type fontInfo struct {
		name         string
		bold, italic bool
		size         float64
		horizontal   bool
	}
	cache := make(map[unsafe.Pointer]fontInfo)
	var buf [256]byte

	glyphs := make([]pdfGlyph, 0, n)
	var prev pdfGlyph
	havePrev := false
	for index := 0; index < n; index++ {
		u := fpdfTextGetUnicode(tp, index)
		if u == 0 || u == 0xFFFD || u == 0xFFFE {
			// 0 is an unmapped glyph; U+FFFD is the visible replacement marker
			// some guides leave behind; U+FFFE is PDFium's separator after a
			// line-end hyphen. None is content.
			continue
		}
		r := normalizeTextRune(rune(u))
		if r == 0 {
			continue
		}
		text := string(r)

		var ox, oy float64
		originOK := fpdfTextGetCharOrigin(tp, index, &ox, &oy) != 0
		var charLeft, charRight, charBottom, charTop float64
		boxOK := fpdfTextGetCharBox(tp, index, &charLeft, &charRight, &charBottom, &charTop) != 0

		w := 0.0
		if boxOK {
			w = charRight - charLeft
		}
		ink := w
		if originOK {
			w = glyphAdvance(w, ox, charRight, boxOK, func(r *fpdfRectF) bool {
				return fpdfTextGetLooseCharBox != nil && fpdfTextGetLooseCharBox(tp, index, r) != 0
			})
		}
		if !originOK {
			switch {
			case havePrev:
				ox, oy = prev.x+prev.w, prev.y
			case boxOK:
				ox, oy = charLeft, charBottom
			default:
				continue
			}
		}

		space := strings.TrimSpace(text) == ""
		obj := fpdfTextGetTextObject(tp, index)
		font := ""
		size := 0.0
		bold, italic, horizontal := false, false, true
		if space && havePrev {
			// Generated spaces have no text object of their own; inherit the
			// preceding run's style so they merge instead of forming a line.
			font, size, bold, italic, horizontal = prev.font, prev.size, prev.bold, prev.italic, !prev.rotated
			if obj == nil {
				obj = prev.obj
			}
		} else {
			fi, cached := fontInfo{}, false
			if obj != nil {
				fi, cached = cache[obj]
			}
			if !cached {
				var flags int
				length := fpdfTextGetFontInfo(tp, index, unsafe.Pointer(&buf[0]), uintptr(len(buf)), &flags)
				name := ""
				if length > 0 {
					end := int(length)
					if end > len(buf) {
						end = len(buf)
					}
					if end > 0 && buf[end-1] == 0 {
						end--
					}
					name = string(buf[:end])
				}
				lower := strings.ToLower(name)
				var matrix fpdfMatrix
				matOK := fpdfTextGetMatrix(tp, index, &matrix) != 0
				size := effectiveFontSize(fpdfTextGetFontSize(tp, index), func(m *fpdfMatrix) bool {
					if !matOK {
						return false
					}
					*m = matrix
					return true
				})
				fi = fontInfo{
					name:       name,
					size:       size,
					bold:       strings.Contains(lower, "bold") || strings.Contains(lower, "black") || strings.Contains(lower, "heavy") || flags&0x40000 != 0,
					italic:     strings.Contains(lower, "italic") || strings.Contains(lower, "oblique") || flags&0x40 != 0,
					horizontal: !matOK || horizontalText(matrix),
				}
				if boldWeight(fpdfTextGetFontWeight(tp, index)) {
					fi.bold = true
				}
				if obj != nil {
					cache[obj] = fi
				}
			}
			font, size, bold, italic, horizontal = fi.name, fi.size, fi.bold, fi.italic, fi.horizontal
		}
		if size <= 0 {
			// A generated space with no previous glyph can arrive before the
			// first visible character; it carries no layout information.
			if space {
				continue
			}
			size = 10
		}

		g := pdfGlyph{
			text: text, font: font, size: size,
			x: ox - left, y: oy - bottom, w: w, ink: ink,
			bold: bold, italic: italic, rotated: !horizontal, obj: obj,
		}
		glyphs = append(glyphs, g)
		prev, havePrev = g, true
	}
	pd.Glyphs = glyphs
	return pd, nil
}

// glyphAdvance is the width a glyph occupies from its origin, the quantity the
// layout compares against the next glyph's origin. The ink box alone is wrong
// for that: it starts after the left side bearing and stops short of the
// advance, so a narrow glyph in tabular figures ("1", ",", ".") leaves a gap
// as wide as a word space and numbers split ("15, 00", "1 8").
//
// PDFium's loose char box spans the advance (origin to next origin); it is
// used when it starts at the origin (horizontal text). Otherwise the ink
// extent measured from the origin is the best estimate. inkW is returned
// unchanged when neither is usable.
func glyphAdvance(inkW, ox, inkRight float64, boxOK bool, loose func(*fpdfRectF) bool) float64 {
	var r fpdfRectF
	if loose(&r) {
		left, right := float64(r.Left), float64(r.Right)
		if adv := right - left; adv > 0 && math.Abs(left-ox) < 0.5 {
			return math.Max(adv, inkW)
		}
	}
	if boxOK && inkRight-ox > inkW {
		return inkRight - ox
	}
	return inkW
}

// horizontalText reports whether a text matrix keeps the glyph's baseline
// horizontal. The text-space x axis maps to (A,B); a rotated stamp or a
// landscape figure's labels point it mostly up or down.
func horizontalText(m fpdfMatrix) bool {
	h := math.Hypot(float64(m.A), float64(m.B))
	if h < 0.01 {
		// Some fonts report only the vertical scale; a glyph with no
		// horizontal component is a dot or a broken matrix, not rotated text.
		return true
	}
	return math.Abs(float64(m.B)) <= h*0.12
}

// effectiveFontSize is the rendered size of a glyph in page points: the
// nominal Tf size scaled by the text matrix (which PDFium reports combined
// with the CTM). Presentation PDFs set "/F1 1 Tf" and put the size in the
// matrix; Word scales the whole page by 0.75 and sets 16pt for 12pt text.
// Either way the nominal size alone is wrong for every point-based threshold.
func effectiveFontSize(nominal float64, matrix func(*fpdfMatrix) bool) float64 {
	var m fpdfMatrix
	if !matrix(&m) {
		return nominal
	}
	scale := math.Hypot(float64(m.C), float64(m.D))
	if scale < 0.01 {
		scale = math.Hypot(float64(m.A), float64(m.B))
	}
	if scale < 0.01 {
		return nominal
	}
	size := nominal * scale
	if size < 2 || size > 400 {
		// An implausible product means the matrix already carries the size
		// differently; keep whichever factor is a plausible point size.
		switch {
		case nominal >= 2 && nominal <= 400:
			return nominal
		case scale >= 2 && scale <= 400:
			return scale
		}
	}
	return size
}

// boldWeight interprets FPDFText_GetFontWeight. It returns -1 on failure and,
// for some embedded CID fonts, values like 3552 derived from unrelated font
// data: only the CSS-style 100..1000 range is a weight.
func boldWeight(w int) bool {
	return w >= 600 && w <= 1000
}

// pageGlyphs is the text-only view used by tests and callers that do not need
// page objects.
func (d *Document) pageGlyphs(i int) ([]pdfGlyph, float64, error) {
	pd, err := d.extractPageData(i)
	return pd.Glyphs, pd.Height, err
}

// pageObjects extracts table geometry (ruling lines and cell rectangles, see
// paths.go) and image metadata from an already-loaded page. Decorative shapes
// are left for the layout stage to filter.
func pageObjects(page unsafe.Pointer, pageLeft, pageBottom float64) ([]pdfRect, []pdfHLine, []pdfVLine, []pdfImageRef) {
	n := fpdfPageCountObjects(page)
	if n <= 0 {
		return nil, nil, nil, nil
	}
	var geom pathGeometry
	var images []pdfImageRef
	for i := 0; i < n; i++ {
		obj := fpdfPageGetObject(page, i)
		if obj == nil {
			continue
		}
		typ := fpdfPageObjGetType(obj)
		if typ == pageObjectPath || typ == pageObjectForm {
			collectPaths(obj, identityMatrix, &geom, 0)
			continue
		}
		var l, b, r, t float32
		if fpdfPageObjGetBounds(obj, &l, &b, &r, &t) == 0 {
			continue
		}
		rect := pdfRect{
			Left: float64(l) - pageLeft, Bottom: float64(b) - pageBottom,
			Right: float64(r) - pageLeft, Top: float64(t) - pageBottom,
		}
		if rect.Width() <= 0 || rect.Height() <= 0 {
			continue
		}
		switch typ {
		case pageObjectImage:
			var pw, ph uint32
			if fpdfImageObjGetPixelSize(obj, &pw, &ph) != 0 {
				images = append(images, pdfImageRef{
					Index:       i,
					Rect:        rect,
					PixelWidth:  int(pw),
					PixelHeight: int(ph),
					Key:         imageKey(rect, int(pw), int(ph)),
				})
			}
		}
	}
	geom.shift(pageLeft, pageBottom)
	return geom.rects, geom.hlines, geom.vlines, images
}

func imageKey(r pdfRect, width, height int) string {
	return fmt.Sprintf("%.1f,%.1f,%.1f,%.1f,%d,%d",
		r.Left, r.Bottom, r.Right, r.Top, width, height)
}

// imageObjectCounts counts image-object identities across every page. It is
// used to drop running logos without rendering them first.
func (d *Document) imageObjectCounts() (map[string]int, error) {
	counts := map[string]int{}
	total := d.PageCount()
	for i := 0; i < total; i++ {
		pdfiumMu.Lock()
		page := fpdfLoadPage(d.doc, i)
		if page == nil {
			pdfiumMu.Unlock()
			return nil, fmt.Errorf("folio: load page %d for images failed", i)
		}
		left, bottom, _, _, _ := pageBox(page)
		_, _, _, images := pageObjects(page, left, bottom)
		fpdfClosePage(page)
		pdfiumMu.Unlock()
		seen := map[string]bool{}
		for _, img := range images {
			if seen[img.Key] {
				continue
			}
			seen[img.Key] = true
			counts[img.Key]++
		}
	}
	return counts, nil
}

// renderImageObjects renders the selected image object indices on page i.
func (d *Document) renderImageObjects(i int, keep map[int]bool) (map[int]image.Image, error) {
	out := map[int]image.Image{}
	if len(keep) == 0 {
		return out, nil
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	page := fpdfLoadPage(d.doc, i)
	if page == nil {
		return nil, fmt.Errorf("folio: load page %d for images failed", i)
	}
	defer fpdfClosePage(page)

	for index := range keep {
		obj := fpdfPageGetObject(page, index)
		if obj == nil || fpdfPageObjGetType(obj) != pageObjectImage {
			continue
		}
		for _, bmp := range []unsafe.Pointer{
			fpdfImageObjGetRenderedBitmap(d.doc, page, obj),
			fpdfImageObjGetBitmap(obj),
		} {
			if bmp == nil {
				continue
			}
			img := bitmapToImage(bmp)
			fpdfBmpDestroy(bmp)
			if img != nil {
				out[index] = img
				break
			}
		}
	}
	return out, nil
}

// bitmapToImage copies a PDFium bitmap into a Go image. PDFium may return
// BGRA, BGR, or grayscale depending on the source image.
func bitmapToImage(bmp unsafe.Pointer) image.Image {
	w := fpdfBitmapGetWidth(bmp)
	h := fpdfBitmapGetHeight(bmp)
	stride := fpdfBitmapGetStride(bmp)
	format := fpdfBitmapGetFormat(bmp)
	buf := fpdfBitmapGetBuffer(bmp)
	if w <= 0 || h <= 0 || stride <= 0 || buf == nil {
		return nil
	}
	src := unsafe.Slice((*byte)(buf), stride*h)
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := src[y*stride:]
		d := dst.Pix[y*dst.Stride:]
		switch format {
		case 3: // BGRA
			for x := 0; x < w; x++ {
				s := row[x*4:]
				d[x*4+0], d[x*4+1], d[x*4+2], d[x*4+3] = s[2], s[1], s[0], s[3]
			}
		case 2: // BGR
			for x := 0; x < w; x++ {
				s := row[x*3:]
				d[x*4+0], d[x*4+1], d[x*4+2], d[x*4+3] = s[2], s[1], s[0], 0xFF
			}
		case 1: // grayscale
			for x := 0; x < w; x++ {
				v := row[x]
				d[x*4+0], d[x*4+1], d[x*4+2], d[x*4+3] = v, v, v, 0xFF
			}
		default:
			return nil
		}
	}
	return dst
}

// bookmarks returns the document outline flattened in reading order.
func (d *Document) bookmarks() []pdfBookmark {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	var out []pdfBookmark
	seen := map[unsafe.Pointer]bool{}
	order := 0
	var walk func(bookmark unsafe.Pointer, depth int)
	walk = func(bookmark unsafe.Pointer, depth int) {
		for bookmark != nil && depth <= 16 {
			if seen[bookmark] {
				return
			}
			seen[bookmark] = true
			title := readUTF16(func(buf unsafe.Pointer, n uintptr) uintptr {
				return fpdfBookmarkGetTitle(bookmark, buf, n)
			})
			title = strings.Join(strings.Fields(title), " ")
			page := 0
			dest := fpdfBookmarkGetDest(d.doc, bookmark)
			if dest == nil {
				if action := fpdfBookmarkGetAction(bookmark); action != nil {
					dest = fpdfActionGetDest(d.doc, action)
				}
			}
			if dest != nil {
				if index := fpdfDestGetDestPageIndex(d.doc, dest); index >= 0 {
					page = index + 1
				}
			}
			if title != "" {
				out = append(out, pdfBookmark{Title: title, Depth: depth, Page: page, Order: order})
				order++
			}
			walk(fpdfBookmarkGetFirst(d.doc, bookmark), depth+1)
			bookmark = fpdfBookmarkGetNext(d.doc, bookmark)
		}
	}
	walk(fpdfBookmarkGetFirst(d.doc, nil), 1)
	return out
}

// pageLabels returns the /PageLabels value for every physical page.
func (d *Document) pageLabels() map[int]string {
	total := d.PageCount()
	out := make(map[int]string, total)
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	for i := 0; i < total; i++ {
		label := readUTF16(func(buf unsafe.Pointer, n uintptr) uintptr {
			return fpdfGetPageLabel(d.doc, i, buf, n)
		})
		if label != "" {
			out[i+1] = label
		}
	}
	return out
}

// documentTitle reads the PDF metadata title, if present.
func (d *Document) documentTitle() string {
	return d.metaText("Title")
}

// documentAuthor reads the PDF metadata author, if present.
func (d *Document) documentAuthor() string {
	return d.metaText("Author")
}

// metaText reads one /Info metadata value, normalising whitespace.
func (d *Document) metaText(name string) string {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	value := readUTF16(func(buf unsafe.Pointer, n uintptr) uintptr {
		return fpdfGetMetaText(d.doc, name, buf, n)
	})
	return strings.Join(strings.Fields(value), " ")
}

func readUTF16(get func(buf unsafe.Pointer, n uintptr) uintptr) string {
	n := int(get(nil, 0))
	if n <= 2 {
		return ""
	}
	buf := make([]byte, n)
	get(unsafe.Pointer(&buf[0]), uintptr(len(buf)))
	if len(buf) >= 2 {
		buf = buf[:len(buf)-2]
	}
	return utf16LEString(buf)
}

func utf16LEString(b []byte) string {
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(units))
}

// normalizeTextRune maps the control values PDFium can return for base-14
// fonts without a ToUnicode table to the characters they stand for, and drops
// values that carry no text. In particular U+0002 is a line-end hyphen PDFium
// detected, and the 0x80–0x9F range is Windows-1252.
func normalizeTextRune(r rune) rune {
	switch r {
	case 0x02:
		return '-'
	case '\t':
		return ' '
	}
	if r < 0x20 || r == 0x7F {
		return 0
	}
	if mapped, ok := symbolBullets[r]; ok {
		return mapped
	}
	if r >= 0x80 && r <= 0x9F {
		if mapped, ok := windows1252[r]; ok {
			return mapped
		}
		return 0
	}
	return r
}

// symbolBullets maps the private-use code points that Symbol and Wingdings
// list bullets extract as (Word's default bullets) to their Unicode shapes.
var symbolBullets = map[rune]rune{
	0xF0B7: '•', // Symbol bullet
	0xF0A7: '▪', // Wingdings small square
	0xF06C: '●', // Wingdings filled circle
	0xF06E: '■', // Wingdings filled square
	0xF071: '❑', // Wingdings shadowed square
	0xF076: '❖', // Wingdings diamond
	0xF0A8: '□', // Wingdings empty square
	0xF0D8: '➢', // Wingdings arrowhead
	0xF0E0: '➢', // Wingdings arrow
	0xF0FC: '✓', // Wingdings check
	0xF0D2: '●', // Symbol filled circle variant
}

var windows1252 = map[rune]rune{
	0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…',
	0x86: '†', 0x87: '‡', 0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š',
	0x8B: '‹', 0x8C: 'Œ', 0x8E: 'Ž', 0x91: '‘', 0x92: '’',
	0x93: '“', 0x94: '”', 0x95: '•', 0x96: '–', 0x97: '—',
	0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›', 0x9C: 'œ',
	0x9E: 'ž', 0x9F: 'Ÿ',
}

// pageBox returns the page's crop box (falling back to the media box) as
// left, bottom, right, top in PDF user space.
func pageBox(page unsafe.Pointer) (left, bottom, right, top float64, ok bool) {
	var l, b, r, t float32
	if fpdfPageCropBox(page, &l, &b, &r, &t) != 0 && r > l && t > b {
		return float64(l), float64(b), float64(r), float64(t), true
	}
	if fpdfPageMediaBox(page, &l, &b, &r, &t) != 0 && r > l && t > b {
		return float64(l), float64(b), float64(r), float64(t), true
	}
	return 0, 0, 0, 0, false
}
