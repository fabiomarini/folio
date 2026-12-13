package folio

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
)

// builtTable is a table reconstructed from page-object rectangles. Spans let
// the HTML renderer preserve merged cells; the GFM renderer degrades them to
// empty cells.
type builtTable struct {
	Top, Bottom, Left, Right float64
	Rows, Cols, HeaderRows   int
	Cells                    []*tableCell
	spanAt                   [][]*tableCell
	XEdges, YEdges           []float64
	// blocks marks side-by-side boxes that are read cell by cell as
	// paragraphs rather than rendered as a table.
	blocks bool
}

type tableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Lines            []string
	Text             string
}

type cellLine struct {
	y    float64
	runs []pdfRun
}

// buildPageTables reconstructs the page's tables from ruling lines and cell
// rectangles. Ruled tables come first; a rectangle table is kept only where
// no ruled table already covers the area. Every table is pruned of rows and
// columns that carry no text, and dropped if what is left is not a grid.
func buildPageTables(pg *pdfPage, lines []pdfLine, body float64) []*builtTable {
	tables := buildLineTables(pg, lines, body)
	if rects := tableCandidateRects(pg.rects, pg.width, pg.height); len(rects) >= 2 {
		groups := groupRects(rects, math.Max(4, body*0.6))
		for _, group := range groups {
			if len(group) < 2 {
				continue
			}
			t := buildGridTable(group, lines, body)
			if t == nil {
				continue
			}
			overlaps := false
			for _, other := range tables {
				if tablesOverlap(t, other) {
					overlaps = true
					break
				}
			}
			if !overlaps {
				tables = append(tables, t)
			}
		}
	}
	out := tables[:0]
	for _, t := range tables {
		if t.blocks {
			if t.maxFilledPerRow() >= 2 {
				out = append(out, t)
			}
			continue
		}
		pruneEmpty(t)
		if t.Cols >= 2 && t.Rows >= 2 && t.maxFilledPerRow() >= 2 &&
			(t.headerText() > 0 || t.textRows() >= 2) {
			out = append(out, t)
		}
	}
	return sortTables(out)
}

func tablesOverlap(a, b *builtTable) bool {
	w := math.Min(a.Right, b.Right) - math.Max(a.Left, b.Left)
	h := math.Min(a.Top, b.Top) - math.Max(a.Bottom, b.Bottom)
	return w > 2 && h > 2
}

// contains reports whether the point (x, y) lies inside the table.
func (t *builtTable) contains(x, y float64) bool {
	return x >= t.Left-2 && x <= t.Right+2 && y >= t.Bottom-1 && y <= t.Top+1
}

func sortTables(tables []*builtTable) []*builtTable {
	sort.Slice(tables, func(i, j int) bool { return tables[i].Top > tables[j].Top })
	return tables
}

// tableCandidateRects removes backgrounds, tiny decoration and duplicate
// paths, then drops containing rectangles so cell rectangles win over frames.
func tableCandidateRects(rects []pdfRect, pageWidth, pageHeight float64) []pdfRect {
	var kept []pdfRect
	seen := map[string]bool{}
	for _, r := range rects {
		if r.Width() < 8 || r.Height() < 4 || r.Area() < 32 {
			continue
		}
		if pageWidth > 0 && pageHeight > 0 &&
			r.Width() > pageWidth*0.92 && r.Height() > pageHeight*0.92 {
			continue
		}
		key := fmt.Sprintf("%.1f,%.1f,%.1f,%.1f", r.Left, r.Bottom, r.Right, r.Top)
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, r)
	}
	// Word draws a shaded cell twice: the cell, and its text area inset by the
	// cell padding. The inset copy is not a cell; keeping it adds an edge a
	// few points from every real column edge.
	var cells []pdfRect
	for i, r := range kept {
		padding := false
		for j, other := range kept {
			if i != j && isPaddingInset(r, other) {
				padding = true
				break
			}
		}
		if !padding {
			cells = append(cells, r)
		}
	}
	// A background rectangle contains the actual cells. Drop it; a genuinely
	// merged cell contains no smaller cell rectangles, so it survives.
	out := make([]pdfRect, 0, len(cells))
	for i, r := range cells {
		parent := false
		for j, other := range cells {
			if i == j {
				continue
			}
			if containsRect(r, other) && r.Area() > other.Area()*1.2 {
				parent = true
				break
			}
		}
		if !parent {
			out = append(out, r)
		}
	}
	return out
}

