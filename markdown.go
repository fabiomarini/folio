package folio

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unsafe"
)

// wordGap is the X distance between two runs that means a word boundary even
// when the PDF has no space glyph between them.
const wordGap = 2.0

// TableMode selects how tables are rendered.
type TableMode int

const (
	// TableGFM is the default: GitHub-flavoured Markdown tables. Merged cells
	// become empty cells because Markdown has no rowspan/colspan.
	TableGFM TableMode = iota
	// TableHTML renders tables as HTML, preserving rowspan/colspan and
	// in-cell block content.
	TableHTML
	// TableAuto renders GFM, except a ruled table with merged cells that
	// carry text (a real rowspan/colspan), which GFM would flatten into
	// misaligned rows: that table is rendered as HTML.
	TableAuto
)

// ImageMode selects whether page images are extracted and how they are
// referenced from the Markdown.
type ImageMode int

const (
	// ImagesOff is the default: images are ignored.
	ImagesOff ImageMode = iota
	// ImagesEmbed writes each image as a data URI in the Markdown.
	ImagesEmbed
	// ImagesSidecar writes relative image links. The caller (or the CLI) is
	// responsible for writing the returned assets alongside the Markdown.
	ImagesSidecar
)

// MarkdownOptions configures Markdown extraction from an open Document.
type MarkdownOptions struct {
	// Pages lists the 1-based physical pages to extract, in ascending order.
	// An empty list means every page. Pages outside the document are an error.
	Pages []int

	// NoPageMarkers omits the "<!-- Page N -->" comments. They are on by
	// default so a chunker or citation can recover the physical page.
	NoPageMarkers bool

	// Tables selects GFM (default) or HTML table output.
	Tables TableMode

	// Images selects whether image objects are ignored (default), embedded as
	// data URIs, or linked as sidecar files.
	Images ImageMode

	// ImageDir is the link prefix used by ImagesSidecar. It is not a filesystem
	// operation: the library returns the image bytes in MarkdownResult.Images
	// and the caller writes them wherever ImageDir points.
	ImageDir string
}

// MarkdownImage is one extracted image object.
type MarkdownImage struct {
	Page      int
	Index     int
	Name      string
	MediaType string
	Data      []byte
	Bounds    Rect
	Alt       string
}

// Rect is a rectangle in page points, with the origin at the crop-box
// left/bottom and Y increasing upward.
type Rect struct {
	Left, Bottom, Right, Top float64
}

// MarkdownResult is the extracted Markdown plus what the extractor saw.
type MarkdownResult struct {
	// Markdown is the document body. Pages are separated by blank-line
	// terminated "<!-- Page N -->" comments unless NoPageMarkers was set.
	Markdown string

	// Title is the document title, from PDF metadata, a cover-page bookmark,
	// or the file name, in that order.
	Title string

	// Pages is the total page count of the document.
	Pages int

	// TextPages is the number of pages that contributed content.
	TextPages int

	// PageLabels maps 1-based physical page numbers to the PDF's printed page
	// label (/PageLabels). It is nil when the document has no page labels.
	PageLabels map[int]string

	// Images contains every image asset that survived filtering when image
	// extraction is enabled.
	Images []MarkdownImage
}

// ExtractMarkdown converts the document's text layer to Markdown: headings,
// paragraphs, bullet and numbered lists, GFM tables and physical page markers.
//
// It classifies the document first. A PDF with no usable text layer is
// rejected with ErrNoTextLayer — folio never silently returns an empty
// document and never OCRs.
func (d *Document) ExtractMarkdown(opts MarkdownOptions) (MarkdownResult, error) {
	total := d.PageCount()
	result := MarkdownResult{Pages: total, PageLabels: d.pageLabels()}
	if total == 0 {
		return result, fmt.Errorf("folio: %s has no pages", d.displayName())
	}

	summary, err := d.TextSummary()
	if err != nil {
		return result, err
	}
	if summary.AllScanned {
		return result, fmt.Errorf("%w: %s", ErrNoTextLayer, d.displayName())
	}

	selected, err := selectPages(opts.Pages, total)
	if err != nil {
		return result, err
	}

	bookmarks := d.bookmarks()
	title := d.documentTitle()
	if title == "" {
		// A cover-page bookmark usually carries the document title. A deeper
		// bookmark is a section ("Introduction"), not the title: using it
		// would make the outline skip that section's own heading.
		for _, bm := range bookmarks {
			if bm.Depth == 1 && bm.Title != "" && bm.Page == 1 {
				title = bm.Title
				break
			}
		}
	}
	if title == "" {
		title = titleFromFile(d.path)
	}
	result.Title = title

	var imageCounts map[string]int
	if opts.Images != ImagesOff {
		imageCounts, err = d.imageObjectCounts()
		if err != nil {
			return result, err
		}
	}

	pages := make([]pdfPage, 0, len(selected))
	for _, number := range selected {
		pd, err := d.extractPageData(number - 1)
		if err != nil {
			return result, err
		}
		lines := buildLines(pd.Glyphs, number)
		attachSuperscripts(lines)
		attachMathSymbols(lines)
		page := pdfPage{
			number: number, width: pd.Width, height: pd.Height,
			lines: lines, rects: pd.Rects, hlines: pd.HLines, vlines: pd.VLines, images: pd.Images,
		}
		hadImages := len(page.images) > 0
		if opts.Images != ImagesOff {
			page.images = filterPageImages(page.images, imageCounts, total)
		}
		// A page whose only objects are filtered-out images still has content
		// on the physical page; keep it so its marker is written. A truly
		// blank page is skipped.
		if len(lines) == 0 && !hadImages {
			continue
		}
		if len(lines) > 0 {
			result.TextPages++
		}
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		return result, fmt.Errorf("%w: %s", ErrNoTextLayer, d.displayName())
	}

	if opts.Images != ImagesOff {
		assets, err := d.loadPageImages(pages, opts)
		if err != nil {
			return result, err
		}
		result.Images = assets
	}

	furniture := repeatedFurniture(pages)
	body := bodyFontSize(pages, furniture)
	// A heading-sized label repeated across the page furniture and figure
	// labels share this shape (an imported figure's title); running headers
	// are already in furniture.
	for key := range repeatedLargeLines(pages, body) {
		furniture[key] = true
	}
	markIndexPages(pages, bookmarks)
	assignBookmarkHeadings(pages, bookmarks, title, furniture, body)
	result.Markdown = renderPDF(pages, furniture, body, title, opts)
	return result, nil
}

