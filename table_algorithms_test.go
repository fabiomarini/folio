package folio

import (
	"strings"
	"testing"
)

// Unit tests for the table and structure algorithms. They use synthetic
// geometry so each heuristic is pinned on its own; table_fixtures_test.go
// checks the end-to-end result on real documents.

func line(y, size float64, runs ...pdfRun) pdfLine {
	for i := range runs {
		if runs[i].size == 0 {
			runs[i].size = size
		}
	}
	return pdfLine{y: y, size: size, runs: runs}
}

func run(x, w float64, text string) pdfRun { return pdfRun{text: text, x: x, w: w} }

func TestAddSubpathClassifiesBorders(t *testing.T) {
	var g pathGeometry
	rect := func(l, b, r, t float64) subpath {
		return subpath{points: []point{{l, b}, {r, b}, {r, t}, {l, t}}, closed: true}
	}
	filled := pathStyle{filled: true}
	// Word's 0.5pt filled border rectangles are ruling lines.
	g.addSubpath(rect(50, 700, 300, 700.5), filled)
	g.addSubpath(rect(50, 600, 50.5, 700), filled)
	// A filled cell rectangle is a rectangle.
	g.addSubpath(rect(50, 600, 300, 700), filled)
	// White fill (cell padding, paragraph shading) is neither.
	g.addSubpath(rect(55, 605, 295, 695), pathStyle{filled: true, whiteFill: true})
	// A corner dot is nothing.
	g.addSubpath(rect(50, 700, 50.5, 700.5), filled)
	// A stroked rectangle gives its four edges and the cell.
	g.addSubpath(rect(300, 600, 400, 700), pathStyle{stroked: true})
	// Curves are never borders.
	g.addSubpath(subpath{points: []point{{0, 0}, {10, 10}}, curved: true}, pathStyle{stroked: true})

	if len(g.hlines) != 3 || len(g.vlines) != 3 || len(g.rects) != 2 {
		t.Fatalf("h=%d v=%d rects=%d, want 3/3/2: %+v", len(g.hlines), len(g.vlines), len(g.rects), g)
	}
}

func TestMatrixComposition(t *testing.T) {
	scale := fpdfMatrix{A: 0.75, D: 0.75}
	shift := fpdfMatrix{A: 1, D: 1, E: 10, F: 20}
	p := scale.then(shift).apply(point{100, 100})
	if p.X != 85 || p.Y != 95 {
		t.Errorf("scale then shift = %+v, want {85 95}", p)
	}
}

func TestNormalizeRulesMergesSnapsAndDropsUnderlines(t *testing.T) {
	h := []pdfHLine{
		// One border drawn as two cell segments that overshoot the corner.
		{Y: 600, X1: 49.2, X2: 151.0},
		{Y: 600, X1: 150.2, X2: 300.8},
		// An underline below "Definitions" with no vertical touching it.
		{Y: 498, X1: 100, X2: 160},
	}
	v := []pdfVLine{{X: 50, Y1: 500, Y2: 600}, {X: 300, Y1: 500, Y2: 600}}
	lines := []pdfLine{line(500, 10, run(100, 60, "Definitions"))}
	hs, _ := normalizeRules(h, v, lines)
	if len(hs) != 1 {
		t.Fatalf("rules = %+v, want one merged border and no underline", hs)
	}
	if hs[0].X1 != 50 || hs[0].X2 != 300 {
		t.Errorf("border = %+v, want snapped to 50..300", hs[0])
	}
}

// Two boxes stacked on one connected grid with different column layouts
// must become two tables, each with only its own columns.
func TestStackedBoxesSplitIntoTables(t *testing.T) {
	pg := &pdfPage{
		width: 600, height: 800,
		hlines: []pdfHLine{
			{Y: 700, X1: 50, X2: 550}, {Y: 680, X1: 50, X2: 550}, {Y: 660, X1: 50, X2: 550},
			{Y: 640, X1: 50, X2: 550}, {Y: 620, X1: 50, X2: 550},
		},
		vlines: []pdfVLine{
			{X: 50, Y1: 620, Y2: 700}, {X: 550, Y1: 620, Y2: 700},
			// Upper box: columns at 200 and 400.
			{X: 200, Y1: 660, Y2: 700}, {X: 400, Y1: 660, Y2: 700},
			// Lower box: one column edge at 300.
			{X: 300, Y1: 620, Y2: 660},
		},
	}
	pg.lines = []pdfLine{
		line(686, 10, run(60, 20, "A"), run(210, 20, "B"), run(410, 20, "C")),
		line(666, 10, run(60, 20, "a1"), run(210, 20, "b1"), run(410, 20, "c1")),
		line(646, 10, run(60, 20, "Key"), run(310, 20, "Value")),
		line(626, 10, run(60, 20, "k1"), run(310, 20, "v1")),
	}
	tables := buildPageTables(pg, pg.lines, 10)
	if len(tables) != 2 {
		t.Fatalf("tables = %d, want 2", len(tables))
	}
	if tables[0].Cols != 3 || tables[1].Cols != 2 {
		t.Fatalf("cols = %d and %d, want 3 and 2", tables[0].Cols, tables[1].Cols)
	}
	if got := tables[1].gfm(); !strings.Contains(got, "| Key | Value |") || !strings.Contains(got, "| k1 | v1 |") {
		t.Errorf("lower table:\n%s", got)
	}
}

