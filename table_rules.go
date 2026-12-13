package folio

import (
	"math"
	"sort"
	"strings"
)

// Ruled-table reconstruction. The pipeline is:
//
//  1. normalizeRules: drop text underlines, merge collinear border pieces and
//     snap line ends onto the perpendicular rule they touch (a stroke's cap
//     overshoots the true corner by half the line width).
//  2. Connected rules form a grid; every row records which column edges its
//     own vertical rules use (its signature).
//  3. Consecutive rows with compatible signatures form one table. A form page
//     that stacks unrelated boxes (different column layouts) becomes several
//     tables, each with only the edges its rows use: no phantom columns.
//  4. Within a table, a row without a vertical rule at an edge is still split
//     there when its text sits on both sides of the edge and nothing crosses
//     it; a missing horizontal rule between two identical cells is a rowspan.

const (
	ruleSnap  = 2.5 // how far a line end may overshoot the rule it meets
	edgeMerge = 2.5 // edges closer than this are one edge
)

// lineMid is the vertical centre of a line's text. Rows are assigned by
// centre, not baseline: a baseline sits near a cell's bottom border and a few
// points of jitter move it into the next row, or pull a caption above the
// table into its first row.
func lineMid(l pdfLine) float64 {
	size := l.size
	if size <= 0 {
		size = 10
	}
	return l.y + size*0.3
}

func runMid(r pdfRun) float64 { return r.x + r.w/2 }

// normalizeRules cleans the page's ruling lines before grid building.
func normalizeRules(h []pdfHLine, v []pdfVLine, lines []pdfLine) ([]pdfHLine, []pdfVLine) {
	h = dropUnderlines(h, v, lines)
	h, v = mergeHLines(h), mergeVLines(v)
	// Snap line ends to the perpendicular rule they touch.
	for i := range h {
		for _, vl := range v {
			if h[i].Y < vl.Y1-ruleSnap || h[i].Y > vl.Y2+ruleSnap {
				continue
			}
			if math.Abs(h[i].X1-vl.X) <= ruleSnap {
				h[i].X1 = vl.X
			}
			if math.Abs(h[i].X2-vl.X) <= ruleSnap {
				h[i].X2 = vl.X
			}
		}
	}
	for i := range v {
		for _, hl := range h {
			if v[i].X < hl.X1-ruleSnap || v[i].X > hl.X2+ruleSnap {
				continue
			}
			if math.Abs(v[i].Y1-hl.Y) <= ruleSnap {
				v[i].Y1 = hl.Y
			}
			if math.Abs(v[i].Y2-hl.Y) <= ruleSnap {
				v[i].Y2 = hl.Y
			}
		}
	}
	return mergeHLines(h), mergeVLines(v)
}

// dropUnderlines removes horizontal rules that sit just under a line of text
// and are mostly covered by its glyphs, with no vertical rule touching them.
// A table rule under a header row is not covered: the header has gaps.
func dropUnderlines(h []pdfHLine, v []pdfVLine, lines []pdfLine) []pdfHLine {
	out := h[:0:0]
	for _, hl := range h {
		if !isUnderline(hl, v, lines) {
			out = append(out, hl)
		}
	}
	return out
}

func isUnderline(hl pdfHLine, v []pdfVLine, lines []pdfLine) bool {
	length := hl.X2 - hl.X1
	if length <= 0 {
		return false
	}
	for _, vl := range v {
		if vl.X >= hl.X1-ruleSnap && vl.X <= hl.X2+ruleSnap &&
			hl.Y >= vl.Y1-ruleSnap && hl.Y <= vl.Y2+ruleSnap {
			return false
		}
	}
	for _, line := range lines {
		size := math.Max(line.size, 6)
		below := line.y - hl.Y
		if below < -0.5 || below > math.Max(3, size*0.35) {
			continue
		}
		covered := 0.0
		for _, r := range line.runs {
			lo, hi := math.Max(r.x, hl.X1), math.Min(r.x+r.w, hl.X2)
			if hi > lo {
				covered += hi - lo
			}
		}
		if covered >= length*0.8 {
			return true
		}
	}
	return false
}