func (d *Document) displayName() string {
	if d.path == "" {
		return "PDF"
	}
	return filepath.Base(d.path)
}

// selectPages validates and normalises a 1-based page selection.
func selectPages(want []int, total int) ([]int, error) {
	if len(want) == 0 {
		all := make([]int, total)
		for i := range all {
			all[i] = i + 1
		}
		return all, nil
	}
	seen := make(map[int]bool, len(want))
	out := make([]int, 0, len(want))
	for _, p := range want {
		if p < 1 || p > total {
			return nil, fmt.Errorf("folio: page %d out of range [1,%d]", p, total)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out, nil
}

// pdfPage is one physical page reduced to lines and drawable objects.
type pdfPage struct {
	number int
	width  float64
	height float64
	lines  []pdfLine
	rects  []pdfRect
	hlines []pdfHLine
	vlines []pdfVLine
	images []pdfImageRef
	index  bool // navigation index / TOC page
}

// pdfRun is a contiguous glyph run with one font and size.
type pdfRun struct {
	text   string
	font   string
	size   float64
	x, w   float64
	bold   bool
	italic bool
	obj    unsafe.Pointer
	glyphs []pdfGlyph // original glyphs, for table cell boundary splitting
}

// pdfLine is one visual line: runs sorted left to right.
type pdfLine struct {
	page    int
	y       float64
	size    float64
	runs    []pdfRun
	heading int // bookmark-derived Markdown level, 0 when none
}

func (l pdfLine) text() string {
	return collapseDots(runsText(l.runs))
}

// runsText joins runs, inserting a space where the layout left a word-sized gap
// but no space glyph. A run with zero measured width (an index glyph) has no
// usable gap: an explicit space glyph is the only word separator there.
func runsText(runs []pdfRun) string {
	var b strings.Builder
	for i, r := range runs {
		if i > 0 {
			prev := runs[i-1]
			gap := r.x - (prev.x + prev.w)
			if prev.w > 0 && gap > wordGap &&
				!strings.HasSuffix(b.String(), " ") && !strings.HasPrefix(r.text, " ") {
				b.WriteString(" ")
			}
		}
		b.WriteString(r.text)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// coalesceRuns joins adjacent runs of the same emphasis and size. A font
// change inside a bold word ("E" + "nterpriseOne") would otherwise wrap each
// fragment in its own markers.
func coalesceRuns(runs []pdfRun) []pdfRun {
	out := make([]pdfRun, 0, len(runs))
	for _, r := range runs {
		if n := len(out); n > 0 {
			last := &out[n-1]
			// A zero-width run (an index glyph the reader positions but does
			// not measure) has no usable gap; same-style fragments still belong
			// to the same word.
			gapOK := r.x-(last.x+last.w) <= mergeGap(last.size) || last.w == 0
			if last.bold == r.bold && last.italic == r.italic &&
				math.Abs(last.size-r.size) < 0.6 && gapOK {
				last.text += r.text
				last.glyphs = append(last.glyphs, r.glyphs...)
				last.w = r.x + r.w - last.x
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

// mergeGap is the largest X gap that still belongs inside one word. PDFium
// reports a glyph's ink box, not its advance width, so letter-spaced display
// faces (chapter headings) leave a gap proportional to the point size. Scaling
// the tolerance by size keeps those letters in one run while a real word space
// (typically 0.25em) still separates runs.
func mergeGap(size float64) float64 {
	return math.Max(1.0, size*0.18)
}

// dotLeader matches a table-of-contents leader: four or more dots, with the
// optional spaces a justifier inserts between them.
var dotLeader = regexp.MustCompile(`(?:\.\s*){4,}`)

// collapseDots renders a dot leader as " ... " so the page number after it
// stays one token and the line stays readable.
func collapseDots(s string) string {
	s = dotLeader.ReplaceAllString(s, " ... ")
	return strings.Join(strings.Fields(s), " ")
}

// markdown renders the line with inline emphasis for bold and italic runs.
// Emphasis is applied only at body size: a heading is already a heading, and
// wrapping a 20pt chapter title in asterisks is noise. Consecutive runs with
// the same emphasis share one marker pair ("**a b**", not "**a** **b**").
func (l pdfLine) markdown(body float64) string {
	// Wrap math before coalescing: coalescing can merge a math run and the
	// prose run that follows it into one run, losing the font boundary.
	runs := wrapMathRuns(l.runs, l.size)
	runs = coalesceRuns(runs)
	type seg struct {
		marker string
		text   string
	}
	var segs []seg
	for i, r := range runs {
		text := r.text
		if text == "" {
			continue
		}
		if i > 0 {
			prev := runs[i-1]
			gap := r.x - (prev.x + prev.w)
			if prev.w > 0 && gap > wordGap && !strings.HasPrefix(text, " ") {
				if n := len(segs); n > 0 && !strings.HasSuffix(segs[n-1].text, " ") {
					segs[n-1].text += " "
				}
			}
		}
		marker := ""
		if r.size <= body*1.2 && (r.bold || r.italic) && strings.TrimSpace(text) != "" {
			switch {
			case r.bold && r.italic:
				marker = "***"
			case r.bold:
				marker = "**"
			default:
				marker = "*"
			}
		}
		if n := len(segs); n > 0 {
			last := &segs[n-1]
			blank := strings.TrimSpace(text) == ""
			switch {
			case last.marker == marker, blank:
				last.text += text
				continue
			case strings.TrimSpace(last.text) == "":
				// A leading space segment takes the style of what follows.
				last.marker = marker
				last.text += text
				continue
			}
		}
		segs = append(segs, seg{marker: marker, text: text})
	}
	var b strings.Builder
	for _, sg := range segs {
		inner := strings.Join(strings.Fields(sg.text), " ")
		if inner == "" {
			b.WriteString(" ")
			continue
		}
		lead := sg.text[:len(sg.text)-len(strings.TrimLeft(sg.text, " \t"))]
		trail := sg.text[len(strings.TrimRight(sg.text, " \t")):]
		if lead != "" {
			b.WriteString(" ")
		}
		b.WriteString(sg.marker + inner + sg.marker)
		if trail != "" {
			b.WriteString(" ")
		}
	}
	return collapseDots(strings.Join(strings.Fields(b.String()), " "))
}

// buildLines groups glyphs into lines by baseline and sorts each line by X.
// A half-point bucket is finer than the leading of these guides and coarser
// than the jitter of one run.
func buildLines(glyphs []pdfGlyph, page int) []pdfLine {
	// Group glyphs into baselines while preserving the PDF content order.
	// PDFium's character stream can interleave overlapping header columns, so
	// a glyph is appended to the run for its text object, not merely the last
	// run seen. Runs are sorted by X after each line is built.
	smoothAdvances(glyphs)

	var lines []pdfLine
	for _, g := range glyphs {
		if g.text == "" || g.rotated {
			continue
		}
		best, bestDist := -1, 1.2
		for i := range lines {
			if d := math.Abs(lines[i].y - g.y); d <= bestDist {
				best, bestDist = i, d
			}
		}
		if best < 0 {
			size := g.size
			if isBulletText(g.text) {
				// A bullet glyph can be larger than the text it marks. It must
				// not promote the line into a heading tier.
				size = 0
			}
			lines = append(lines, pdfLine{
				page: page, y: g.y, size: size,
				runs: []pdfRun{{text: g.text, font: g.font, size: g.size, x: g.x, w: g.w, bold: g.bold, italic: g.italic, obj: g.obj, glyphs: []pdfGlyph{g}}},
			})
			continue
		}
		line := &lines[best]
		appendGlyph(line, g)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].y > lines[j].y })
	for i := range lines {
		sort.SliceStable(lines[i].runs, func(a, b int) bool { return lines[i].runs[a].x < lines[i].runs[b].x })
	}
	return lines
}

// appendGlyph adds a glyph to the nearest compatible run on a line. Matching by
// text object keeps two overlapping column strings from being spliced into one
// word even when their X ranges overlap.
func appendGlyph(line *pdfLine, g pdfGlyph) {
	best, bestDist := -1, math.MaxFloat64
	for i := range line.runs {
		r := &line.runs[i]
		if r.font != g.font || math.Abs(r.size-g.size) >= 0.01 {
			continue
		}
		if g.obj != nil && r.obj != nil && g.obj != r.obj {
			continue
		}
		if g.x < r.x-1 {
			continue
		}
		gap := g.x - (r.x + r.w)
		limit := mergeGap(g.size)
		if g.obj != nil && r.obj == g.obj {
			limit = math.Max(limit, g.size*0.35)
		}
		if strings.TrimSpace(g.text) == "" {
			// A space is a separator, never a run of its own. PDFium places
			// a generated space at the end of the gap it stands for, a full
			// word space from the text on its left.
			limit = math.Max(limit, g.size*1.5)
		}
		if gap > limit {
			continue
		}
		if d := math.Abs(gap); d < bestDist {
			best, bestDist = i, d
		}
	}
	if best < 0 {
		line.runs = append(line.runs, pdfRun{
			text: g.text, font: g.font, size: g.size, x: g.x, w: g.w,
			bold: g.bold, italic: g.italic, obj: g.obj, glyphs: []pdfGlyph{g},
		})
	} else {
		r := &line.runs[best]
		r.text += g.text
		r.glyphs = append(r.glyphs, g)
		if g.x+g.w > r.x+r.w {
			r.w = g.x + g.w - r.x
		}
	}
	if !isBulletText(g.text) && g.size > line.size {
		line.size = g.size
	}
}

// attachSuperscripts merges small runs that sit just above or below a line
// (superscripts, subscripts, footnote markers) back into that line. A raised
// bullet glyph stays behind as the marker for the next line; only the small
// non-bullet runs move.
func attachSuperscripts(lines []pdfLine) {
	// A superscript is raised above the line it belongs to, and may itself be
	// stacked (R^{d_model×d_k} has two tiers). Repeat until no tier moves.
	for pass := 0; pass < 3; pass++ {
		changed := false
		// Raised line: merge forward into the next full-size line.
		for i := 0; i+1 < len(lines); i++ {
			small := &lines[i]
			if small.size <= 0 || len(small.runs) == 0 {
				continue
			}
			j := i + 1
			for j < len(lines) && (lines[j].size <= 0 || len(lines[j].runs) == 0) {
				j++
			}
			if j >= len(lines) {
				break
			}
			base := &lines[j]
			if !raisedOver(base, small) {
				continue
			}
			base.runs = append(base.runs, small.runs...)
			sort.SliceStable(base.runs, func(a, b int) bool { return base.runs[a].x < base.runs[b].x })
			base.size = lineSize(base.runs)
			small.runs = nil
			small.size = 0
			changed = true
		}
		// Lowered line: a small run just below a line is a subscript of it.
		for i := 0; i < len(lines); i++ {
			cur := &lines[i]
			if cur.size <= 0 || len(cur.runs) == 0 {
				continue
			}
			j := i - 1
			for j >= 0 && (lines[j].size <= 0 || len(lines[j].runs) == 0) {
				j--
			}
			if j < 0 {
				continue
			}
			prev := &lines[j]
			if math.Abs(prev.y-cur.y) > math.Max(1.5, prev.size*0.35) {
				continue
			}
			var small, remain []pdfRun
			hasLargeText := false
			for _, r := range cur.runs {
				if isBulletText(r.text) {
					remain = append(remain, r)
					continue
				}
				if r.size <= prev.size*0.85 {
					small = append(small, r)
				} else {
					remain = append(remain, r)
					hasLargeText = true
				}
			}
			if len(small) == 0 || hasLargeText || !runsNear(prev, small) {
				continue
			}
			if runsTextLen(small) > 12 {
				// A whole heading line set slightly below a larger one is
				// not a subscript.
				continue
			}
			prev.runs = append(prev.runs, small...)
			sort.SliceStable(prev.runs, func(a, b int) bool { return prev.runs[a].x < prev.runs[b].x })
			cur.runs = remain
			cur.size = lineSize(cur.runs)
			changed = true
		}
		if !changed {
			break
		}
	}
}

// runsTextLen counts the non-space characters in a set of runs.
func runsTextLen(runs []pdfRun) int {
	n := 0
	for _, r := range runs {
		n += len([]rune(strings.Join(strings.Fields(r.text), "")))
	}
	return n
}

// raisedOver reports whether a small line sits just above base and belongs to
// it: superscript-sized, close to its baseline, and horizontally within the
// base's span.
func raisedOver(base, small *pdfLine) bool {
	if small.size <= 0 || base.size <= 0 || small.size > base.size*0.85 {
		return false
	}
	if math.Abs(small.y-base.y) > math.Max(1.5, base.size*0.5) {
		return false
	}
	return runsNearTol(base, small.runs, base.size*2)
}

// runsNearTol is runsNear with an extra margin: a superscript tier
// (R^{d_model×d_k}) extends past the base glyph it annotates.
func runsNearTol(line *pdfLine, runs []pdfRun, extra float64) bool {
	if len(line.runs) == 0 {
		return false
	}
	minX, maxX := math.MaxFloat64, -math.MaxFloat64
	for _, r := range line.runs {
		if r.x < minX {
			minX = r.x
		}
		if r.x+r.w > maxX {
			maxX = r.x + r.w
		}
	}
	margin := math.Max(6, line.size*2.5) + extra
	for _, r := range runs {
		c := r.x + r.w/2
		if c < minX-margin || c > maxX+margin {
			return false
		}
	}
	return true
}

func lineSize(runs []pdfRun) float64 {
	size := 0.0
	for _, r := range runs {
		if !isBulletText(r.text) && r.size > size {
			size = r.size
		}
	}
	return size
}

// runsNear reports whether the small runs fall within the horizontal span of
// the line they would join.
func runsNear(line *pdfLine, runs []pdfRun) bool {
	if len(line.runs) == 0 {
		return false
	}
	minX, maxX := math.MaxFloat64, -math.MaxFloat64
	for _, r := range line.runs {
		if r.x < minX {
			minX = r.x
		}
		if r.x+r.w > maxX {
			maxX = r.x + r.w
		}
	}
	margin := math.Max(6, line.size*2.5)
	for _, r := range runs {
		c := r.x + r.w/2
		if c < minX-margin || c > maxX+margin {
			return false
		}
	}
	return true
}

// smoothAdvances replaces each glyph's ink-box width with the distance to the
// next glyph on the same baseline, on lines that carry explicit space glyphs.
// Without a space glyph there is no way to tell an advance from a word gap, so
// those lines keep the box widths and the gap heuristic in runsText.
func smoothAdvances(glyphs []pdfGlyph) {
	// Advance widths come from the X-nearest glyph on the same baseline, so
	// this view is sorted differently from the content-order line builder.
	order := make([]int, 0, len(glyphs))
	for i := range glyphs {
		if glyphs[i].rotated || glyphs[i].text == "" {
			continue
		}
		order = append(order, i)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := glyphs[order[i]], glyphs[order[j]]
		if a.y != b.y {
			return a.y > b.y
		}
		return a.x < b.x
	})
	for i := 0; i < len(order); {
		j := i + 1
		for j < len(order) && math.Abs(glyphs[order[j]].y-glyphs[order[i]].y) <= 1.2 {
			j++
		}
		hasSpace := false
		for _, idx := range order[i:j] {
			if strings.TrimSpace(glyphs[idx].text) == "" {
				hasSpace = true
				break
			}
		}
		if hasSpace {
			for k := i; k+1 < j; k++ {
				a, b := glyphs[order[k]], glyphs[order[k+1]]
				advance := b.x - a.x
				size := math.Max(a.size, b.size)
				// A ligature ("fi", "ffi") arrives as one glyph per letter,
				// all at the same origin with the box of one letter; the
				// space to the next glyph is the rest of the ligature.
				if k > i && glyphs[order[k-1]].x == a.x && glyphs[order[k-1]].w == a.w &&
					strings.TrimSpace(a.text) != "" && strings.TrimSpace(b.text) != "" &&
					advance > 0 && advance <= size*1.2 {
					glyphs[order[k]].w = advance
					glyphs[order[k-1]].w = advance
					continue
				}
				// An advance is the ink box plus the natural side bearing and
				// (for letter-spaced/fixed-pitch text) a small constant. A word
				// or column gap adds much more than that, so keep the box width
				// there and let runsText/columns see the gap. A glyph that
				// starts before the previous ink box ends belongs to another
				// overlapping column: do not overwrite the width either.
				if b.x < a.x+a.w-1.5 {
					continue
				}
				if advance > 0 && advance <= size*1.5 &&
					advance-a.w <= math.Max(mergeGap(size), size*0.35) {
					glyphs[order[k]].w = advance
				}
			}
		}
		i = j
	}
}

// repeatedFurniture finds the running header and footer lines: they sit in the
// top or bottom band, are no larger than body text, and repeat. A bare page
// number is furniture even when it appears once.
func repeatedFurniture(pages []pdfPage) map[string]bool {
	counts := map[string]int{}
	for _, pg := range pages {
		seen := map[string]bool{}
		for _, line := range pg.lines {
			if !inBand(line, pg.height) {
				continue
			}
			key := furnitureKey(line.text())
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			counts[key]++
		}
	}
	// A chapter-specific header repeats once per page of that chapter, and a
	// two-page preface repeats twice. Two occurrences in the top/bottom band
	// are enough; body text never reaches the band.
	threshold := 2
	if len(pages)/20 > threshold {
		threshold = len(pages) / 20
	}
	out := map[string]bool{}
	for key, n := range counts {
		if n >= threshold {
			out[key] = true
		}
	}
	return out
}

// repeatedLargeLines finds heading-sized text that repeats through the body:
// a figure label imported with a landscape drawing, a section label repeated
// on every page of a leaflet. Running headers are handled by
// repeatedFurniture; this catches repeated labels that never reach the band.
// A fixed-position repeated line (a document header set high on every page) is
// left alone; only labels that move between pages are figure furniture.
func repeatedLargeLines(pages []pdfPage, body float64) map[string]bool {
	if body <= 0 {
		return nil
	}
	type spot struct {
		min, max float64
		n        int
	}
	spots := map[string]*spot{}
	for _, pg := range pages {
		for _, line := range pg.lines {
			if line.size < body*1.2 {
				continue
			}
			key := furnitureKey(line.text())
			if key == "" {
				continue
			}
			s := spots[key]
			if s == nil {
				s = &spot{min: line.y, max: line.y}
				spots[key] = s
			}
			s.min = math.Min(s.min, line.y)
			s.max = math.Max(s.max, line.y)
			s.n++
		}
	}
	out := map[string]bool{}
	for key, s := range spots {
		if s.n >= 3 && s.max-s.min > body {
			out[key] = true
		}
	}
	return out
}

func inBand(line pdfLine, height float64) bool {
	// Header/footer bands scale with the page so A4, letter and larger formats
	// behave alike; the floors keep tiny pages from losing their only content.
	topBand := math.Max(36, height*0.09)
	bottomBand := math.Max(36, height*0.075)
	return line.y > height-topBand || line.y < bottomBand
}

// furnitureKey normalises a line so a header with a changing page or chapter
// number still matches: digits become '#'.
func furnitureKey(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.Join(strings.Fields(text), " ")) {
		if r >= '0' && r <= '9' {
			b.WriteByte('#')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// isPageNumber reports a bare arabic or roman page number.
func isPageNumber(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 8 {
		return false
	}
	if _, err := strconv.Atoi(text); err == nil {
		return true
	}
	for _, r := range strings.ToLower(text) {
		if !strings.ContainsRune("ivxlcdm", r) {
			return false
		}
	}
	return true
}

// isHeaderText recognises the running header even when it appears on one page
// only (an appendix divider): the guide title, a chapter or appendix label, or
// a header-sized line in the band.
func isHeaderText(text, title string, body, size float64) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if title != "" && strings.Contains(lower, strings.ToLower(title)) {
		return true
	}
	// "Chapter 3" / "Appendix A" is a running label; an appendix title on a
	// divider page is content and is longer.
	if len(lower) < 30 && headerLabel.MatchString(lower) {
		return true
	}
	return size <= body*0.85
}

var headerLabel = regexp.MustCompile(`^(chapter|appendix)\s+[0-9a-z]`)

// bodyFontSize is the character-weighted mode of the non-furniture text: the
// size most of the page is written in.
func bodyFontSize(pages []pdfPage, furniture map[string]bool) float64 {
	weight := map[float64]int{}
	for _, pg := range pages {
		for _, line := range pg.lines {
			if line.size <= 0 || furniture[furnitureKey(line.text())] {
				continue
			}
			size := roundHalf(line.size)
			for _, r := range line.runs {
				weight[size] += len(r.text)
			}
		}
	}
	best, bestWeight := 10.0, -1
	for size, w := range weight {
		if w > bestWeight || (w == bestWeight && size < best) {
			best, bestWeight = size, w
		}
	}
	return best
}

func roundHalf(v float64) float64 { return math.Round(v*2) / 2 }

// headingLevels maps a font size to a markdown heading level. Only sizes that
// appear on at least two lines are promoted: a lone oversized letter is a drop
// cap, not a heading.
func headingLevels(pages []pdfPage, furniture map[string]bool, body float64) map[float64]int {
	count := map[float64]int{}
	for _, pg := range pages {
		for _, line := range pg.lines {
			if line.size <= 0 || furniture[furnitureKey(line.text())] {
				continue
			}
			size := roundHalf(line.size)
			if size >= body*1.15 {
				count[size]++
			}
		}
	}
	var sizes []float64
	for size, n := range count {
		// Two occurrences make a tier; a single very large line is a chapter
		// title. Anything between body size and 1.3x is emphasis, not a heading.
		if n >= 2 || size >= body*1.3 {
			sizes = append(sizes, size)
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(sizes)))
	levels := map[float64]int{}
	for i, size := range sizes {
		level := i + 1
		if level > 6 {
			level = 6
		}
		levels[size] = level
	}
	return levels
}

// renderPDF converts the pages to markdown: page markers, headings, lists,
// paragraphs, tables and images.
func renderPDF(pages []pdfPage, furniture map[string]bool, body float64, title string, opts MarkdownOptions) string {
	levels := headingLevels(pages, furniture, body)
	var out strings.Builder
	lastPage := 0

	for _, pg := range pages {
		lines := make([]pdfLine, 0, len(pg.lines))
		var dropped []pdfLine
		inHeader := false
		headerY := 0.0
		for _, line := range pg.lines {
			key := furnitureKey(line.text())
			if furniture[key] && (inBand(line, pg.height) || line.size >= body*1.2) {
				dropped = append(dropped, line)
				continue
			}
			if inBand(line, pg.height) {
				if isPageNumber(line.text()) || isHeaderText(line.text(), title, body, line.size) {
					dropped = append(dropped, line)
					inHeader = true
					headerY = line.y
					continue
				}
				// The running header wraps onto a second line ("... Organizational"
				// / "Structures"). Once a header line is dropped, its immediate
				// continuation goes with it; the gap guard keeps a table or index
				// row that also sits high on the page.
				if inHeader && line.size <= body*1.1 && headerY-line.y <= body*1.5 {
					dropped = append(dropped, line)
					continue
				}
			}
			inHeader = false
			lines = append(lines, line)
		}
		if !opts.NoPageMarkers && pg.number != lastPage {
			out.WriteString(fmt.Sprintf("<!-- Page %d -->\n\n", pg.number))
			lastPage = pg.number
		}
		if len(lines) == 0 && len(pg.images) == 0 {
			continue
		}
		// A divider page (an appendix or part opener) carries its title in the
		// running-header block; when almost nothing else is on the page, that
		// title is the content.
		if pageTextLen(lines) < 120 {
			if divider := dividerTitle(dropped); divider != "" {
				out.WriteString("## " + divider + "\n\n")
			}
		}

		images := append([]pdfImageRef(nil), pg.images...)
		sort.SliceStable(images, func(i, j int) bool { return images[i].Rect.Top > images[j].Rect.Top })

		if pg.index {
			if left, right, ok := splitIndexLines(lines, pg.width); ok {
				renderLineBlock(&out, left, nil, nil, nil, levels, body, opts, pg.number, false, true)
				renderLineBlock(&out, right, nil, nil, nil, levels, body, opts, pg.number, false, true)
				continue
			}
		}
		tables := buildPageTables(&pg, lines, body)
		barriers := boxRules(&pg, lines)
		if len(tables) == 0 {
			if groups, ok := readingColumns(lines, pg.width); ok {
				// Two-column running text: read each column top to bottom,
				// section by section, instead of across the gutter.
				for gi, group := range groups {
					var imgs []pdfImageRef
					if gi == len(groups)-1 {
						imgs = images
					}
					renderLineBlock(&out, group, nil, barriers, imgs, levels, body, opts, pg.number, true, false)
				}
				continue
			}
		}
		renderLineBlock(&out, lines, tables, barriers, images, levels, body, opts, pg.number, true, false)
	}
	return strings.TrimSpace(out.String()) + "\n"
}

// renderLineBlock renders one sequence of lines with its tables and images.
// Index pages call it twice (left column, then right column), resetting the
// paragraph/list state between the two.
func renderLineBlock(out *strings.Builder, lines []pdfLine, tables []*builtTable, barriers []pdfHLine, images []pdfImageRef, levels map[float64]int, body float64, opts MarkdownOptions, pageNumber int, fallbackTables, indexMode bool) {
	var para []string
	var list []string
	lastY := 0.0
	var lastLine pdfLine
	// seenHeading suppresses a size-tier "heading" that precedes the first
	// real heading of page 1: front matter in a heading-sized face.
	seenHeading := pageNumber > 1

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out.WriteString(joinParagraph(para))
		out.WriteString("\n\n")
		para = nil
	}
	flushList := func() {
		if len(list) == 0 {
			return
		}
		out.WriteString(strings.Join(list, "\n"))
		out.WriteString("\n\n")
		list = nil
	}
	flush := func() {
		flushPara()
		flushList()
	}

	// Runs inside a table belong to its cells. A line left with no runs is
	// consumed; a line with runs beside the table keeps them as text.
	lines, consumed := withoutTableRuns(lines, tables)
	emitted := make([]bool, len(tables))
	emitTablesAbove := func(y float64) {
		for ti, t := range tables {
			if !emitted[ti] && t.Top+1 >= y {
				flush()
				out.WriteString(t.markdown(opts.Tables))
				out.WriteString("\n\n")
				emitted[ti] = true
			}
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		emitTablesAbove(lineMid(line))
		if consumed[i] {
			continue
		}

		for len(images) > 0 && images[0].Rect.Top >= line.y {
			flush()
			if md := imageMarkdown(images[0], pageNumber, opts); md != "" {
				out.WriteString(md)
				out.WriteString("\n\n")
			}
			images = images[1:]
		}

		if fallbackTables {
			// The text detector never reaches into a ruled table.
			limit := i
			for limit < len(lines) && !consumed[limit] {
				limit++
			}
			if md, used, ok := tableAt(lines[:limit], i, body, opts.Tables, barriers); ok {
				flush()
				out.WriteString(md)
				out.WriteString("\n\n")
				i += used - 1
				continue
			}
		}
		if indexMode {
			text := line.text()
			if strings.EqualFold(text, "index") {
				flush()
				out.WriteString("# Index\n\n")
				continue
			}
			if isIndexLetterHeading(text) {
				flush()
				out.WriteString("## " + text + "\n\n")
				continue
			}
			if item, ok := listItem(text); ok {
				flushPara()
				flushList()
				out.WriteString(item + "\n\n")
				continue
			}
			flush()
			if text != "" {
				out.WriteString(text + "\n\n")
			}
			continue
		}
		// A line set mostly in a TeX math face is a formula, not a paragraph.
		if md, ok := displayMath(line, body); ok {
			flush()
			out.WriteString(md)
			out.WriteString("\n\n")
			lastY = 0
			continue
		}
		// A bullet glyph is sometimes its own run at a larger size on a
		// slightly higher baseline. It is a marker for the next line, not
		// a heading.
		if isBulletOnly(line.text()) && i+1 < len(lines) && !consumed[i+1] {
			next := lines[i+1]
			if math.Abs(line.y-next.y) <= body*2.0 {
				flushPara()
				list = append(list, "- "+next.text())
				i++
				continue
			}
		}
		text := line.markdown(body)
		if text == "" {
			continue
		}
		level := line.heading
		fromSize := false
		if level == 0 {
			level = levels[roundHalf(line.size)]
			fromSize = level > 0
		}
		// Front matter set above the document title (a licence or attribution
		// notice) shares the section-heading font size but is not a heading.
		if fromSize && !seenHeading && level > 1 {
			level = 0
		}
		if level == 0 {
			level = numberedHeadingLevel(line, body)
		}
		if level > 0 {
			flush()
			seenHeading = true
			text = line.text()
			for i+1 < len(lines) && !consumed[i+1] && lines[i+1].text() != "" {
				next := lines[i+1]
				if next.heading > 0 {
					break
				}
				nlevel := levels[roundHalf(next.size)]
				sameLevel := nlevel == level || (line.heading > 0 && math.Abs(next.size-line.size) < 0.6)
				if !sameLevel || math.Abs(line.y-next.y) > body*1.8 {
					break
				}
				text += " " + next.text()
				i++
			}
			out.WriteString(strings.Repeat("#", level) + " " + text + "\n\n")
			continue
		}
		if item, ok := listItem(line.text()); ok {
			flushPara()
			list = append(list, item)
			itemX := 0.0
			if len(line.runs) > 0 {
				itemX = line.runs[0].x
			}
			for i+1 < len(lines) && !consumed[i+1] && lines[i+1].text() != "" {
				next := lines[i+1]
				if next.heading > 0 {
					break
				}
				if _, isHeading := levels[roundHalf(next.size)]; isHeading {
					break
				}
				if _, isItem := listItem(next.text()); isItem {
					break
				}
				// A continuation line is indented to the item's text. A line
				// at the left margin is the next paragraph, not the rest of
				// the bullet.
				if len(next.runs) > 0 && next.runs[0].x < itemX-2 {
					break
				}
				if math.Abs(line.y-next.y) > body*2.4 {
					break
				}
				list[len(list)-1] += " " + next.text()
				line = next
				i++
			}
			continue
		}
		flushList()
		// A large vertical gap is a paragraph break even without a blank
		// line in the PDF.
		if lastY > 0 && (math.Abs(lastY-line.y) > body*1.8 ||
			barrierBetween(barriers, lastLine, line, lineLeft(line), lineRight(line))) {
			flushPara()
		}
		para = append(para, text)
		lastY = line.y
		lastLine = line
	}
	flush()
	emitTablesAbove(-math.MaxFloat64)
	for len(images) > 0 {
		if md := imageMarkdown(images[0], pageNumber, opts); md != "" {
			out.WriteString(md)
			out.WriteString("\n\n")
		}
		images = images[1:]
	}
}

func lineLeft(l pdfLine) float64 {
	if len(l.runs) == 0 {
		return 0
	}
	return l.runs[0].x
}

func lineRight(l pdfLine) float64 {
	right := 0.0
	for _, r := range l.runs {
		right = math.Max(right, r.x+r.w)
	}
	return right
}

// withoutTableRuns removes the runs that lie inside a table from each line.
// consumed[i] reports a line that had runs and lost all of them.
func withoutTableRuns(lines []pdfLine, tables []*builtTable) ([]pdfLine, []bool) {
	consumed := make([]bool, len(lines))
	if len(tables) == 0 {
		return lines, consumed
	}
	out := make([]pdfLine, len(lines))
	for i, line := range lines {
		mid := lineMid(line)
		var keep []pdfRun
		for _, r := range line.runs {
			inside := false
			for _, t := range tables {
				if t.contains(runMid(r), mid) {
					inside = true
					break
				}
			}
			if !inside {
				keep = append(keep, r)
			}
		}
		out[i] = line
		if len(keep) != len(line.runs) {
			out[i].runs = keep
			consumed[i] = len(keep) == 0 || strings.TrimSpace(runsText(keep)) == ""
		}
	}
	return out, consumed
}

// numberedHeading matches "1 TITLE", "2.1 Title", "3. Title".
var numberedHeading = regexp.MustCompile(`^(\d+(?:\.\d+)*)\.?\s+\S`)

// numberedHeadingLevel recognises a body-size heading that the font size does
// not tier: a short, entirely bold line that starts with a section number.
// Its level follows the numbering depth ("1" -> ##, "2.1" -> ###).
func numberedHeadingLevel(line pdfLine, body float64) int {
	text := line.text()
	if len([]rune(text)) > 80 || line.size < body*0.9 {
		return 0
	}
	if _, isItem := listItem(text); isItem {
		return 0 // "1. Item" is a numbered list entry
	}
	m := numberedHeading.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	letters := false
	for _, r := range line.runs {
		t := strings.TrimSpace(r.text)
		if t == "" {
			continue
		}
		if !r.bold {
			return 0
		}
		for _, c := range t {
			if unicode.IsLetter(c) {
				letters = true
			}
		}
	}
	if !letters || strings.HasSuffix(text, ".") && len([]rune(text)) > 60 {
		return 0
	}
	level := strings.Count(m[1], ".") + 2
	if level > 6 {
		level = 6
	}
	return level
}

// splitIndexLines splits a two-column index/TOC page at its persistent gutter.
func splitIndexLines(lines []pdfLine, pageWidth float64) (left, right []pdfLine, ok bool) {
	if pageWidth <= 0 || len(lines) < 3 {
		return nil, nil, false
	}
	// Scan the middle of the page for an X band that no run crosses. This is
	// more reliable than looking for the largest gap: index entries have very
	// different lengths and a single wide left entry can move a gap midpoint
	// away from the real gutter.
	bestSplit := 0.0
	bestScore := math.MaxFloat64
	minSide := len(lines) / 4
	if minSide < 2 {
		minSide = 2
	}
	for x := pageWidth * 0.25; x <= pageWidth*0.8; x += 2 {
		crossed, leftCount, rightCount := 0, 0, 0
		for _, line := range lines {
			hasLeft, hasRight, crosses := false, false, false
			for _, run := range line.runs {
				if run.x < x && run.x+run.w > x {
					crosses = true
				}
				if run.x+run.w <= x {
					hasLeft = true
				}
				if run.x >= x {
					hasRight = true
				}
			}
			if crosses {
				crossed++
			}
			if hasLeft {
				leftCount++
			}
			if hasRight {
				rightCount++
			}
		}
		if leftCount < minSide || rightCount < minSide {
			continue
		}
		score := float64(crossed)*1000 + math.Abs(x-pageWidth/2)
		if score < bestScore {
			bestScore = score
			bestSplit = x
		}
	}
	if bestSplit == 0 {
		return nil, nil, false
	}
	return splitLinesAt(lines, bestSplit)
}

// readingColumns splits a page of two-column running text at its gutter. It
// returns the line groups in reading order: for each section between
// full-width lines (titles, figures' captions) the left column, then the
// right column; a full-width line is its own group. Only prose qualifies:
// both columns must hold long, multi-word lines, so a two-column table or a
// form is never read column by column.
func readingColumns(lines []pdfLine, pageWidth float64) ([][]pdfLine, bool) {
	if pageWidth <= 0 || len(lines) < 10 {
		return nil, false
	}
	bestX, bestCross := 0.0, math.MaxInt
	for x := pageWidth * 0.3; x <= pageWidth*0.7; x += 1 {
		cross, left, right := 0, 0, 0
		for _, line := range lines {
			hasL, hasR, crosses := false, false, false
			for _, r := range line.runs {
				if strings.TrimSpace(r.text) == "" {
					continue
				}
				switch {
				case r.x < x-4 && r.x+r.w > x+4:
					crosses = true
				case r.x+r.w <= x+4:
					hasL = true
				default:
					hasR = true
				}
			}
			if crosses {
				cross++
			}
			if hasL && !crosses {
				left++
			}
			if hasR && !crosses {
				right++
			}
		}
		if left < len(lines)/4 || right < len(lines)/4 {
			continue
		}
		if cross < bestCross || (cross == bestCross && math.Abs(x-pageWidth/2) < math.Abs(bestX-pageWidth/2)) {
			bestX, bestCross = x, cross
		}
	}
	if bestX == 0 || float64(bestCross) > float64(len(lines))*0.15 {
		return nil, false
	}
	crossing := func(line pdfLine) bool {
		for _, r := range line.runs {
			if strings.TrimSpace(r.text) != "" && r.x < bestX-4 && r.x+r.w > bestX+4 {
				return true
			}
		}
		return false
	}
	var leftText, rightText []string
	for _, line := range lines {
		if crossing(line) {
			continue
		}
		var lt, rt []pdfRun
		for _, run := range line.runs {
			if run.x+run.w/2 < bestX {
				lt = append(lt, run)
			} else {
				rt = append(rt, run)
			}
		}
		if t := runsText(lt); t != "" {
			leftText = append(leftText, t)
		}
		if t := runsText(rt); t != "" {
			rightText = append(rightText, t)
		}
	}
	if !proseSide(leftText) || !proseSide(rightText) {
		return nil, false
	}
	var groups [][]pdfLine
	var seg []pdfLine
	flushSeg := func() {
		if len(seg) == 0 {
			return
		}
		var left, right []pdfLine
		for _, line := range seg {
			var lr, rr []pdfRun
			for _, run := range line.runs {
				if run.x+run.w/2 < bestX {
					lr = append(lr, run)
				} else {
					rr = append(rr, run)
				}
			}
			if len(lr) > 0 {
				ll := line
				ll.runs = lr
				left = append(left, ll)
			}
			if len(rr) > 0 {
				rl := line
				rl.runs = rr
				right = append(right, rl)
			}
		}
		if len(left) > 0 {
			groups = append(groups, left)
		}
		if len(right) > 0 {
			groups = append(groups, right)
		}
		seg = nil
	}
	for _, line := range lines {
		if crossing(line) {
			flushSeg()
			groups = append(groups, []pdfLine{line})
			continue
		}
		seg = append(seg, line)
	}
	flushSeg()
	return groups, true
}

// proseSide reports a column of running text: most lines are long and
// multi-word.
func proseSide(texts []string) bool {
	if len(texts) < 5 {
		return false
	}
	long := 0
	for _, t := range texts {
		if len([]rune(t)) >= 30 && len(strings.Fields(t)) >= 5 {
			long++
		}
	}
	return float64(long) >= float64(len(texts))*0.6
}

func isIndexLetterHeading(text string) bool {
	text = strings.TrimSpace(text)
	if len([]rune(text)) != 1 {
		return false
	}
	r := []rune(text)[0]
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

func splitLinesAt(lines []pdfLine, split float64) (left, right []pdfLine, ok bool) {
	for _, line := range lines {
		var lr, rr []pdfRun
		for _, run := range line.runs {
			if run.x+run.w/2 < split {
				lr = append(lr, run)
			} else {
				rr = append(rr, run)
			}
		}
		if len(lr) > 0 {
			ll := line
			ll.runs = lr
			left = append(left, ll)
		}
		if len(rr) > 0 {
			rl := line
			rl.runs = rr
			right = append(right, rl)
		}
	}
	if len(left) == 0 || len(right) == 0 {
		return nil, nil, false
	}
	return left, right, true
}

// pageTextLen is the character count of the page's content, used to recognise
// a divider page.
func pageTextLen(lines []pdfLine) int {
	n := 0
	for _, line := range lines {
		n += len(line.text())
	}
	return n
}

// dividerTitle recovers the appendix/part title from a divider page's dropped
// header block. The running header repeats the guide title and the chapter
// label; the title starts at the last "Appendix X" or "Chapter X".
func dividerTitle(dropped []pdfLine) string {
	var parts []string
	for _, line := range dropped {
		text := line.text()
		if text == "" || isPageNumber(text) {
			continue
		}
		parts = append(parts, text)
	}
	joined := strings.Join(parts, " ")
	lower := strings.ToLower(joined)
	at := -1
	if i := strings.LastIndex(lower, "appendix "); i >= 0 {
		at = i
	} else if i := strings.LastIndex(lower, "chapter "); i >= 0 {
		at = i
	}
	if at < 0 {
		return ""
	}
	return strings.TrimSpace(joined[at:])
}

// joinParagraph rejoins wrapped lines. A hyphen at a line end before a
// lowercase continuation is a hyphenated compound ("pop-" / "up"), not a dash:
// keep the hyphen and join without a space.
func joinParagraph(lines []string) string {
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			prev := b.String()
			// "**end of line one**" + "**start of line two**" is one
			// emphasised span: drop the closing and reopening markers.
			if m := sharedMarker(prev, line); m != "" {
				b.Reset()
				b.WriteString(strings.TrimSuffix(prev, m))
				line = strings.TrimPrefix(line, m)
				prev = b.String()
			}
			if !(strings.HasSuffix(prev, "-") && startsLower(line)) {
				b.WriteString(" ")
			}
		}
		b.WriteString(line)
	}
	return b.String()
}

// sharedMarker returns the emphasis marker that closes prev and opens next.
func sharedMarker(prev, next string) string {
	for _, m := range []string{"***", "**", "*"} {
		if strings.HasSuffix(prev, m) && strings.HasPrefix(next, m) &&
			!strings.HasSuffix(prev, m+"*") && !strings.HasPrefix(next, m+"*") &&
			len(prev) > len(m) && len(next) > len(m) &&
			prev[len(prev)-len(m)-1] != ' ' && next[len(m)] != ' ' {
			return m
		}
	}
	return ""
}

func startsLower(s string) bool {
	for _, r := range s {
		return unicode.IsLower(r)
	}
	return false
}

// isBulletText reports a run that carries nothing but bullet glyphs.
func isBulletText(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	for _, r := range text {
		switch r {
		case '•', '◦', '●', '▪', '▫', '·', '-', '*', '■', '□', '❑', '❖', '➢', '►', '▶', '✓', '✔', '○', '–':
		default:
			return false
		}
	}
	return true
}

// isBulletOnly reports a line that carries nothing but a bullet glyph (and the
// invisible markers already stripped): the text is on the following line.
func isBulletOnly(text string) bool {
	return isBulletText(text)
}

// listItem recognises a bullet or numbered step and renders it as markdown.
// FOP often drops the space after the number ("13.Set up"), so the marker is
// normalised.
func listItem(text string) (string, bool) {
	text = strings.TrimSpace(text)
	for _, bullet := range []string{"•", "◦", "●", "▪", "▫", "·", "■", "□", "❑", "❖", "➢", "►", "▶", "✓", "✔", "○"} {
		if strings.HasPrefix(text, bullet) {
			return "- " + strings.TrimSpace(strings.TrimPrefix(text, bullet)), true
		}
	}
	if strings.HasPrefix(text, "- ") || strings.HasPrefix(text, "* ") {
		return "- " + strings.TrimSpace(text[2:]), true
	}
	if strings.HasPrefix(text, "– ") {
		return "- " + strings.TrimSpace(strings.TrimPrefix(text, "– ")), true
	}
	// 1. / 1) / (1) — the guides' procedure steps.
	i := 0
	if strings.HasPrefix(text, "(") {
		i = 1
	}
	start := i
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	if i > start && i < len(text) {
		number := text[start:i]
		// A year ("2015. Copyright") is not a step number; procedure numbering
		// is short.
		if len(number) > 3 {
			return "", false
		}
		sep := text[i]
		if sep == '.' || sep == ')' {
			rest := strings.TrimSpace(text[i+1:])
			// "2.1 Configuring" is a section number, not step 2 followed by
			// "1 Configuring". A step's text starts with a word.
			if rest != "" && (sep == ')' || (rest[0] < '0' || rest[0] > '9')) {
				return number + ". " + rest, true
			}
		}
	}
	return "", false
}

// titleFromFile is a readable fallback title from the file name.
func titleFromFile(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	words := strings.FieldsFunc(base, func(r rune) bool { return r == '-' || r == '_' })
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