// A row with no interior vertical rule whose text sits in two columns is an
// unruled column, not a merged cell.
func TestRowWithoutRuleSplitsAtTextGutter(t *testing.T) {
	pg := &pdfPage{
		width: 600, height: 800,
		hlines: []pdfHLine{{Y: 700, X1: 50, X2: 550}, {Y: 650, X1: 50, X2: 550}, {Y: 600, X1: 50, X2: 550}},
		vlines: []pdfVLine{{X: 50, Y1: 600, Y2: 700}, {X: 550, Y1: 600, Y2: 700}, {X: 300, Y1: 650, Y2: 700}},
	}
	pg.lines = []pdfLine{
		line(675, 10, run(60, 30, "Left"), run(310, 30, "Right")),
		line(620, 10, run(60, 30, "one"), run(310, 30, "two")),
	}
	tables := buildPageTables(pg, pg.lines, 10)
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	if got := tables[0].gfm(); !strings.Contains(got, "| one | two |") {
		t.Errorf("body row was merged:\n%s", got)
	}
}

// A caption just above a table must not be pulled into its first row.
func TestCaptionAboveTableStaysOut(t *testing.T) {
	pg := &pdfPage{
		width: 600, height: 800,
		hlines: []pdfHLine{{Y: 700, X1: 50, X2: 550}, {Y: 680, X1: 50, X2: 550}, {Y: 660, X1: 50, X2: 550}},
		vlines: []pdfVLine{{X: 50, Y1: 660, Y2: 700}, {X: 300, Y1: 660, Y2: 700}, {X: 550, Y1: 660, Y2: 700}},
	}
	pg.lines = []pdfLine{
		line(703, 10, run(60, 60, "Caption")),
		line(686, 10, run(60, 30, "H1"), run(310, 30, "H2")),
		line(666, 10, run(60, 30, "x"), run(310, 30, "y")),
	}
	tables := buildPageTables(pg, pg.lines, 10)
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	if got := tables[0].gfm(); strings.Contains(got, "Caption") {
		t.Errorf("caption absorbed:\n%s", got)
	}
}

func TestPruneEmptyRowsAndColumns(t *testing.T) {
	// 3 columns x 3 rows; column 1 and row 1 are empty; the header cell
	// spans columns 0-1.
	tab := &builtTable{Rows: 3, Cols: 3, HeaderRows: 1,
		XEdges: []float64{0, 10, 20, 30}, YEdges: []float64{30, 20, 10, 0}}
	tab.spanAt = make([][]*tableCell, 3)
	for r := range tab.spanAt {
		tab.spanAt[r] = make([]*tableCell, 3)
	}
	add := func(r, c, cs int, text string) {
		cell := &tableCell{Row: r, Col: c, RowSpan: 1, ColSpan: cs, Text: text}
		for k := c; k < c+cs; k++ {
			tab.spanAt[r][k] = cell
		}
		tab.Cells = append(tab.Cells, cell)
	}
	add(0, 0, 2, "Wide")
	add(0, 2, 1, "H")
	add(1, 0, 1, "")
	add(1, 1, 1, "")
	add(1, 2, 1, "")
	add(2, 0, 1, "a")
	add(2, 1, 1, "")
	add(2, 2, 1, "b")
	pruneEmpty(tab)
	if tab.Rows != 2 || tab.Cols != 2 {
		t.Fatalf("grid = %dx%d, want 2x2", tab.Cols, tab.Rows)
	}
	if got := tab.gfm(); got != "| Wide | H |\n| --- | --- |\n| a | b |" {
		t.Errorf("gfm:\n%s", got)
	}
}