func mergeHLines(h []pdfHLine) []pdfHLine {
	if len(h) < 2 {
		return h
	}
	s := append([]pdfHLine(nil), h...)
	sort.Slice(s, func(i, j int) bool {
		if math.Abs(s[i].Y-s[j].Y) > 1.0 {
			return s[i].Y < s[j].Y
		}
		return s[i].X1 < s[j].X1
	})
	var out []pdfHLine
	for _, l := range s {
		merged := false
		for k := len(out) - 1; k >= 0 && math.Abs(out[k].Y-l.Y) <= 1.0; k-- {
			if l.X1 <= out[k].X2+1.5 && l.X2 >= out[k].X1-1.5 {
				out[k].X1 = math.Min(out[k].X1, l.X1)
				out[k].X2 = math.Max(out[k].X2, l.X2)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, l)
		}
	}
	return out
}

func mergeVLines(v []pdfVLine) []pdfVLine {
	if len(v) < 2 {
		return v
	}
	s := append([]pdfVLine(nil), v...)
	sort.Slice(s, func(i, j int) bool {
		if math.Abs(s[i].X-s[j].X) > 1.0 {
			return s[i].X < s[j].X
		}
		return s[i].Y1 < s[j].Y1
	})
	var out []pdfVLine
	for _, l := range s {
		merged := false
		for k := len(out) - 1; k >= 0 && math.Abs(out[k].X-l.X) <= 1.0; k-- {
			if l.Y1 <= out[k].Y2+1.5 && l.Y2 >= out[k].Y1-1.5 {
				out[k].Y1 = math.Min(out[k].Y1, l.Y1)
				out[k].Y2 = math.Max(out[k].Y2, l.Y2)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, l)
		}
	}
	return out
}

// buildLineTables reconstructs tables from vector ruling lines.
func buildLineTables(pg *pdfPage, lines []pdfLine, body float64) []*builtTable {
	hs, vs := normalizeRules(pg.hlines, pg.vlines, lines)
	nh, nv := len(hs), len(vs)
	if nh < 2 || nv < 2 {
		return nil
	}
	parent := make([]int, nh+nv)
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
	const tol = 1.5
	for hi, h := range hs {
		for vi, v := range vs {
			if h.Y >= v.Y1-tol && h.Y <= v.Y2+tol && v.X >= h.X1-tol && v.X <= h.X2+tol {
				if ra, rb := find(hi), find(nh+vi); ra != rb {
					parent[rb] = ra
				}
			}
		}
	}
	type group struct {
		h []pdfHLine
		v []pdfVLine
	}
	groups := map[int]*group{}
	var order []int
	get := func(root int) *group {
		if groups[root] == nil {
			groups[root] = &group{}
			order = append(order, root)
		}
		return groups[root]
	}
	for i, h := range hs {
		g := get(find(i))
		g.h = append(g.h, h)
	}
	for i, v := range vs {
		g := get(find(nh + i))
		g.v = append(g.v, v)
	}
	var out []*builtTable
	for _, root := range order {
		g := groups[root]
		if len(g.h) < 2 || len(g.v) < 2 {
			continue
		}
		out = append(out, ruleGridTables(g.h, g.v, lines, body)...)
	}
	return out
}