// isPaddingInset reports whether inner sits inside outer with a small inset
// on every side (cell padding), or with only the left/right padding inset
// (per-line paragraph shading inside a taller cell).
func isPaddingInset(inner, outer pdfRect) bool {
	if !containsRect(outer, inner) {
		return false
	}
	l, r := inner.Left-outer.Left, outer.Right-inner.Right
	b, t := inner.Bottom-outer.Bottom, outer.Top-inner.Top
	const maxPad = 8.0
	if l < 0.6 || r < 0.6 || l > maxPad || r > maxPad || math.Abs(l-r) > 3 {
		return false
	}
	return b >= -0.6 && t >= -0.6
}

func containsRect(a, b pdfRect) bool {
	const tol = 0.6
	return a.Left <= b.Left+tol && a.Bottom <= b.Bottom+tol &&
		a.Right >= b.Right-tol && a.Top >= b.Top-tol
}

func groupRects(rects []pdfRect, gapTol float64) [][]pdfRect {
	n := len(rects)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if rectsTouch(rects[i], rects[j], gapTol) {
				union(i, j)
			}
		}
	}
	groups := map[int][]pdfRect{}
	for i, r := range rects {
		root := find(i)
		groups[root] = append(groups[root], r)
	}
	out := make([][]pdfRect, 0, len(groups))
	for _, g := range groups {
		out = append(out, g)
	}
	return out
}

func rectsTouch(a, b pdfRect, gapTol float64) bool {
	hOverlap := math.Min(a.Right, b.Right) - math.Max(a.Left, b.Left)
	vOverlap := math.Min(a.Top, b.Top) - math.Max(a.Bottom, b.Bottom)
	hGap := math.Max(a.Left, b.Left) - math.Min(a.Right, b.Right)
	vGap := math.Max(a.Bottom, b.Bottom) - math.Min(a.Top, b.Top)
	return (hOverlap > 1 && vGap <= gapTol) || (vOverlap > 1 && hGap <= gapTol)
}