func TestTextTableRejectsNumberedHeadingAndProse(t *testing.T) {
	numbered := []pdfLine{
		line(700, 8, run(57, 4, "1"), run(78, 42, "DEFINITIONS")),
		line(688, 8, run(57, 10, "1.1"), run(78, 400, "Definitions: Unless the context requires otherwise the words")),
		line(676, 8, run(78, 40, "Agreement:")),
	}
	if _, _, ok := tableAt(numbered, 0, 8, TableGFM, nil); ok {
		t.Error("numbered heading became a table")
	}

	var prose []pdfLine
	for i := 0; i < 8; i++ {
		y := 700 - float64(i)*12
		prose = append(prose, line(y, 10,
			run(50, 230, "the left column runs on with ordinary words here"),
			run(320, 230, "and the right column does exactly the same thing")))
	}
	if _, _, ok := tableAt(prose, 0, 10, TableGFM, nil); ok {
		t.Error("two-column prose became a table")
	}
}

func TestTextTableStopsAtBoxBorder(t *testing.T) {
	lines := []pdfLine{
		line(700, 10, run(50, 40, "Name"), run(250, 40, "Value")),
		line(686, 10, run(50, 40, "a"), run(250, 40, "1")),
		line(672, 10, run(50, 40, "b"), run(250, 40, "2")),
		line(658, 10, run(50, 80, "Next section")),
		line(644, 10, run(50, 40, "c"), run(250, 40, "3")),
	}
	barrier := []pdfHLine{{Y: 667, X1: 40, X2: 400}}
	md, used, ok := tableAt(lines, 0, 10, TableGFM, barrier)
	if !ok {
		t.Fatal("no table")
	}
	if used != 3 || strings.Contains(md, "Next section") {
		t.Errorf("table crossed the border (used %d):\n%s", used, md)
	}
}

// Right-aligned numbers start at different x positions; they must stay one
// column, and a narrow pair of columns with a consistent gutter must split.
func TestTextTableColumnsFromGutters(t *testing.T) {
	lines := []pdfLine{
		line(700, 8, run(55, 15, "Pos."), run(80, 12, "No."), run(150, 40, "Description"), run(400, 30, "Amount")),
		line(688, 8, run(55, 4, "1"), run(80, 32, "23180900"), run(150, 60, "eRanger LRF"), run(412, 18, "3.729,95")),
		line(676, 8, run(55, 4, "2"), run(80, 32, "23430920"), run(150, 60, "Navigator 7x50"), run(418, 12, "587,48")),
		line(664, 8, run(150, 60, "open hinge")),
		line(652, 8, run(55, 4, "3"), run(80, 40, "8797900108"), run(150, 40, "T432"), run(414, 16, "409,12")),
	}
	md, _, ok := tableAt(lines, 0, 8, TableGFM, nil)
	if !ok {
		t.Fatal("no table")
	}
	want := "| Pos. | No. | Description | Amount |\n| --- | --- | --- | --- |\n" +
		"| 1 | 23180900 | eRanger LRF | 3.729,95 |\n" +
		"| 2 | 23430920 | Navigator 7x50 open hinge | 587,48 |\n" +
		"| 3 | 8797900108 | T432 | 409,12 |"
	if md != want {
		t.Errorf("table:\n%s\nwant:\n%s", md, want)
	}
}

func TestEffectiveFontSizeAndWeight(t *testing.T) {
	matrix := func(m fpdfMatrix) func(*fpdfMatrix) bool {
		return func(out *fpdfMatrix) bool { *out = m; return true }
	}
	if got := effectiveFontSize(16, matrix(fpdfMatrix{A: 0.75, D: 0.75})); got != 12 {
		t.Errorf("Word-scaled size = %v, want 12", got)
	}
	if got := effectiveFontSize(1, matrix(fpdfMatrix{A: 12, D: 12})); got != 12 {
		t.Errorf("matrix-sized font = %v, want 12", got)
	}
	if got := effectiveFontSize(10, func(*fpdfMatrix) bool { return false }); got != 10 {
		t.Errorf("no matrix = %v, want 10", got)
	}
	for w, want := range map[int]bool{-1: false, 400: false, 700: true, 3552: false} {
		if boldWeight(w) != want {
			t.Errorf("boldWeight(%d) = %v", w, !want)
		}
	}
}

func TestSymbolBulletsBecomeListItems(t *testing.T) {
	if got := normalizeTextRune(0xF0B7); got != '•' {
		t.Errorf("Symbol bullet = %q", got)
	}
	if item, ok := listItem("▪ Capitolato Qualità"); !ok || item != "- Capitolato Qualità" {
		t.Errorf("square bullet = %q %v", item, ok)
	}
	if item, ok := listItem("– dash item"); !ok || item != "- dash item" {
		t.Errorf("en-dash bullet = %q %v", item, ok)
	}
}