// ruleGridTables turns one connected group of rules into one or more tables.
func ruleGridTables(hs []pdfHLine, vs []pdfVLine, lines []pdfLine, body float64) []*builtTable {
	var xs, ys []float64
	for _, v := range vs {
		xs = append(xs, v.X)
	}
	for _, h := range hs {
		ys = append(ys, h.Y)
		// A table without side borders still ends where its rules end.
		if !hasVNear(vs, h.X1, ruleSnap) {
			xs = append(xs, h.X1)
		}
		if !hasVNear(vs, h.X2, ruleSnap) {
			xs = append(xs, h.X2)
		}
	}
	for _, v := range vs {
		if !hasHNear(hs, v.Y1, ruleSnap) {
			ys = append(ys, v.Y1)
		}
		if !hasHNear(hs, v.Y2, ruleSnap) {
			ys = append(ys, v.Y2)
		}
	}
	xEdges := clusterEdges(xs, edgeMerge)
	yEdges := clusterEdges(ys, edgeMerge)
	reverseFloats(yEdges)
	if len(xEdges) < 3 || len(yEdges) < 3 {
		return nil
	}
	rows := len(yEdges) - 1

	// Row signatures: the column edges each row's own rules use.
	sigs := make([]map[int]bool, rows)
	for r := 0; r < rows; r++ {
		top, bottom := yEdges[r], yEdges[r+1]
		sig := map[int]bool{}
		for _, v := range vs {
			overlap := math.Min(v.Y2, top) - math.Max(v.Y1, bottom)
			if overlap >= (top-bottom)*0.6 {
				if idx := nearestEdgeTol(xEdges, v.X, edgeMerge); idx >= 0 {
					sig[idx] = true
				}
			}
		}
		// The row's horizontal extent: the rules on its top or bottom border.
		lo, hi := math.MaxFloat64, -math.MaxFloat64
		for _, h := range hs {
			if math.Abs(h.Y-top) <= edgeMerge || math.Abs(h.Y-bottom) <= edgeMerge {
				lo, hi = math.Min(lo, h.X1), math.Max(hi, h.X2)
			}
		}
		if lo < hi {
			if idx := nearestEdgeTol(xEdges, lo, edgeMerge); idx >= 0 {
				sig[idx] = true
			}
			if idx := nearestEdgeTol(xEdges, hi, edgeMerge); idx >= 0 {
				sig[idx] = true
			}
		}
		if len(sig) < 2 {
			sig[0], sig[len(xEdges)-1] = true, true
		}
		sigs[r] = sig
	}

	rowLines := make([][]pdfLine, rows)
	for _, line := range lines {
		r := rowForY(yEdges, lineMid(line))
		if r >= 0 {
			rowLines[r] = append(rowLines[r], line)
		}
	}

	// Classify rows. A ruled row has interior vertical rules. A plain row has
	// none: with text in several separate chunks it is an unruled table row
	// (its columns come from text alignment, not from the rules around it);
	// with one chunk or none it is neutral (a title, a merged row, a spacer).
	kinds := make([]rowKind, rows)
	for r := 0; r < rows; r++ {
		switch {
		case len(sigs[r]) > 2:
			kinds[r] = rowRuled
		case textChunks(rowLines[r], xEdges[0], xEdges[len(xEdges)-1]) >= 2:
			kinds[r] = rowPlain
		default:
			kinds[r] = rowNeutral
		}
	}

	// Group rows. Ruled rows group while their signatures agree; a form page
	// that stacks boxes with different column layouts becomes several tables.
	// Plain rows are left to the text-table detector. A neutral row joins the
	// unruled rows after it (a box title) or the ruled table around it (a
	// merged row) when its extent fits that table.
	var out []*builtTable
	start, ruled := 0, kinds[0] == rowRuled
	union := copySet(sigs[0])
	flush := func(end int) {
		if !ruled {
			out = append(out, plainBandTables(xEdges[0], xEdges[len(xEdges)-1], yEdges, rowLines, start, end, lines, body)...)
			return
		}
		if t := ruleBandTable(xEdges, yEdges, sigs, rowLines, hs, start, end, lines, body); t != nil {
			out = append(out, t)
		}
	}
	nextNonNeutral := func(r int) rowKind {
		for ; r < rows; r++ {
			if kinds[r] != rowNeutral {
				return kinds[r]
			}
		}
		return rowNeutral
	}
	for r := 1; r < rows; r++ {
		join := false
		switch kinds[r] {
		case rowRuled:
			join = ruled && compatibleSig(sigs[r], union)
		case rowPlain:
			// An unruled row whose chunks each fall in a different column
			// of the ruled table above is a row of that table whose cell
			// borders were not drawn.
			join = !ruled || fitsColumns(chunkIntervals(rowLines[r], xEdges[0], xEdges[len(xEdges)-1]), xEdges, union)
		case rowNeutral:
			if ruled {
				join = nextNonNeutral(r) != rowPlain && subsetSig(sigs[r], union)
			} else {
				join = true
			}
		}
		if join {
			for k := range sigs[r] {
				union[k] = true
			}
			continue
		}
		flush(r)
		start, union = r, copySet(sigs[r])
		ruled = kinds[r] == rowRuled
	}
	flush(rows)
	return out
}