func buildGridTable(rects []pdfRect, lines []pdfLine, body float64) *builtTable {
	var xs, ys []float64
	left, right := math.MaxFloat64, -math.MaxFloat64
	bottom, top := math.MaxFloat64, -math.MaxFloat64
	for _, r := range rects {
		xs = append(xs, r.Left, r.Right)
		ys = append(ys, r.Bottom, r.Top)
		left, right = math.Min(left, r.Left), math.Max(right, r.Right)
		bottom, top = math.Min(bottom, r.Bottom), math.Max(top, r.Top)
	}
	xEdges := clusterEdges(xs, 4.0)
	yEdges := clusterEdges(ys, 4.0)
	// Y edges run top-to-bottom for row indexing.
	reverseFloats(yEdges)
	if len(xEdges) < 3 || len(yEdges) < 3 {
		return nil
	}
	rows, cols := len(yEdges)-1, len(xEdges)-1
	spanAt := make([][]*tableCell, rows)
	for i := range spanAt {
		spanAt[i] = make([]*tableCell, cols)
	}
	occupied := make([][]bool, rows)
	for i := range occupied {
		occupied[i] = make([]bool, cols)
	}

	var candidates []*tableCell
	for _, r := range rects {
		c0 := nearestEdge(xEdges, r.Left)
		c1 := nearestEdge(xEdges, r.Right)
		r0 := nearestEdge(yEdges, r.Top)
		r1 := nearestEdge(yEdges, r.Bottom)
		if c0 < 0 || c1 < 0 || r0 < 0 || r1 < 0 || c1 <= c0 || r1 <= r0 {
			continue
		}
		candidates = append(candidates, &tableCell{
			Row: r0, Col: c0, RowSpan: r1 - r0, ColSpan: c1 - c0,
		})
	}
	// Smaller rectangles are the real cells; a larger parent that slipped
	// through cannot overwrite them.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].RowSpan*candidates[i].ColSpan <
			candidates[j].RowSpan*candidates[j].ColSpan
	})
	var cells []*tableCell
	for _, cell := range candidates {
		overlap := false
		for r := cell.Row; r < cell.Row+cell.RowSpan; r++ {
			for c := cell.Col; c < cell.Col+cell.ColSpan; c++ {
				if occupied[r][c] {
					overlap = true
				}
			}
		}
		if overlap {
			continue
		}
		for r := cell.Row; r < cell.Row+cell.RowSpan; r++ {
			for c := cell.Col; c < cell.Col+cell.ColSpan; c++ {
				occupied[r][c] = true
				spanAt[r][c] = cell
			}
		}
		cells = append(cells, cell)
	}
	if len(cells) == 0 {
		return nil
	}
	headerRows := 1
	for _, cell := range cells {
		if cell.Row == 0 && cell.RowSpan > headerRows {
			headerRows = cell.RowSpan
		}
	}
	if headerRows >= rows {
		return nil
	}

	t := &builtTable{
		Top: top, Bottom: bottom, Left: left, Right: right,
		Rows: rows, Cols: cols, HeaderRows: headerRows,
		Cells: cells, spanAt: spanAt, XEdges: xEdges, YEdges: yEdges,
	}
	splitWideCells(t, lines, body)
	if !fillTableText(t, lines, body) {
		return nil
	}
	return t
}

// splitWideCells breaks a merged cell when it contains runs separated by a
// large horizontal gap and those runs land in different global columns. This
// keeps a wide label like "Ufficio ..." together while separating an unrelated
// field (for example a barcode) that happens to share a merged rectangle row.
func splitWideCells(t *builtTable, lines []pdfLine, body float64) {
	if t == nil || len(t.XEdges) < 3 {
		return
	}
	rows := map[int][]pdfLine{}
	for _, line := range lines {
		r := rowForY(t.YEdges, lineMid(line))
		if r >= 0 {
			rows[r] = append(rows[r], line)
		}
	}
	gapLimit := math.Max(24, body*2.5)
	for r := 0; r < t.Rows; r++ {
		for c := 0; c < t.Cols; c++ {
			cell := t.spanAt[r][c]
			if cell == nil || cell.Row != r || cell.Col != c || cell.ColSpan <= 1 {
				continue
			}
			var runs []pdfRun
			left := t.XEdges[cell.Col]
			right := t.XEdges[cell.Col+cell.ColSpan]
			for _, line := range rows[r] {
				for _, run := range line.runs {
					if run.x >= left-1 && run.x < right {
						runs = append(runs, run)
					}
				}
			}
			if len(runs) < 2 {
				continue
			}
			sort.SliceStable(runs, func(i, j int) bool { return runs[i].x < runs[j].x })
			var splitCols []int
			lastEnd := runs[0].x + runs[0].w
			lastCol := colForX(t.XEdges, runs[0].x)
			for _, run := range runs[1:] {
				col := colForX(t.XEdges, run.x)
				if run.x-lastEnd > gapLimit && col > lastCol && col > cell.Col && col < cell.Col+cell.ColSpan {
					splitCols = append(splitCols, col)
					lastCol = col
				}
				if run.x+run.w > lastEnd {
					lastEnd = run.x + run.w
				}
			}
			if len(splitCols) == 0 {
				continue
			}
			bounds := append([]int{cell.Col}, splitCols...)
			bounds = append(bounds, cell.Col+cell.ColSpan)
			for i := 0; i+1 < len(bounds); i++ {
				c0, c1 := bounds[i], bounds[i+1]
				if c1 <= c0 {
					continue
				}
				sub := &tableCell{Row: r, Col: c0, RowSpan: 1, ColSpan: c1 - c0}
				for cc := c0; cc < c1; cc++ {
					t.spanAt[r][cc] = sub
				}
			}
		}
	}
	// Rebuild the unique cell list from the updated span map.
	var cells []*tableCell
	seen := map[*tableCell]bool{}
	for r := 0; r < t.Rows; r++ {
		for c := 0; c < t.Cols; c++ {
			cell := t.spanAt[r][c]
			if cell != nil && cell.Row == r && cell.Col == c && !seen[cell] {
				seen[cell] = true
				cells = append(cells, cell)
			}
		}
	}
	t.Cells = cells
}

