package folio

import (
	"html"
	"math"
	"regexp"
	"sort"
	"strings"
)

// Borderless ("stream") table detection. A text table has no rules; its
// columns are the whitespace gutters that run down every row. The detector
// grows a block line by line from a header candidate:
//
//   - each line is split into chunks at gaps wider than a column gap (scaled
//     with the font size), and the chunks must fall into the block's columns
//     without spanning a gutter (alignChunks). A line that bridges a gutter is
//     prose and ends the block;
//   - a ruled box border (a barrier) between two lines ends the block;
//   - rows start where the anchor column (the column most lines use) has
//     text; a line without anchor text continues the current row's cells,
//     unless a row-sized vertical gap separates it.
//
// A false positive is worse than a missed table, so the result must have at
// least three rows with two or more filled cells (two inside a ruled box),
// and two-column prose (long lines that fill their column) is rejected.

const (
	// columnGap is the smallest gap, in points, that separates two cells.
	// It grows with the font size (columnGapFor).
	columnGap = 7.0
	// minTableRows is how many rows with two or more filled cells a text
	// table needs, header included.
	minTableRows = 3
)

func columnGapFor(size float64) float64 {
	return math.Max(columnGap, size*1.1)
}

type pdfCell struct {
	text string
	x    float64
	end  float64
	runs []pdfRun
}

// cellsOf splits a line into cells at column-sized gaps. A single text object
// can span several columns (a header set as one justified run), so a run is
// first split at its internal word gaps.
func cellsOf(line pdfLine) []pdfCell {
	gap := columnGapFor(line.size)
	var cells []pdfCell
	var cur []pdfRun
	flush := func() {
		if len(cur) == 0 {
			return
		}
		last := cur[len(cur)-1]
		cells = append(cells, pdfCell{text: runsText(cur), x: cur[0].x, end: last.x + last.w, runs: cur})
		cur = nil
	}
	for _, run := range line.runs {
		for _, sub := range splitRunGaps(run, gap) {
			if strings.TrimSpace(sub.text) == "" {
				// A space glyph is a word separator, not a cell: keep it with
				// the text it follows.
				if len(cur) > 0 {
					cur = append(cur, sub)
				}
				continue
			}
			if len(cur) > 0 {
				end := 0.0
				for _, r := range cur {
					if strings.TrimSpace(r.text) != "" {
						end = math.Max(end, r.x+r.w)
					}
				}
				if sub.x-end > gap {
					flush()
				}
			}
			cur = append(cur, sub)
		}
	}
	flush()
	// Drop trailing whitespace-only width from the cell ends.
	for i := range cells {
		cells[i].text = strings.TrimSpace(cells[i].text)
	}
	return cells
}

// splitRunGaps cuts a run where a word gap is wide enough to be a column
// gutter. Glyph positions survive coalescing, so a run that holds a whole
// table header can still be split into its columns.
func splitRunGaps(run pdfRun, gap float64) []pdfRun {
	if len(run.glyphs) < 2 {
		return []pdfRun{run}
	}
	var out []pdfRun
	cur := pdfRun{font: run.font, size: run.size, bold: run.bold, italic: run.italic, obj: run.obj}
	flush := func() {
		for len(cur.glyphs) > 0 && strings.TrimSpace(cur.glyphs[len(cur.glyphs)-1].text) == "" {
			cur.glyphs = cur.glyphs[:len(cur.glyphs)-1]
		}
		if len(cur.glyphs) == 0 {
			return
		}
		cur.x = cur.glyphs[0].x
		last := cur.glyphs[len(cur.glyphs)-1]
		cur.w = last.x + last.w - cur.x
		cur.text = glyphsText(cur.glyphs)
		out = append(out, cur)
		cur = pdfRun{font: run.font, size: run.size, bold: run.bold, italic: run.italic, obj: run.obj}
	}
	for _, g := range run.glyphs {
		if strings.TrimSpace(g.text) != "" && len(cur.glyphs) > 0 {
			var prev *pdfGlyph
			for k := len(cur.glyphs) - 1; k >= 0; k-- {
				if strings.TrimSpace(cur.glyphs[k].text) != "" {
					prev = &cur.glyphs[k]
					break
				}
			}
			if prev != nil && g.x-(prev.x+prev.ink) > gap {
				flush()
			}
		}
		cur.glyphs = append(cur.glyphs, g)
	}
	flush()
	if len(out) == 1 {
		return []pdfRun{run}
	}
	return out
}