type rowKind int

const (
	rowNeutral rowKind = iota
	rowRuled
	rowPlain
)

// textChunks counts the horizontally separate pieces of text in a row.
func textChunks(lines []pdfLine, left, right float64) int {
	return len(chunkIntervals(lines, left, right))
}

type interval struct{ a, b float64 }

// chunkIntervals returns the horizontally separate pieces of text in a row:
// runs closer than a column gap are one piece, and pieces from different
// lines that overlap horizontally are one piece (a label above its value).
func chunkIntervals(lines []pdfLine, left, right float64) []interval {
	type iv = interval
	var ivs []iv
	for _, line := range lines {
		gap := math.Max(columnGap, line.size*1.2)
		var cur *iv
		for _, r := range line.runs {
			if r.text == "" || strings.TrimSpace(r.text) == "" {
				continue
			}
			if m := runMid(r); m < left-2 || m > right+2 {
				continue
			}
			if cur != nil && r.x-cur.b <= gap {
				cur.b = math.Max(cur.b, r.x+r.w)
				continue
			}
			ivs = append(ivs, iv{r.x, r.x + r.w})
			cur = &ivs[len(ivs)-1]
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].a < ivs[j].a })
	var out []iv
	for _, v := range ivs {
		if n := len(out); n > 0 && v.a <= out[n-1].b {
			out[n-1].b = math.Max(out[n-1].b, v.b)
			continue
		}
		out = append(out, v)
	}
	return out
}

// plainBandTables finds tables among the unruled rows [r0, r1) of a ruled
// box. The rules give the rows; the columns come from the text: consecutive
// rows with at least two chunks whose chunks line up (each chunk overlaps at
// most one column) form a table. A one-chunk row is a label and ends it.
func plainBandTables(left, right float64, yEdges []float64, rowLines [][]pdfLine, r0, r1 int, lines []pdfLine, body float64) []*builtTable {
	// A grid row holding several text lines that each split into chunks is
	// several table rows the rules did not separate (a list of items in one
	// box). Split it at the midpoints between its lines.
	type unit struct {
		top, bottom float64
		lines       []pdfLine
	}
	var units []unit
	for r := r0; r < r1; r++ {
		rl := rowLines[r]
		split := len(rl) > 1
		for _, line := range rl {
			if len(chunkIntervals([]pdfLine{line}, left, right)) < 2 {
				split = false
				break
			}
		}
		if !split {
			units = append(units, unit{top: yEdges[r], bottom: yEdges[r+1], lines: rl})
			continue
		}
		sorted := append([]pdfLine(nil), rl...)
		sort.Slice(sorted, func(i, j int) bool { return lineMid(sorted[i]) > lineMid(sorted[j]) })
		top := yEdges[r]
		for i, line := range sorted {
			bottom := yEdges[r+1]
			if i+1 < len(sorted) {
				bottom = (lineMid(line) + lineMid(sorted[i+1])) / 2
			}
			units = append(units, unit{top: top, bottom: bottom, lines: []pdfLine{line}})
			top = bottom
		}
	}

	var out []*builtTable
	var cols []interval
	start := -1
	emit := func(end int) {
		if start >= 0 && end-start >= 2 && len(cols) >= 2 {
			ys := []float64{units[start].top}
			for _, u := range units[start:end] {
				ys = append(ys, u.bottom)
			}
			if t := chunkTable(left, right, cols, ys, lines, body); t != nil {
				out = append(out, t)
			}
		}
		start, cols = -1, nil
	}
	for i, u := range units {
		chunks := chunkIntervals(u.lines, left, right)
		if len(chunks) < 2 {
			emit(i)
			continue
		}
		if start >= 0 {
			if merged, ok := alignChunks(cols, chunks); ok {
				cols = merged
				continue
			}
			emit(i)
		}
		start, cols = i, append([]interval(nil), chunks...)
	}
	emit(len(units))
	return out
}