// fillTableText assigns line fragments to the table's cells. Body-row runs may
// be split at word boundaries when they cross a cell edge; header runs are kept
// whole because header words are often wider than their columns.
func fillTableText(t *builtTable, lines []pdfLine, body float64) bool {
	cellLines := map[*tableCell][]cellLine{}
	assigned := 0
	for _, line := range lines {
		mid := lineMid(line)
		if mid > t.Top+1 || mid < t.Bottom-1 {
			continue
		}
		row := rowForY(t.YEdges, mid)
		if row < 0 {
			continue
		}
		buckets := map[*tableCell][]pdfRun{}
		for _, run := range line.runs {
			if !t.contains(runMid(run), mid) {
				// Text beside the table (a barcode caption, a side note) is
				// not part of any cell; the renderer keeps it as a paragraph.
				continue
			}
			frags := []pdfRun{run}
			if row >= t.HeaderRows {
				frags = splitRunAtCells(run, t.XEdges, t.spanAt[row])
			}
			for _, frag := range frags {
				c := colForX(t.XEdges, frag.x)
				if c < 0 {
					continue
				}
				cell := t.spanAt[row][c]
				if cell == nil {
					continue
				}
				buckets[cell] = append(buckets[cell], frag)
			}
		}
		for cell, runs := range buckets {
			cellLines[cell] = append(cellLines[cell], cellLine{y: line.y, runs: runs})
			assigned++
		}
	}
	if assigned == 0 {
		return false
	}
	for _, cell := range t.Cells {
		frags := cellLines[cell]
		sort.SliceStable(frags, func(i, j int) bool { return frags[i].y > frags[j].y })
		var parts []string
		for _, frag := range frags {
			if text := runsText(frag.runs); text != "" {
				parts = append(parts, text)
			}
		}
		cell.Lines = parts
		cell.Text = joinCellLines(parts)
	}
	return true
}

func hasVNear(lines []pdfVLine, x, tol float64) bool {
	for _, v := range lines {
		if math.Abs(v.X-x) <= tol {
			return true
		}
	}
	return false
}

func hasHNear(lines []pdfHLine, y, tol float64) bool {
	for _, h := range lines {
		if math.Abs(h.Y-y) <= tol {
			return true
		}
	}
	return false
}

func clusterEdges(values []float64, tol float64) []float64 {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	var out []float64
	start, sum, n := values[0], 0.0, 0
	flush := func() {
		if n > 0 {
			out = append(out, sum/float64(n))
		}
	}
	for _, v := range values {
		if v-start > tol {
			flush()
			start, sum, n = v, 0, 0
		}
		sum += v
		n++
	}
	flush()
	return out
}

func reverseFloats(v []float64) {
	for i, j := 0, len(v)-1; i < j; i, j = i+1, j-1 {
		v[i], v[j] = v[j], v[i]
	}
}