// glyphsText joins a glyph sequence, inserting the spaces the layout omitted.
func glyphsText(glyphs []pdfGlyph) string {
	var b strings.Builder
	for i, g := range glyphs {
		if i > 0 {
			prev := glyphs[i-1]
			ink := prev.ink
			if ink <= 0 {
				ink = prev.w
			}
			if ink > 0 && g.x-(prev.x+ink) > wordGap &&
				!strings.HasSuffix(b.String(), " ") && !strings.HasPrefix(g.text, " ") {
				b.WriteString(" ")
			}
		}
		b.WriteString(g.text)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func nonEmpty(cells []string) int {
	n := 0
	for _, cell := range cells {
		if cell != "" {
			n++
		}
	}
	return n
}

// shortCells reports whether every filled cell is a short label. A header
// continuation ("Operations") is a label; a body row whose only cell is a long
// description is not.
func shortCells(cells []string, limit int) bool {
	for _, c := range cells {
		if len([]rune(c)) > limit {
			return false
		}
	}
	return true
}

// sectionNumber matches a numbered heading's number: "1", "2.1", "(3)", "4.".
var sectionNumber = regexp.MustCompile(`^\(?\d+(\.\d+)*[.)]?$`)

// textTableLine is a line that contributes cells to a text-only table.
type textTableLine struct {
	line  pdfLine
	cells []pdfCell
}

// tableAt detects a borderless table starting at lines[start] and returns its
// markdown and the number of lines consumed. barriers are box borders: rules
// that are part of a ruled frame.
func tableAt(lines []pdfLine, start int, body float64, mode TableMode, barriers []pdfHLine) (string, int, bool) {
	if start+1 >= len(lines) {
		return "", 0, false
	}
	header := cellsOf(lines[start])
	if len(header) < 2 {
		return "", 0, false
	}
	// A prose line with one wide gap is not a table header. Real table labels
	// are short; a long sentence in the header means the heuristic has
	// latched onto an indented paragraph or an answer block.
	total := 0
	for _, cell := range header {
		n := len([]rune(cell.text))
		if n > 60 {
			return "", 0, false
		}
		total += n
	}
	if total > 120 {
		return "", 0, false
	}
	// "1  DEFINITIONS" / "2.1  Scope": a numbered heading with a hanging
	// indent, not a two-column header. So is a list marker.
	if sectionNumber.MatchString(header[0].text) || isBulletText(header[0].text) {
		return "", 0, false
	}
	if _, isItem := listItem(lines[start].text()); isItem {
		return "", 0, false
	}

	cols := make([]interval, len(header))
	for i, c := range header {
		cols[i] = interval{c.x, c.end}
	}
	collected := []textTableLine{{line: lines[start], cells: header}}
	used := 1
	for i := start + 1; i < len(lines); i++ {
		line := lines[i]
		if line.size >= body*1.15 && line.size > lines[start].size*1.1 {
			break
		}
		if _, isItem := listItem(line.text()); isItem {
			break
		}
		if math.Abs(lines[i-1].y-line.y) > body*3.0 {
			break
		}
		if barrierBetween(barriers, lines[i-1], line, cols[0].a, cols[len(cols)-1].b) {
			break
		}
		cells := cellsOf(line)
		// Cells of one visual row whose baselines differ by a point or two
		// (mixed fonts, a raised field) arrive as separate lines: rejoin them
		// so the row does not shift.
		if prev := &collected[len(collected)-1]; len(cells) > 0 && len(collected) > 1 &&
			prev.line.y-line.y <= math.Max(2.5, line.size*0.3) && !cellsOverlap(prev.cells, cells) {
			prev.cells = append(prev.cells, cells...)
			sort.Slice(prev.cells, func(a, b int) bool { return prev.cells[a].x < prev.cells[b].x })
			prev.line.runs = append(append([]pdfRun(nil), prev.line.runs...), line.runs...)
			sort.SliceStable(prev.line.runs, func(a, b int) bool { return prev.line.runs[a].x < prev.line.runs[b].x })
			used = i - start + 1
			continue
		}
		if len(cells) == 0 {
			// A blank spacer row between rows; stay in the table if the next
			// line is close.
			if i+1 < len(lines) && math.Abs(line.y-lines[i+1].y) <= body*3.0 {
				used++
				continue
			}
			break
		}
		chunks := make([]interval, len(cells))
		for k, c := range cells {
			chunks[k] = interval{c.x, c.end}
		}
		if len(cells) == 1 {
			// A one-cell line continues a cell only inside one column; a
			// line that bridges a gutter or starts outside every column is
			// the paragraph after the table.
			hit := -1
			for k, c := range cols {
				if chunks[0].a < c.b+2 && chunks[0].b > c.a-2 {
					if hit >= 0 {
						hit = -2
						break
					}
					hit = k
				}
			}
			if hit < 0 {
				break
			}
		} else {
			merged, ok := alignChunks(cols, chunks)
			if !ok {
				// A long value can overhang its column into the next one
				// (a right-aligned number, a superscript). Once the table is
				// established, keep the row instead of ending the table;
				// column assignment is by cell centre anyway.
				if len(collected) >= 4 {
					merged, ok = alignChunksLoose(cols, chunks)
				}
			}
			if !ok {
				break
			}
			cols = merged
		}
		collected = append(collected, textTableLine{line: line, cells: cells})
		used = i - start + 1
	}
	if len(collected) < 2 || len(cols) < 2 {
		return "", 0, false
	}
	if looksLikeProseColumns(collected, cols) {
		return "", 0, false
	}

	cols = refineColumns(collected, cols)

	// Cells and rows.
	assigned := make([][]string, len(collected))
	for k, tl := range collected {
		assigned[k] = assignRuns(tl, cols)
	}
	anchor := anchorColumn(assigned)
	pitch := typicalPitch(collected)

	// A header can wrap onto a second line under one of its columns
	// ("Sequential" / "Operations"). Merge such a line into the header row
	// instead of starting the body with it.
	headerRows := 1
	for headerRows < len(assigned) {
		cells := assigned[headerRows]
		if nonEmpty(cells) == 0 {
			headerRows++
			continue
		}
		if cells[anchor] != "" || nonEmpty(cells) > 2 || headerRows > 2 || !shortCells(cells, 24) {
			break
		}
		for i, v := range cells {
			if v != "" {
				assigned[0][i] = joinCell(assigned[0][i], v)
			}
		}
		headerRows++
	}

	rows := [][]string{assigned[0]}
	cur := make([]string, len(cols))
	curHas := false
	lastY := collected[headerRows-1].line.y
	for k := headerRows; k < len(collected); k++ {
		cells := assigned[k]
		filled := nonEmpty(cells)
		if filled == 0 {
			continue
		}
		y := collected[k].line.y
		gap := lastY - y
		newRow := !curHas
		switch {
		case gap > pitch*1.45:
			newRow = true
		case cells[anchor] != "":
			// Anchor text starts a row, unless it is the anchor cell itself
			// wrapping (lowercase continuation, nothing else on the line).
			wrap := filled == 1 && curHas && cur[anchor] != "" &&
				(startsLower(cells[anchor]) || strings.HasSuffix(cur[anchor], "-"))
			newRow = !wrap
		}
		if newRow && curHas {
			rows = append(rows, cur)
			cur = make([]string, len(cols))
		}
		for index, cell := range cells {
			if cell != "" {
				cur[index] = joinCell(cur[index], cell)
			}
		}
		curHas = true
		lastY = y
	}
	if curHas {
		rows = append(rows, cur)
	}

	need := minTableRows
	if barrierAbove(barriers, collected[0].line, cols[0].a, cols[len(cols)-1].b, body) {
		// Inside a ruled box the frame is evidence enough for a header and
		// one row (a form field group).
		need = 2
	}
	strong := 0
	for _, row := range rows {
		if nonEmpty(row) >= 2 {
			strong++
		}
	}
	if len(rows) < 2 || strong < need {
		return "", 0, false
	}
	return formatTableMode(rows, mode), used, true
}

func cellsOverlap(a, b []pdfCell) bool {
	for _, x := range a {
		for _, y := range b {
			if x.x < y.end && y.x < x.end {
				return true
			}
		}
	}
	return false
}

// refineColumns splits a column at a whitespace river: an x-range inside the
// column that no run of any line covers, with text on both sides of it on
// most of the column's lines ("Pos." | "No.", "Quantity" | "Unit"). Gaps
// between narrow columns are often smaller than a column gap, so the chunk
// pass leaves them joined.
func refineColumns(lines []textTableLine, cols []interval) []interval {
	out := append([]interval(nil), cols...)
	for i := 0; i < len(out) && len(out) < 16; i++ {
		col := out[i]
		var runs [][]pdfRun // per line, the runs in this column
		size := 0.0
		for _, tl := range lines {
			var rs []pdfRun
			for _, r := range tl.line.runs {
				if strings.TrimSpace(r.text) == "" {
					continue
				}
				if m := runMid(r); m >= col.a-1 && m <= col.b+1 {
					rs = append(rs, r)
					size = math.Max(size, r.size)
				}
			}
			if len(rs) > 0 {
				runs = append(runs, rs)
			}
		}
		if len(runs) < 3 {
			continue
		}
		minGap := math.Max(4, size*0.6)
		// Uncovered x-ranges at 0.5pt resolution.
		n := int((col.b-col.a)/0.5) + 1
		if n < 4 {
			continue
		}
		covered := make([]bool, n)
		for _, rs := range runs {
			for _, r := range rs {
				a := int((r.x - col.a) / 0.5)
				b := int((r.x + r.w - col.a) / 0.5)
				for k := max(a, 0); k <= b && k < n; k++ {
					covered[k] = true
				}
			}
		}
		bestA, bestB := -1.0, -1.0
		for k := 0; k < n; {
			if covered[k] {
				k++
				continue
			}
			j := k
			for j < n && !covered[j] {
				j++
			}
			a, b := col.a+float64(k)*0.5, col.a+float64(j)*0.5
			if k > 0 && j < n && b-a >= minGap && b-a > bestB-bestA {
				// Text on both sides on most lines of the column.
				left, right := 0, 0
				for _, rs := range runs {
					hasL, hasR := false, false
					for _, r := range rs {
						if r.x+r.w <= a+0.5 {
							hasL = true
						}
						if r.x >= b-0.5 {
							hasR = true
						}
					}
					if hasL {
						left++
					}
					if hasR {
						right++
					}
				}
				need := int(math.Ceil(float64(len(runs)) * 0.6))
				if left >= need && right >= need && left >= 3 && right >= 3 {
					bestA, bestB = a, b
				}
			}
			k = j
		}
		if bestA < 0 {
			continue
		}
		split := []interval{{col.a, bestA}, {bestB, col.b}}
		out = append(out[:i], append(split, out[i+1:]...)...)
		i-- // the left half may split again
	}
	return out
}

// assignRuns places each visual cell in a column. A cell is kept whole unless
// it holds two labels separated by a real gutter (Pos. | No.), in which case
// its runs are assigned one by one. Keeping a value whole stops an overhanging
// number ("3.3 · 1018") from being cut in two and spilled into the next column.
func assignRuns(tl textTableLine, cols []interval) []string {
	out := make([]string, len(cols))
	colFor := func(x float64) int {
		best, bestDist := 0, math.MaxFloat64
		for i, c := range cols {
			d := 0.0
			switch {
			case x < c.a:
				d = c.a - x
			case x > c.b:
				d = x - c.b
			}
			if d < bestDist {
				best, bestDist = i, d
			}
		}
		return best
	}
	for _, cell := range tl.cells {
		split := false
		if len(cell.runs) > 1 {
			limit := math.Max(4.5, tl.line.size*0.55)
			for i := 1; i < len(cell.runs); i++ {
				prev := cell.runs[i-1]
				if cell.runs[i].x-(prev.x+prev.w) > limit {
					split = true
					break
				}
			}
		}
		if !split {
			out[colFor(cell.x)] = joinCell(out[colFor(cell.x)], cell.text)
			continue
		}
		for _, r := range cell.runs {
			if strings.TrimSpace(r.text) == "" {
				continue
			}
			c := colFor(runMid(r))
			out[c] = joinCell(out[c], r.text)
		}
	}
	return out
}

// anchorColumn is the key column whose cell starts each row: the leftmost
// column filled on at least half of the lines that fill two or more cells.
// Lines with a single cell are mostly wrapped continuations and say nothing
// about where rows start.
func anchorColumn(rows [][]string) int {
	if len(rows) < 2 {
		return 0
	}
	counts := make([]int, len(rows[0]))
	multi := 0
	for _, row := range rows[1:] {
		if nonEmpty(row) < 2 {
			continue
		}
		multi++
		for i, c := range row {
			if c != "" {
				counts[i]++
			}
		}
	}
	if multi == 0 {
		return 0
	}
	for i, n := range counts {
		if float64(n) >= float64(multi)*0.5 {
			return i
		}
	}
	return 0
}

// typicalPitch is the smallest common distance between consecutive lines:
// the leading inside a wrapped cell.
func typicalPitch(lines []textTableLine) float64 {
	var gaps []float64
	for i := 1; i < len(lines); i++ {
		if g := lines[i-1].line.y - lines[i].line.y; g > 0.5 {
			gaps = append(gaps, g)
		}
	}
	if len(gaps) == 0 {
		return 12
	}
	sort.Float64s(gaps)
	return gaps[len(gaps)/4]
}

// looksLikeProseColumns rejects two-column running text: long chunks that
// run to the right edge of their column on most lines.
func looksLikeProseColumns(lines []textTableLine, cols []interval) bool {
	long, filling, cells := 0, 0, 0
	for _, tl := range lines {
		for _, c := range tl.cells {
			cells++
			// Running text: a long chunk of several words. A fill-in field
			// ("CF ________") is long but not prose.
			if len([]rune(c.text)) >= 35 && len(strings.Fields(c.text)) >= 5 {
				long++
			}
			for _, col := range cols {
				if c.x >= col.a-2 && c.end <= col.b+2 && col.b-c.end <= (col.b-col.a)*0.12 {
					filling++
					break
				}
			}
		}
	}
	if cells == 0 {
		return false
	}
	return float64(long)/float64(cells) >= 0.5 && float64(filling)/float64(cells) >= 0.5
}

// barrierBetween reports a box border between two consecutive lines that
// overlaps the table's horizontal extent.
func barrierBetween(barriers []pdfHLine, above, below pdfLine, left, right float64) bool {
	hi, lo := lineMid(above), lineMid(below)
	for _, b := range barriers {
		if b.Y < hi && b.Y > lo && b.X1 < right && b.X2 > left {
			return true
		}
	}
	return false
}

// barrierAbove reports a box border just above the header line.
func barrierAbove(barriers []pdfHLine, header pdfLine, left, right, body float64) bool {
	mid := lineMid(header)
	for _, b := range barriers {
		if b.Y > mid && b.Y-mid <= body*2 && b.X1 < right && b.X2 > left {
			return true
		}
	}
	return false
}

// joinCell appends a continuation line to a cell. A cell that ends with a
// hyphen continues the same word or compound ("pop-" / "up window"): keep the
// hyphen and add no space.
func joinCell(a, b string) string {
	a = strings.Join(strings.Fields(a), " ")
	b = strings.Join(strings.Fields(b), " ")
	switch {
	case a == "":
		return b
	case b == "":
		return a
	case strings.HasSuffix(a, "-"):
		return a + b
	}
	return a + " " + b
}

// formatTable renders rows as a GFM table, escaping pipes.
func formatTable(rows [][]string) string {
	return formatTableMode(rows, TableGFM)
}

func formatTableMode(rows [][]string, mode TableMode) string {
	// Text tables have no spans: TableAuto renders them as GFM.
	if mode == TableHTML {
		return formatTableHTML(rows)
	}
	if len(rows) == 0 {
		return ""
	}
	width := len(rows[0])
	for _, row := range rows {
		if len(row) > width {
			width = len(row)
		}
	}
	var b strings.Builder
	writeRow := func(row []string) {
		b.WriteString("|")
		for i := 0; i < width; i++ {
			cell := ""
			if i < len(row) {
				cell = strings.ReplaceAll(row[i], "|", "\\|")
			}
			b.WriteString(" " + cell + " |")
		}
		b.WriteString("\n")
	}
	writeRow(rows[0])
	b.WriteString("|")
	for i := 0; i < width; i++ {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for _, row := range rows[1:] {
		writeRow(row)
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatTableHTML renders the text-heuristic rows as an HTML table. It has no
// span information, so every cell is a plain td/th.
func formatTableHTML(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	width := len(rows[0])
	for _, row := range rows {
		if len(row) > width {
			width = len(row)
		}
	}
	var b strings.Builder
	b.WriteString("<table>\n")
	if len(rows) > 0 {
		b.WriteString("<thead>\n<tr>")
		for i := 0; i < width; i++ {
			cell := ""
			if i < len(rows[0]) {
				cell = rows[0][i]
			}
			b.WriteString("<th>" + html.EscapeString(strings.Join(strings.Fields(cell), " ")) + "</th>")
		}
		b.WriteString("</tr>\n</thead>\n")
	}
	b.WriteString("<tbody>\n")
	for _, row := range rows[1:] {
		b.WriteString("<tr>")
		for i := 0; i < width; i++ {
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			b.WriteString("<td>" + html.EscapeString(strings.Join(strings.Fields(cell), " ")) + "</td>")
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody>\n</table>")
	return b.String()
}