// alignChunksLoose accepts a row whose chunk overhangs a column into its
// neighbour, as long as every chunk touches an established column. It never
// moves a column edge, so the table keeps the gutters it has: the oversized
// cell is assigned by its centre.
func alignChunksLoose(cols, chunks []interval) ([]interval, bool) {
	out := append([]interval(nil), cols...)
	for _, ch := range chunks {
		hit := false
		for _, c := range out {
			if ch.a < c.b && ch.b > c.a {
				hit = true
				break
			}
		}
		if hit {
			continue
		}
		placed := false
		for i := 1; i < len(out); i++ {
			if ch.a >= out[i-1].b && ch.b <= out[i].a {
				out = append(out, ch)
				placed = true
				break
			}
		}
		if !placed {
			return nil, false
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].a < out[j].a })
	return out, true
}

// alignChunks adds a row's chunks to the column intervals. It fails when a
// chunk spans two columns: the row does not share the table's gutters.
func alignChunks(cols, chunks []interval) ([]interval, bool) {
	out := append([]interval(nil), cols...)
	for _, ch := range chunks {
		hit := -1
		for i, c := range out {
			if ch.a < c.b && ch.b > c.a {
				if hit >= 0 {
					return nil, false
				}
				hit = i
			}
		}
		if hit >= 0 {
			out[hit].a = math.Min(out[hit].a, ch.a)
			out[hit].b = math.Max(out[hit].b, ch.b)
			continue
		}
		out = append(out, ch)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].a < out[j].a })
	for i := 1; i < len(out); i++ {
		if out[i].a < out[i-1].b {
			return nil, false // widening made two columns collide
		}
	}
	return out, true
}

// chunkTable builds a table whose column edges sit in the gutters between
// the chunk columns and whose rows are the given row edges.
func chunkTable(left, right float64, cols []interval, ys []float64, lines []pdfLine, body float64) *builtTable {
	xEdges := []float64{math.Min(left, cols[0].a)}
	for i := 1; i < len(cols); i++ {
		xEdges = append(xEdges, (cols[i-1].b+cols[i].a)/2)
	}
	xEdges = append(xEdges, math.Max(right, cols[len(cols)-1].b))
	rows, ncols := len(ys)-1, len(cols)
	t := &builtTable{
		Top: ys[0], Bottom: ys[len(ys)-1], Left: xEdges[0], Right: xEdges[len(xEdges)-1],
		Rows: rows, Cols: ncols, HeaderRows: 1, XEdges: xEdges, YEdges: append([]float64(nil), ys...),
	}
	t.spanAt = make([][]*tableCell, rows)
	for r := 0; r < rows; r++ {
		t.spanAt[r] = make([]*tableCell, ncols)
		for c := 0; c < ncols; c++ {
			cell := &tableCell{Row: r, Col: c, RowSpan: 1, ColSpan: 1}
			t.spanAt[r][c] = cell
			t.Cells = append(t.Cells, cell)
		}
	}
	if !fillTableText(t, lines, body) {
		return nil
	}
	return t
}

// fitsColumns reports whether every chunk lies inside one column of the
// table whose edges are sig, with no two chunks in the same column.
func fitsColumns(chunks []interval, xEdges []float64, sig map[int]bool) bool {
	var edges []float64
	for k := range sig {
		edges = append(edges, xEdges[k])
	}
	sort.Float64s(edges)
	if len(edges) < 3 {
		return false
	}
	seen := map[int]bool{}
	for _, ch := range chunks {
		col := -1
		for i := 0; i+1 < len(edges); i++ {
			if ch.a >= edges[i]-2 && ch.b <= edges[i+1]+2 {
				col = i
				break
			}
		}
		if col < 0 || seen[col] {
			return false
		}
		seen[col] = true
	}
	return true
}