func nearestEdge(edges []float64, v float64) int {
	best, bestDist := -1, 2.5
	for i, e := range edges {
		if d := math.Abs(e - v); d <= bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

// rowForY returns the row band containing y (a line's vertical centre), or -1
// when y is outside the table. There is deliberately no nearest-row fallback:
// a caption just above the table is not part of its first row.
func rowForY(yEdges []float64, y float64) int {
	for i := 0; i+1 < len(yEdges); i++ {
		if y <= yEdges[i]+1 && y >= yEdges[i+1]-1 {
			return i
		}
	}
	return -1
}

func colForX(xEdges []float64, x float64) int {
	for i := 0; i+1 < len(xEdges); i++ {
		// Half-open bands: a run starting on a column boundary belongs to the
		// column to its right, not the one it just left.
		if x >= xEdges[i]-0.5 && x < xEdges[i+1] {
			return i
		}
	}
	best, bestDist := -1, 8.0
	for i := 0; i+1 < len(xEdges); i++ {
		dist := 0.0
		switch {
		case x < xEdges[i]:
			dist = xEdges[i] - x
		case x > xEdges[i+1]:
			dist = x - xEdges[i+1]
		}
		if dist < bestDist {
			best, bestDist = i, dist
		}
	}
	return best
}

// splitRunAtCells splits a run when its glyphs move into a different cell and
// the transition falls on a word boundary. A word that merely overflows a
// narrow column stays in its starting cell rather than being cut in half.
func splitRunAtCells(run pdfRun, xEdges []float64, rowCells []*tableCell) []pdfRun {
	if len(run.glyphs) < 2 {
		return []pdfRun{run}
	}
	cellAt := func(g pdfGlyph) *tableCell {
		c := colForX(xEdges, g.x)
		if c < 0 || c >= len(rowCells) {
			return nil
		}
		return rowCells[c]
	}
	var out []pdfRun
	var prev pdfGlyph
	havePrev := false
	var cur *pdfRun
	var curCell *tableCell
	for _, g := range run.glyphs {
		cell := cellAt(g)
		split := false
		if cur != nil && cell != nil && cell != curCell && havePrev {
			wordBoundary := strings.TrimSpace(prev.text) == "" ||
				strings.TrimSpace(g.text) == "" ||
				g.x-(prev.x+prev.w) > math.Max(1.5, g.size*0.25)
			split = wordBoundary
		}
		if cur == nil || split {
			frag := pdfRun{
				text: g.text, font: run.font, size: run.size,
				x: g.x, w: g.w, bold: run.bold, italic: run.italic, obj: run.obj,
			}
			out = append(out, frag)
			cur = &out[len(out)-1]
			curCell = cell
		} else {
			cur.text += g.text
			cur.w = g.x + g.w - cur.x
		}
		prev, havePrev = g, true
	}
	return out
}

func joinCellLines(parts []string) string {
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		if b.Len() > 0 {
			if strings.HasSuffix(b.String(), "-") {
				// keep the hyphen, no space
			} else {
				b.WriteString(" ")
			}
		}
		b.WriteString(part)
	}
	return b.String()
}

func (t *builtTable) markdown(mode TableMode) string {
	if t.blocks {
		var parts []string
		for _, cell := range t.Cells {
			if text := joinParagraph(cell.Lines); strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	if mode == TableHTML || (mode == TableAuto && t.hasTextSpans()) {
		return t.html()
	}
	return t.gfm()
}

// hasTextSpans reports a body cell with text that spans rows or columns:
// the structure GFM cannot express.
func (t *builtTable) hasTextSpans() bool {
	for _, c := range t.Cells {
		if c.Row >= t.HeaderRows && (c.RowSpan > 1 || c.ColSpan > 1) && strings.TrimSpace(c.Text) != "" {
			return true
		}
	}
	return false
}

func (t *builtTable) gfm() string {
	var b strings.Builder
	b.WriteString("|")
	for c := 0; c < t.Cols; c++ {
		b.WriteString(" " + gfmCell(t.headerForCol(c)) + " |")
	}
	b.WriteString("\n|")
	for c := 0; c < t.Cols; c++ {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for r := t.HeaderRows; r < t.Rows; r++ {
		b.WriteString("|")
		for c := 0; c < t.Cols; c++ {
			cell := t.spanAt[r][c]
			text := ""
			if cell != nil && cell.Row == r && cell.Col == c {
				text = cell.Text
			}
			b.WriteString(" " + gfmCell(text) + " |")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (t *builtTable) html() string {
	var b strings.Builder
	b.WriteString("<table>\n")
	if t.HeaderRows > 0 {
		b.WriteString("<thead>\n")
		for r := 0; r < t.HeaderRows; r++ {
			b.WriteString("<tr>")
			for c := 0; c < t.Cols; c++ {
				cell := t.spanAt[r][c]
				if cell == nil || cell.Row != r || cell.Col != c {
					continue
				}
				fmt.Fprintf(&b, "<th%s>%s</th>", spanAttrs(cell), htmlCell(cell))
			}
			b.WriteString("</tr>\n")
		}
		b.WriteString("</thead>\n")
	}
	b.WriteString("<tbody>\n")
	for r := t.HeaderRows; r < t.Rows; r++ {
		b.WriteString("<tr>")
		for c := 0; c < t.Cols; c++ {
			cell := t.spanAt[r][c]
			if cell == nil || cell.Row != r || cell.Col != c {
				continue
			}
			fmt.Fprintf(&b, "<td%s>%s</td>", spanAttrs(cell), htmlCell(cell))
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody>\n</table>")
	return b.String()
}

func (t *builtTable) headerForCol(col int) string {
	var parts []string
	seen := map[string]bool{}
	for r := 0; r < t.HeaderRows; r++ {
		cell := t.spanAt[r][col]
		if cell == nil {
			continue
		}
		if cell.Col != col || cell.Text == "" || seen[cell.Text] {
			continue
		}
		seen[cell.Text] = true
		parts = append(parts, cell.Text)
	}
	return strings.Join(parts, " ")
}

func spanAttrs(cell *tableCell) string {
	var b strings.Builder
	if cell.RowSpan > 1 {
		fmt.Fprintf(&b, ` rowspan="%d"`, cell.RowSpan)
	}
	if cell.ColSpan > 1 {
		fmt.Fprintf(&b, ` colspan="%d"`, cell.ColSpan)
	}
	return b.String()
}

func gfmCell(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	return strings.ReplaceAll(text, "|", `\|`)
}

func htmlCell(cell *tableCell) string {
	if len(cell.Lines) == 0 {
		return html.EscapeString(strings.Join(strings.Fields(cell.Text), " "))
	}
	allItems := true
	for _, line := range cell.Lines {
		if _, ok := listItem(line); !ok {
			allItems = false
			break
		}
	}
	if allItems {
		var b strings.Builder
		b.WriteString("<ul>")
		for _, line := range cell.Lines {
			item, _ := listItem(line)
			item = strings.TrimSpace(strings.TrimPrefix(item, "- "))
			b.WriteString("<li>" + html.EscapeString(item) + "</li>")
		}
		b.WriteString("</ul>")
		return b.String()
	}
	var parts []string
	for _, line := range cell.Lines {
		if strings.TrimSpace(line) != "" {
			parts = append(parts, html.EscapeString(line))
		}
	}
	return strings.Join(parts, "<br>")
}

// pruneEmpty removes body rows and columns in which no cell with text starts.
// Spacer rows, padding slivers and border artefacts become all-empty rows or
// columns; GFM would print them as "|  |" noise. Spans are shrunk to match,
// so HTML rowspan/colspan stay consistent.
func pruneEmpty(t *builtTable) {
	if t == nil || t.Rows == 0 || t.Cols == 0 {
		return
	}
	keepRow := make([]bool, t.Rows)
	keepCol := make([]bool, t.Cols)
	for r := 0; r < t.HeaderRows && r < t.Rows; r++ {
		keepRow[r] = true
	}
	for _, c := range t.Cells {
		if strings.TrimSpace(c.Text) != "" {
			keepRow[c.Row] = true
			keepCol[c.Col] = true
		}
	}
	// A blank form (header over empty ruled rows) is still a table: keep one
	// empty body row so it renders.
	bodyKept := false
	for r := t.HeaderRows; r < t.Rows; r++ {
		bodyKept = bodyKept || keepRow[r]
	}
	if !bodyKept && t.HeaderRows < t.Rows {
		keepRow[t.HeaderRows] = true
	}
	rowMap, rows := remapKeep(keepRow)
	colMap, cols := remapKeep(keepCol)
	if rows == t.Rows && cols == t.Cols {
		return
	}
	spanAt := make([][]*tableCell, rows)
	for r := range spanAt {
		spanAt[r] = make([]*tableCell, cols)
	}
	var cells []*tableCell
	for _, c := range t.Cells {
		r0, r1 := rowMap[c.Row], rowMap[c.Row+c.RowSpan]
		c0, c1 := colMap[c.Col], colMap[c.Col+c.ColSpan]
		if r1 <= r0 || c1 <= c0 {
			continue // the cell lived only in removed rows or columns
		}
		c.Row, c.RowSpan, c.Col, c.ColSpan = r0, r1-r0, c0, c1-c0
		for r := r0; r < r1; r++ {
			for cc := c0; cc < c1; cc++ {
				if spanAt[r][cc] == nil {
					spanAt[r][cc] = c
				}
			}
		}
		cells = append(cells, c)
	}
	// A cell that shared its first kept row/column with a wider neighbour is
	// no longer an anchor; drop it so every grid slot has one owner.
	owned := cells[:0]
	for _, c := range cells {
		if spanAt[c.Row][c.Col] == c {
			owned = append(owned, c)
		}
	}
	var xEdges []float64
	for i, keep := range keepCol {
		if keep {
			xEdges = append(xEdges, t.XEdges[i])
		}
	}
	xEdges = append(xEdges, t.XEdges[len(t.XEdges)-1])
	var yEdges []float64
	for i, keep := range keepRow {
		if keep {
			yEdges = append(yEdges, t.YEdges[i])
		}
	}
	yEdges = append(yEdges, t.YEdges[len(t.YEdges)-1])
	headerRows := rowMap[t.HeaderRows]
	if headerRows < 1 {
		headerRows = 1
	}
	t.Rows, t.Cols, t.Cells, t.spanAt = rows, cols, owned, spanAt
	t.XEdges, t.YEdges, t.HeaderRows = xEdges, yEdges, headerRows
}

// remapKeep maps each old boundary index 0..len(keep) to its new index.
func remapKeep(keep []bool) ([]int, int) {
	m := make([]int, len(keep)+1)
	n := 0
	for i, k := range keep {
		m[i] = n
		if k {
			n++
		}
	}
	m[len(keep)] = n
	return m, n
}

// maxFilledPerRow is the largest number of text cells anchored in one row. A
// grid in which no row has two text cells is a stack of labelled boxes
// (shaded headings, totals), not a table.
func (t *builtTable) maxFilledPerRow() int {
	counts := make([]int, t.Rows)
	best := 0
	for _, c := range t.Cells {
		if strings.TrimSpace(c.Text) != "" {
			counts[c.Row]++
			if counts[c.Row] > best {
				best = counts[c.Row]
			}
		}
	}
	return best
}

// textRows counts rows that anchor at least one text cell. A figure's vector
// cells carry a single line of caption text spread across many columns; that
// is one row, not a table of data. A real table has a header and body rows.
func (t *builtTable) textRows() int {
	seen := make([]bool, t.Rows)
	for _, c := range t.Cells {
		if strings.TrimSpace(c.Text) != "" && c.Row < t.Rows {
			seen[c.Row] = true
		}
	}
	n := 0
	for _, ok := range seen {
		if ok {
			n++
		}
	}
	return n
}

// headerText counts the header's text cells.
func (t *builtTable) headerText() int {
	n := 0
	for _, c := range t.Cells {
		if c.Row < t.HeaderRows && strings.TrimSpace(c.Text) != "" {
			n++
		}
	}
	return n
}