func TestEmphasisSpansMerge(t *testing.T) {
	l := pdfLine{y: 700, size: 10, runs: []pdfRun{
		{text: "Bold", x: 50, w: 20, size: 10, bold: true},
		{text: "words", x: 75, w: 25, size: 10, bold: true},
		{text: "plain", x: 105, w: 25, size: 10},
	}}
	if got := l.markdown(10); got != "**Bold words** plain" {
		t.Errorf("line = %q", got)
	}
	if got := joinParagraph([]string{"**first line", "of bold**"}); got != "**first line of bold**" {
		t.Errorf("hand-built join = %q", got)
	}
	if got := joinParagraph([]string{"**one**", "**two**"}); got != "**one two**" {
		t.Errorf("join = %q", got)
	}
}

func TestNumberedHeadingLevel(t *testing.T) {
	bold := func(text string) pdfLine {
		return pdfLine{y: 700, size: 8, runs: []pdfRun{{text: text, x: 50, w: 80, size: 8, bold: true}}}
	}
	if got := numberedHeadingLevel(bold("1 DEFINITIONS"), 8); got != 2 {
		t.Errorf("1 DEFINITIONS = %d, want 2", got)
	}
	if got := numberedHeadingLevel(bold("2.1 Scope of Work"), 8); got != 3 {
		t.Errorf("2.1 = %d, want 3", got)
	}
	if got := numberedHeadingLevel(bold("1. A numbered list item"), 8); got != 0 {
		t.Errorf("list item = %d, want 0", got)
	}
	plain := bold("1 DEFINITIONS")
	plain.runs[0].bold = false
	if got := numberedHeadingLevel(plain, 8); got != 0 {
		t.Errorf("non-bold = %d, want 0", got)
	}
}

func TestReadingColumns(t *testing.T) {
	lines := []pdfLine{line(780, 18, run(50, 300, "A Title Across The Whole Page Width Here"))}
	for i := 0; i < 10; i++ {
		y := 740 - float64(i)*12
		lines = append(lines, line(y, 10,
			run(50, 230, "left column sentence number with several words"),
			run(320, 230, "right column sentence number with several words")))
	}
	groups, ok := readingColumns(lines, 600)
	if !ok {
		t.Fatal("columns not detected")
	}
	if len(groups) != 3 || len(groups[1]) != 10 || len(groups[2]) != 10 {
		t.Fatalf("groups = %d (%d/%d)", len(groups), len(groups[1]), len(groups[2]))
	}
	if !strings.HasPrefix(groups[1][0].text(), "left") || !strings.HasPrefix(groups[2][0].text(), "right") {
		t.Errorf("column order wrong: %q / %q", groups[1][0].text(), groups[2][0].text())
	}

	// A two-column key/value table is not prose.
	var form []pdfLine
	for i := 0; i < 10; i++ {
		form = append(form, line(700-float64(i)*12, 10, run(50, 40, "Key:"), run(320, 40, "value")))
	}
	if _, ok := readingColumns(form, 600); ok {
		t.Error("form split into reading columns")
	}
}

func TestTableAutoUsesHTMLOnlyForSpans(t *testing.T) {
	rects := []pdfRect{
		{Left: 72, Bottom: 640, Right: 200, Top: 660},
		{Left: 200, Bottom: 640, Right: 400, Top: 660},
		{Left: 72, Bottom: 600, Right: 200, Top: 640},
		{Left: 200, Bottom: 620, Right: 400, Top: 640},
		{Left: 200, Bottom: 600, Right: 400, Top: 620},
	}
	lines := []pdfLine{
		line(648, 10, run(77, 20, "Name"), run(207, 20, "Value")),
		line(632, 10, run(77, 30, "Merged"), run(207, 20, "One")),
		line(612, 10, run(207, 20, "Two")),
	}
	tab := buildGridTable(rects, lines, 10)
	if tab == nil {
		t.Fatal("no table")
	}
	if got := tab.markdown(TableAuto); !strings.HasPrefix(got, "<table>") {
		t.Errorf("auto with rowspan:\n%s", got)
	}
	plain := buildGridTable(rects[:2], lines[:1], 10)
	if plain != nil && strings.HasPrefix(plain.markdown(TableAuto), "<table>") {
		t.Error("auto used HTML without spans")
	}
}