func subsetSig(a, u map[int]bool) bool {
	for k := range a {
		if !u[k] {
			return false
		}
	}
	return true
}

func copySet(s map[int]bool) map[int]bool {
	out := make(map[int]bool, len(s))
	for k := range s {
		out[k] = true
	}
	return out
}

// compatibleSig reports whether a row with signature a belongs to a table
// whose rows so far use the edges in u: one is a subset of the other (merged
// cells drop edges, they never move them) or the two mostly agree.
func compatibleSig(a, u map[int]bool) bool {
	inter := 0
	for k := range a {
		if u[k] {
			inter++
		}
	}
	if inter == len(a) || inter == len(u) {
		return true
	}
	union := len(a) + len(u) - inter
	return float64(inter)/float64(union) >= 0.6
}

// ruleBandTable builds the table for rows [r0, r1) of a rule grid.
func ruleBandTable(xAll, yEdges []float64, sigs []map[int]bool, rowLines [][]pdfLine, hs []pdfHLine, r0, r1 int, lines []pdfLine, body float64) *builtTable {
	used := map[int]bool{}
	for r := r0; r < r1; r++ {
		for k := range sigs[r] {
			used[k] = true
		}
	}
	var idx []int
	for k := range used {
		idx = append(idx, k)
	}
	sort.Ints(idx)
	if r1-r0 == 1 && len(sigs[r0]) > 2 {
		return singleRowTable(xAll, sigs[r0], yEdges[r0], yEdges[r1], rowLines[r0], lines, body)
	}
	ruledRows := 0
	for r := r0; r < r1; r++ {
		if len(sigs[r]) > 2 {
			ruledRows++
		}
	}
	if len(idx) < 3 || r1-r0 < 2 || ruledRows == 0 {
		// One column or one row is a box around text, not a table.
		return nil
	}
	local := map[int]int{}
	xEdges := make([]float64, len(idx))
	for i, k := range idx {
		local[k] = i
		xEdges[i] = xAll[k]
	}
	ys := append([]float64(nil), yEdges[r0:r1+1]...)
	rows, cols := r1-r0, len(xEdges)-1

	spanAt := make([][]*tableCell, rows)
	var cells []*tableCell
	for r := 0; r < rows; r++ {
		spanAt[r] = make([]*tableCell, cols)
		present := map[int]bool{}
		for k := range sigs[r0+r] {
			present[local[k]] = true
		}
		var edgeIdx []int
		for k := range present {
			edgeIdx = append(edgeIdx, k)
		}
		sort.Ints(edgeIdx)
		edgeIdx = splitAtGutters(edgeIdx, xEdges, rowLines[r0+r])
		for i := 0; i+1 < len(edgeIdx); i++ {
			c0, c1 := edgeIdx[i], edgeIdx[i+1]
			cell := &tableCell{Row: r, Col: c0, RowSpan: 1, ColSpan: c1 - c0}
			for c := c0; c < c1; c++ {
				spanAt[r][c] = cell
			}
			cells = append(cells, cell)
		}
	}

	// A missing horizontal rule between two cells with the same columns makes
	// them one cell spanning both rows.
	for r := 1; r < rows; r++ {
		for c := 0; c < cols; c++ {
			below := spanAt[r][c]
			if below == nil || below.Row != r || below.Col != c {
				continue
			}
			above := spanAt[r-1][c]
			if above == nil || above.Col != c || above.ColSpan != below.ColSpan {
				continue
			}
			if hCoverage(hs, ys[r], xEdges[c], xEdges[c+below.ColSpan]) >= 0.5 {
				continue
			}
			above.RowSpan++
			for cc := c; cc < c+below.ColSpan; cc++ {
				spanAt[r][cc] = above
			}
			below.RowSpan = 0 // removed below
		}
	}
	kept := cells[:0]
	for _, cell := range cells {
		if cell.RowSpan > 0 {
			kept = append(kept, cell)
		}
	}
	cells = kept

	headerRows := 1
	for _, cell := range cells {
		if cell.Row == 0 && cell.RowSpan > headerRows {
			headerRows = cell.RowSpan
		}
	}
	if headerRows >= rows {
		headerRows = 1
	}
	// Ignore rows that never received an anchored cell (all spanned).
	t := &builtTable{
		Top: ys[0], Bottom: ys[len(ys)-1],
		Left: xEdges[0], Right: xEdges[len(xEdges)-1],
		Rows: rows, Cols: cols, HeaderRows: headerRows,
		Cells: cells, spanAt: spanAt, XEdges: xEdges, YEdges: ys,
	}
	if !fillTableText(t, lines, body) {
		return nil
	}
	if ruledRows < 2 {
		// A single row with interior rules is a table header only when
		// several of its cells carry text; a ruled "Total: 45,94" box beside
		// an empty cell is not.
		best := 0
		for r := 0; r < rows; r++ {
			if len(sigs[r0+r]) <= 2 {
				continue
			}
			n := 0
			for c := 0; c < cols; c++ {
				if cell := spanAt[r][c]; cell != nil && cell.Row == r && cell.Col == c && strings.TrimSpace(cell.Text) != "" {
					n++
				}
			}
			if n > best {
				best = n
			}
		}
		if best < 2 {
			return nil
		}
	}
	return t
}

