package folio

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Markdown tests build their own tiny PDF. No document content is
// committed: the fixture exercises the layout stages this package implements —
// running headers, heading tiers, hyphenated line breaks, a table with a
// wrapped cell, list items and page markers.

type mdTestLine struct {
	x, y float64
	size float64
	bold bool
	ital bool
	text string
}

func TestExtractMarkdownGolden(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test-guide.pdf")
	writeMarkdownTestPDF(t, path, mdTestPages())

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	result, err := doc.ExtractMarkdown(MarkdownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pages != 3 || result.TextPages != 3 {
		t.Fatalf("result = pages %d text pages %d", result.Pages, result.TextPages)
	}

	want := strings.TrimSpace(`
<!-- Page 1 -->

# 1 Using the Test System

This paragraph explains the test system and its purpose across two wrapped lines.

The pop-up window appears here.

**Note: this is an emphasised note.**

*An italic remark.*

<!-- Page 2 -->

## Setting Up a Thing

Before you begin, configure the thing.

| Field | Value | Notes |
| --- | --- | --- |
| Enable Thing | Yes | Turns the thing on. |
| Thing Mode | Fast | Runs the thing quickly and safely. |

After the table, the paragraph continues.

<!-- Page 3 -->

## Working with Things

To work with a thing:

- Open the Thing application.
- Select the thing and save it.
1. Confirm the result.
13. Set up related addresses.
- A bullet on the next line.
`) + "\n"

	if result.Markdown != want {
		t.Errorf("markdown mismatch\n--- got ---\n%s\n--- want ---\n%s", result.Markdown, want)
	}

	// Running headers and the bare page numbers are furniture, not content.
	for _, unwanted := range []string{"Test Guide", "JD Edwards"} {
		if strings.Contains(result.Markdown, unwanted) {
			t.Errorf("markdown kept furniture %q\n%s", unwanted, result.Markdown)
		}
	}
}

func TestExtractMarkdownNoPageMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test-guide.pdf")
	writeMarkdownTestPDF(t, path, mdTestPages())

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	result, err := doc.ExtractMarkdown(MarkdownOptions{NoPageMarkers: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.Markdown, "<!-- Page") {
		t.Errorf("markers present with NoPageMarkers:\n%s", result.Markdown)
	}
	if !strings.Contains(result.Markdown, "# 1 Using the Test System") {
		t.Errorf("content missing:\n%s", result.Markdown)
	}
}

func TestExtractMarkdownPageSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test-guide.pdf")
	writeMarkdownTestPDF(t, path, mdTestPages())

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	result, err := doc.ExtractMarkdown(MarkdownOptions{Pages: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if result.TextPages != 1 {
		t.Fatalf("text pages = %d, want 1", result.TextPages)
	}
	if strings.Contains(result.Markdown, "<!-- Page 1 -->") || strings.Contains(result.Markdown, "<!-- Page 2 -->") {
		t.Errorf("unselected page marker leaked:\n%s", result.Markdown)
	}
	if !strings.Contains(result.Markdown, "<!-- Page 3 -->") ||
		!strings.Contains(result.Markdown, "Working with Things") {
		t.Errorf("selected page missing:\n%s", result.Markdown)
	}

	if _, err := doc.ExtractMarkdown(MarkdownOptions{Pages: []int{4}}); err == nil {
		t.Fatal("expected an out-of-range page error")
	}
}

func TestExtractMarkdownRejectsScanned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scan.pdf")
	writeMarkdownTestPDF(t, path, [][]mdTestLine{{}, {}})

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	_, err := doc.ExtractMarkdown(MarkdownOptions{})
	if err == nil {
		t.Fatal("expected the no-text-layer error")
	}
	if !errors.Is(err, ErrNoTextLayer) {
		t.Errorf("err = %v, want ErrNoTextLayer", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "ocr") {
		t.Errorf("err = %v, want it to name OCR", err)
	}
	// Image extraction is not a substitute for a text layer.
	if _, err := doc.ExtractMarkdown(MarkdownOptions{Images: ImagesSidecar}); !errors.Is(err, ErrNoTextLayer) {
		t.Errorf("images sidecar on a scan = %v, want ErrNoTextLayer", err)
	}
}

// TestGlyphCoordinateConvention pins the normalisation: PDFium returns PDF
// user space (Y up), and pageGlyphs shifts the crop-box bottom to zero. A line
// placed near the top of a letter page must come back near the top.
func TestGlyphCoordinateConvention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coords.pdf")
	writeMarkdownTestPDF(t, path, [][]mdTestLine{{
		{x: 72, y: 700, size: 10, text: "Near the top of the page."},
	}})

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	glyphs, height, err := doc.pageGlyphs(0)
	if err != nil {
		t.Fatal(err)
	}
	if height != 792 {
		t.Fatalf("height = %v, want 792", height)
	}
	if len(glyphs) == 0 {
		t.Fatal("no glyphs")
	}
	if got := glyphs[0].y; got < 690 || got > 710 {
		t.Fatalf("baseline y = %v, want ~700 (Y increasing bottom-to-top)", got)
	}
}

func TestListAndTextHeuristics(t *testing.T) {
	listCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"13.Set up related addresses.", "13. Set up related addresses.", true},
		{"2.1 Configuring the System", "", false},
		{"1) Open the form.", "1. Open the form.", true},
		{"(2) Select a value.", "2. Select a value.", true},
		{"2015. Copyright", "", false},
		{"• A bullet", "- A bullet", true},
	}
	for _, tc := range listCases {
		got, ok := listItem(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("listItem(%q) = %q, %t; want %q, %t", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	dots := map[string]string{
		"Mapping Fields ....... 137": "Mapping Fields ... 137",
		"Mapping Fields . . . . 137": "Mapping Fields ... 137",
		"an ellipsis...":             "an ellipsis...",
	}
	for in, want := range dots {
		if got := collapseDots(in); got != want {
			t.Errorf("collapseDots(%q) = %q, want %q", in, got, want)
		}
	}

	if got := joinParagraph([]string{"The pop-", "up window appears."}); got != "The pop-up window appears." {
		t.Errorf("hyphenated join = %q", got)
	}
	if got := joinParagraph([]string{"ordinary", "text"}); got != "ordinary text" {
		t.Errorf("plain join = %q", got)
	}

	for _, bullet := range []string{"•", "◦", "●", "▪", "-"} {
		if !isBulletOnly(bullet) {
			t.Errorf("%q must be a bullet-only line", bullet)
		}
	}
	for _, text := range []string{"• text", "Chapter 3", ""} {
		if isBulletOnly(text) {
			t.Errorf("%q must not be a bullet-only line", text)
		}
	}
}

func TestRunsTextAndCells(t *testing.T) {
	measured := []pdfRun{
		{text: "Field", x: 42, w: 20, size: 10},
		{text: "Name", x: 70, w: 20, size: 10},
	}
	if got := runsText(measured); got != "Field Name" {
		t.Errorf("measured runs = %q, want a word gap", got)
	}
	// An index glyph has no usable width: only explicit spaces separate words.
	zero := []pdfRun{
		{text: "A", x: 0, w: 0, size: 9},
		{text: "/", x: 6, w: 0, size: 9},
		{text: "B", x: 9, w: 0, size: 9},
	}
	if got := runsText(zero); got != "A/B" {
		t.Errorf("zero-width runs = %q, want no invented spaces", got)
	}
	if got := joinCell("pop-", "up window"); got != "pop-up window" {
		t.Errorf("joinCell hyphen = %q", got)
	}
	if got := joinCell("ordinary", "text"); got != "ordinary text" {
		t.Errorf("joinCell space = %q", got)
	}
}

func TestExtractMarkdownBlankPageKeepsPhysicalNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gaps.pdf")
	writeMarkdownTestPDF(t, path, [][]mdTestLine{
		{{x: 72, y: 700, size: 10, text: "First page body."}},
		{},
		{{x: 72, y: 700, size: 10, text: "Third page body."}},
	})

	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	result, err := doc.ExtractMarkdown(MarkdownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Markdown, "<!-- Page 1 -->") ||
		!strings.Contains(result.Markdown, "<!-- Page 3 -->") {
		t.Errorf("physical page markers missing:\n%s", result.Markdown)
	}
	if strings.Contains(result.Markdown, "<!-- Page 2 -->") {
		t.Errorf("a blank page must not emit a marker:\n%s", result.Markdown)
	}
}

func TestNormalizeTextRune(t *testing.T) {
	cases := map[rune]rune{
		0x02: '-', // PDFium line-end hyphen
		'\t': ' ',
		0x95: '•', // Windows-1252 bullet from a base-14 font
		0x00: 0,   // unmapped
		0x1F: 0,   // C0 control
		0x7F: 0,
		0x81: 0, // undefined Windows-1252 slot
		'A':  'A',
	}
	for in, want := range cases {
		if got := normalizeTextRune(in); got != want {
			t.Errorf("normalizeTextRune(%#x) = %#x, want %#x", in, got, want)
		}
	}
}

func TestSmoothAdvances(t *testing.T) {
	// A fixed-pitch index run: the advance is 5pt for every character, even
	// where the ink box is narrower. The explicit space keeps the word gap.
	index := []pdfGlyph{
		{text: "F", x: 0, w: 4.49, size: 9, y: 100},
		{text: "0", x: 5, w: 3.85, size: 9, y: 100},
		{text: "1", x: 10, w: 2.35, size: 9, y: 100},
		{text: "8", x: 15, w: 3.43, size: 9, y: 100},
		{text: " ", x: 20, w: 0, size: 9, y: 100},
		{text: "6", x: 25, w: 4.16, size: 9, y: 100},
	}
	smoothAdvances(index)
	if index[2].w != 5 {
		t.Errorf("fixed-pitch advance = %v, want 5", index[2].w)
	}

	// A word gap without a space glyph is larger than an advance: keep the
	// ink box so runsText can insert the space.
	words := []pdfGlyph{
		{text: "b", x: 0, w: 4, size: 10, y: 200},
		{text: "y", x: 4, w: 4, size: 10, y: 200},
		{text: "W", x: 20, w: 6, size: 10, y: 200},
		{text: "0", x: 26, w: 5, size: 10, y: 200},
		{text: " ", x: 31, w: 2, size: 10, y: 200},
		{text: "x", x: 33, w: 5, size: 10, y: 200},
	}
	smoothAdvances(words)
	if words[1].w != 4 {
		t.Errorf("word-gap width = %v, want the ink box 4", words[1].w)
	}
}

func openMarkdownDoc(t *testing.T, path string) *Document {
	t.Helper()
	r := newTestRenderer(t)
	doc, err := r.OpenDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func mdTestPages() [][]mdTestLine {
	header := func(page string) []mdTestLine {
		return []mdTestLine{
			{x: 36, y: 760, size: 8, text: "Test Guide"},
			{x: 560, y: 40, size: 8, text: page},
		}
	}
	return [][]mdTestLine{
		append(header("1"),
			mdTestLine{x: 72, y: 700, size: 18, text: "1 Using the Test System"},
			mdTestLine{x: 72, y: 670, size: 10, text: "This paragraph explains the test system and its purpose"},
			mdTestLine{x: 72, y: 658, size: 10, text: "across two wrapped lines."},
			mdTestLine{x: 72, y: 630, size: 10, text: "The pop-"},
			mdTestLine{x: 72, y: 618, size: 10, text: "up window appears here."},
			mdTestLine{x: 72, y: 590, size: 10, bold: true, text: "Note: this is an emphasised note."},
			mdTestLine{x: 72, y: 570, size: 10, ital: true, text: "An italic remark."},
		),
		append(header("2"),
			mdTestLine{x: 72, y: 700, size: 14, text: "Setting Up a Thing"},
			mdTestLine{x: 72, y: 685, size: 10, text: "Before you begin, configure the thing."},
			mdTestLine{x: 72, y: 640, size: 8, text: "Field"},
			mdTestLine{x: 250, y: 640, size: 8, text: "Value"},
			mdTestLine{x: 360, y: 640, size: 8, text: "Notes"},
			mdTestLine{x: 72, y: 628, size: 8, text: "Enable Thing"},
			mdTestLine{x: 250, y: 628, size: 8, text: "Yes"},
			mdTestLine{x: 360, y: 628, size: 8, text: "Turns the thing on."},
			mdTestLine{x: 72, y: 616, size: 8, text: "Thing Mode"},
			mdTestLine{x: 250, y: 616, size: 8, text: "Fast"},
			mdTestLine{x: 360, y: 616, size: 8, text: "Runs the thing quickly"},
			mdTestLine{x: 360, y: 606, size: 8, text: "and safely."},
			mdTestLine{x: 72, y: 560, size: 10, text: "After the table, the paragraph continues."},
		),
		append(header("3"),
			mdTestLine{x: 72, y: 700, size: 14, text: "Working with Things"},
			mdTestLine{x: 72, y: 685, size: 10, text: "To work with a thing:"},
			mdTestLine{x: 72, y: 670, size: 10, text: "• Open the Thing application."},
			mdTestLine{x: 72, y: 658, size: 10, text: "• Select the thing and save it."},
			mdTestLine{x: 72, y: 646, size: 10, text: "1. Confirm the result."},
			mdTestLine{x: 72, y: 634, size: 10, text: "13.Set up related addresses."},
			mdTestLine{x: 72, y: 622, size: 10, text: "• "},
			mdTestLine{x: 72, y: 610, size: 10, text: "A bullet on the next line."},
		),
	}
}

// writeMarkdownTestPDF writes a minimal valid PDF with base-14 fonts and a
// correct xref table. It is a generator rather than a checked-in fixture: the
// byte offsets have to be computed.
func writeMarkdownTestPDF(t *testing.T, path string, pages [][]mdTestLine) {
	t.Helper()
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // pages tree, filled below
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Oblique >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-BoldOblique >>",
	}
	kids := make([]string, 0, len(pages))
	for i, lines := range pages {
		pageObj := 7 + 2*i
		contentObj := pageObj + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObj))
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R /F4 6 0 R >> >> /Contents %d 0 R >>", contentObj),
		)
		var content strings.Builder
		for _, line := range lines {
			font := "F1"
			switch {
			case line.bold && line.ital:
				font = "F4"
			case line.bold:
				font = "F2"
			case line.ital:
				font = "F3"
			}
			size := line.size
			if size == 0 {
				size = 10
			}
			fmt.Fprintf(&content, "BT /%s %.1f Tf 1 0 0 1 %.1f %.1f Tm (%s) Tj ET\n",
				font, size, line.x, line.y, mdEscapePDF(line.text))
		}
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objects)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mdEscapePDF(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '•':
			// WinAnsi encoding for the bullet glyph in a base-14 font.
			b.WriteString(`\225`)
		case '\\':
			b.WriteString(`\\`)
		case '(':
			b.WriteString(`\(`)
		case ')':
			b.WriteString(`\)`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
