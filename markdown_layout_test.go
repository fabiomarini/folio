package folio

import (
	"strings"
	"testing"
)

// A rotated stamp in the margin must not join the lines: its glyphs have no
// shared baseline and would read as a column of one-character headings.
func TestBuildLinesSkipsRotatedGlyphs(t *testing.T) {
	glyphs := []pdfGlyph{
		{text: "a", size: 20, x: 32, y: 100, w: 10, rotated: true},
		{text: "r", size: 20, x: 32, y: 90, w: 10, rotated: true},
		{text: "Body text", size: 10, x: 100, y: 80, w: 50},
	}
	lines := buildLines(glyphs, 1)
	if len(lines) != 1 || lines[0].text() != "Body text" {
		t.Fatalf("lines = %+v, want only the horizontal line", lines)
	}
}

// A heading-sized label that repeats at a different height on every page is a
// figure label; a running head that sits at a fixed height is not furniture
// here (the page band already handles those).
func TestRepeatedLargeLines(t *testing.T) {
	pages := make([]pdfPage, 3)
	for i := range pages {
		pages[i] = pdfPage{
			height: 800,
			lines: []pdfLine{
				{y: 700, size: 20, runs: []pdfRun{{text: "Fixed header", x: 40, w: 100, size: 20}}},
				{y: float64(500 - i*40), size: 20, runs: []pdfRun{{text: "Moving label", x: 40, w: 100, size: 20}}},
			},
		}
	}
	got := repeatedLargeLines(pages, 10)
	if !got["moving label"] {
		t.Errorf("moving label not detected: %v", got)
	}
	if got["fixed header"] {
		t.Errorf("fixed header treated as furniture: %v", got)
	}
}

// A run can carry a whole table header. The split must use the ink gaps, not
// the smoothed advance widths that absorb the gutter.
func TestSplitRunGaps(t *testing.T) {
	run := pdfRun{
		text: "Layer Type Sequential",
		size: 10,
		glyphs: []pdfGlyph{
			{text: "L", x: 0, w: 5, ink: 5, size: 10},
			{text: "a", x: 5, w: 5, ink: 5, size: 10},
			{text: " ", x: 10, w: 0, ink: 0, size: 10},
			{text: "T", x: 24, w: 5, ink: 5, size: 10},
			{text: " ", x: 50, w: 0, ink: 0, size: 10},
			{text: "S", x: 72, w: 5, ink: 5, size: 10},
		},
	}
	parts := splitRunGaps(run, 10)
	if len(parts) != 3 {
		t.Fatalf("parts = %d (%+v), want 3", len(parts), parts)
	}
	if parts[0].text != "La" || parts[1].text != "T" || parts[2].text != "S" {
		t.Errorf("parts = %q, %q, %q", parts[0].text, parts[1].text, parts[2].text)
	}
}

// A licence notice set in the heading size belongs to the front matter, not
// to the heading tree: it precedes the document title on page 1.
func TestFrontMatterIsNotAHeading(t *testing.T) {
	line := func(y, size float64, text string, bold bool) pdfLine {
		return pdfLine{y: y, size: size, runs: []pdfRun{{text: text, x: 100, w: 300, size: size, bold: bold}}}
	}
	pg := pdfPage{
		number: 1, width: 612, height: 792,
		lines: []pdfLine{
			line(700, 12, "Provided proper attribution is provided for this paper", false),
			line(686, 12, "and for the figures reproduced with it.", false),
			line(640, 18, "Attention Is All You Need", true),
			line(600, 12, "Abstract", true),
			line(580, 10, "The body begins here.", false),
		},
	}
	got := renderPDF([]pdfPage{pg}, map[string]bool{}, 10, "", MarkdownOptions{NoPageMarkers: true})
	if strings.Contains(got, "## Provided") {
		t.Errorf("front matter promoted to a heading:\n%s", got)
	}
	if !strings.Contains(got, "# Attention Is All You Need") || !strings.Contains(got, "## Abstract") {
		t.Errorf("headings missing:\n%s", got)
	}
}

func mathRun(text string, size, x, y float64) pdfRun {
	return pdfRun{
		text: text, size: size, x: x, w: float64(len([]rune(text))) * size * 0.5,
		font: "CMMI10", glyphs: []pdfGlyph{{text: text, x: x, y: y, size: size}},
	}
}

// A subscript is a smaller run below the baseline; it must become _{...}.
func TestMathLatexScripts(t *testing.T) {
	runs := []pdfRun{mathRun("d", 10, 10, 100), mathRun("k", 7, 16, 98)}
	if got := mathLatex(runs); got != "d_{k}" {
		t.Errorf("mathLatex = %q, want d_{k}", got)
	}
	sup := []pdfRun{mathRun("QK", 10, 10, 100), mathRun("T", 7, 22, 103)}
	if got := mathLatex(sup); got != "QK^{T}" {
		t.Errorf("mathLatex = %q, want QK^{T}", got)
	}
}

// Inline math inside a prose line is wrapped in $...$; the surrounding prose
// is untouched.
func TestInlineMathWrapping(t *testing.T) {
	line := pdfLine{size: 10, runs: []pdfRun{
		{text: "dimension ", size: 10, x: 10, w: 50, font: "NimbusRomNo9L-Regu"},
		mathRun("d", 10, 60, 100),
		mathRun("k", 7, 65, 98),
		{text: ", and values", size: 10, x: 69, w: 60, font: "NimbusRomNo9L-Regu"},
	}}
	got := line.markdown(10)
	if !strings.Contains(got, "dimension $d_{k}$, and values") {
		t.Errorf("markdown = %q", got)
	}
}

// A line set in a math face becomes a display block; its equation number is a
// \tag outside the formula text.
func TestDisplayMathTag(t *testing.T) {
	line := pdfLine{size: 10, runs: []pdfRun{
		mathRun("Attention", 10, 10, 100),
		mathRun("(Q)", 10, 60, 100),
		{text: "(1)", size: 10, x: 150, w: 15, font: "NimbusRomNo9L-Regu"},
	}}
	got, ok := displayMath(line, 10)
	if !ok {
		t.Fatal("displayMath did not detect a formula")
	}
	if !strings.HasPrefix(got, "$$") || !strings.Contains(got, `\tag{1}`) {
		t.Errorf("displayMath = %q", got)
	}
}

// Prose is never turned into math just because it mentions a symbol.
func TestProseIsNotMath(t *testing.T) {
	line := pdfLine{size: 10, runs: []pdfRun{
		{text: "The model uses attention and many layers.", size: 10, x: 10, w: 200, font: "NimbusRomNo9L-Regu"},
	}}
	if _, ok := displayMath(line, 10); ok {
		t.Error("prose detected as a formula")
	}
	if strings.Contains(line.markdown(10), "$") {
		t.Errorf("prose contains math delimiters: %q", line.markdown(10))
	}
}