// singleRowTable reads one ruled row whose cells hold several text lines as a
// table with one row per line ("between | Supplier | Customer" over "Place
// of Business | address | address"): the rules give the columns, the lines
// the rows. Every line must have text in two or more cells, otherwise the
// cells are just multi-line boxes.
func singleRowTable(xAll []float64, sig map[int]bool, top, bottom float64, rowLines []pdfLine, lines []pdfLine, body float64) *builtTable {
	if len(rowLines) < 2 {
		return nil
	}
	var idx []int
	for k := range sig {
		idx = append(idx, k)
	}
	sort.Ints(idx)
	xEdges := make([]float64, len(idx))
	for i, k := range idx {
		xEdges[i] = xAll[k]
	}
	sorted := append([]pdfLine(nil), rowLines...)
	sort.Slice(sorted, func(i, j int) bool { return lineMid(sorted[i]) > lineMid(sorted[j]) })
	for _, line := range sorted {
		cols := map[int]bool{}
		for _, r := range line.runs {
			if strings.TrimSpace(r.text) != "" {
				if c := colForX(xEdges, runMid(r)); c >= 0 {
					cols[c] = true
				}
			}
		}
		if len(cols) < 2 {
			return sideBySideBoxes(xEdges, top, bottom, lines, body)
		}
	}
	ys := []float64{top}
	for i := range sorted {
		if i+1 < len(sorted) {
			ys = append(ys, (lineMid(sorted[i])+lineMid(sorted[i+1]))/2)
		}
	}
	ys = append(ys, bottom)
	cols := make([]interval, len(xEdges)-1)
	for i := range cols {
		cols[i] = interval{xEdges[i], xEdges[i+1]}
	}
	t := &builtTable{
		Top: top, Bottom: bottom, Left: xEdges[0], Right: xEdges[len(xEdges)-1],
		Rows: len(ys) - 1, Cols: len(cols), HeaderRows: 1, XEdges: xEdges, YEdges: ys,
	}
	t.spanAt = make([][]*tableCell, t.Rows)
	for r := 0; r < t.Rows; r++ {
		t.spanAt[r] = make([]*tableCell, t.Cols)
		for c := 0; c < t.Cols; c++ {
			cell := &tableCell{Row: r, Col: c, RowSpan: 1, ColSpan: 1}
			t.spanAt[r][c] = cell
			t.Cells = append(t.Cells, cell)
		}
	}
	if !fillTableText(t, lines, body) {
		return nil
	}
	return t
}

// sideBySideBoxes reads one ruled row of multi-line cells (signature blocks,
// address boxes) cell by cell. Merging their lines across the page would
// interleave the boxes ("Name: Name: Bernd Gross").
func sideBySideBoxes(xEdges []float64, top, bottom float64, lines []pdfLine, body float64) *builtTable {
	cols := len(xEdges) - 1
	t := &builtTable{
		Top: top, Bottom: bottom, Left: xEdges[0], Right: xEdges[len(xEdges)-1],
		Rows: 1, Cols: cols, HeaderRows: 1, XEdges: xEdges, YEdges: []float64{top, bottom},
		blocks: true,
	}
	t.spanAt = [][]*tableCell{make([]*tableCell, cols)}
	for c := 0; c < cols; c++ {
		cell := &tableCell{Row: 0, Col: c, RowSpan: 1, ColSpan: 1}
		t.spanAt[0][c] = cell
		t.Cells = append(t.Cells, cell)
	}
	if !fillTableText(t, lines, body) {
		return nil
	}
	return t
}

// splitAtGutters adds the band's column edges a row has no rule for when the
// row's text is on both sides of the edge and no run crosses it: an unruled
// column, not a merged cell.
func splitAtGutters(edgeIdx []int, xEdges []float64, rowLines []pdfLine) []int {
	if len(edgeIdx) < 2 || len(rowLines) == 0 {
		return edgeIdx
	}
	var runs []pdfRun
	for _, line := range rowLines {
		for _, r := range line.runs {
			if r.text != "" && runMid(r) >= xEdges[0]-2 && runMid(r) <= xEdges[len(xEdges)-1]+2 {
				runs = append(runs, r)
			}
		}
	}
	if len(runs) < 2 {
		return edgeIdx
	}
	present := map[int]bool{}
	for _, e := range edgeIdx {
		present[e] = true
	}
	for i := 0; i+1 < len(edgeIdx); i++ {
		a, b := edgeIdx[i], edgeIdx[i+1]
		for e := a + 1; e < b; e++ {
			x := xEdges[e]
			crossed, left, right := false, false, false
			for _, r := range runs {
				if r.x < x-1 && r.x+r.w > x+1 {
					crossed = true
					break
				}
				mid := runMid(r)
				if mid >= xEdges[a] && mid < x {
					left = true
				}
				if mid > x && mid <= xEdges[b] {
					right = true
				}
			}
			if !crossed && left && right {
				present[e] = true
			}
		}
	}
	out := make([]int, 0, len(present))
	for e := range present {
		out = append(out, e)
	}
	sort.Ints(out)
	return out
}

// hCoverage is the fraction of [x1, x2] covered by horizontal rules at y.
func hCoverage(hs []pdfHLine, y, x1, x2 float64) float64 {
	if x2 <= x1 {
		return 0
	}
	type span struct{ a, b float64 }
	var spans []span
	for _, h := range hs {
		if math.Abs(h.Y-y) > edgeMerge {
			continue
		}
		a, b := math.Max(h.X1, x1), math.Min(h.X2, x2)
		if b > a {
			spans = append(spans, span{a, b})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
	covered, end := 0.0, x1
	for _, s := range spans {
		if s.b <= end {
			continue
		}
		covered += s.b - math.Max(s.a, end)
		end = s.b
	}
	return covered / (x2 - x1)
}

func nearestEdgeTol(edges []float64, v, tol float64) int {
	best, bestDist := -1, tol
	for i, e := range edges {
		if d := math.Abs(e - v); d <= bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

// boxRules returns the page's horizontal rules that belong to a ruled frame
// (they touch a vertical rule). They separate boxes on a form; the text-table
// detector never grows a table across one. Free-standing rules (a booktabs
// header rule, a separator) are not barriers.
func boxRules(pg *pdfPage, lines []pdfLine) []pdfHLine {
	hs, vs := normalizeRules(pg.hlines, pg.vlines, lines)
	var out []pdfHLine
	for _, h := range hs {
		for _, v := range vs {
			if h.Y >= v.Y1-ruleSnap && h.Y <= v.Y2+ruleSnap && v.X >= h.X1-ruleSnap && v.X <= h.X2+ruleSnap {
				out = append(out, h)
				break
			}
		}
	}
	return out
}
