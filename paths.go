package folio

import (
	"math"
	"unsafe"
)

// Vector path geometry. Table borders reach the page in many shapes: a stroked
// line, a stroked rectangle, a 0.5pt filled rectangle (Word, LibreOffice), or
// one path object holding a whole row of such rectangles. Each path is split
// into its subpaths and every subpath is classified on its own, so none of
// those encodings loses a border.

const (
	segLineTo   = 0
	segBezierTo = 1
	segMoveTo   = 2

	// ruleThickness is the widest filled shape still read as a ruling line.
	// Word draws 0.5pt borders; heavy 1.5pt header rules also occur.
	ruleThickness = 2.0
	// minRuleLength drops dots and corner squares. Short border pieces are
	// kept: collinear segments are merged later (normalizeRules).
	minRuleLength = 1.0
)

type point struct{ X, Y float64 }

// apply transforms p by the PDF matrix m: x' = a*x + c*y + e, y' = b*x + d*y + f.
func (m fpdfMatrix) apply(p point) point {
	return point{
		X: float64(m.A)*p.X + float64(m.C)*p.Y + float64(m.E),
		Y: float64(m.B)*p.X + float64(m.D)*p.Y + float64(m.F),
	}
}

// then returns the matrix that applies m first and n second.
func (m fpdfMatrix) then(n fpdfMatrix) fpdfMatrix {
	return fpdfMatrix{
		A: m.A*n.A + m.B*n.C,
		B: m.A*n.B + m.B*n.D,
		C: m.C*n.A + m.D*n.C,
		D: m.C*n.B + m.D*n.D,
		E: m.E*n.A + m.F*n.C + n.E,
		F: m.E*n.B + m.F*n.D + n.F,
	}
}

var identityMatrix = fpdfMatrix{A: 1, D: 1}

// subpath is one moveto-started piece of a path, in page coordinates.
type subpath struct {
	points []point
	closed bool
	curved bool
}

// pathStyle is how a path is painted.
type pathStyle struct {
	filled, stroked bool
	// whiteFill is a fill indistinguishable from the page: Word's cell padding
	// and paragraph shading. It is neither a border nor a cell.
	whiteFill bool
}

// pathGeometry is what one page's paths contribute to table detection.
type pathGeometry struct {
	rects  []pdfRect
	hlines []pdfHLine
	vlines []pdfVLine
}

// addSubpath classifies one subpath. Thin filled rectangles and stroked axis
// segments become ruling lines; a stroked rectangle contributes its four
// edges; a filled (non-white) rectangle is a cell or shading rectangle.
func (g *pathGeometry) addSubpath(sp subpath, style pathStyle) {
	if sp.curved || len(sp.points) < 2 {
		return
	}
	if !style.filled && !style.stroked {
		return
	}
	pts := sp.points
	// Drop a closing point that repeats the start.
	if n := len(pts); n > 2 && nearPoint(pts[0], pts[n-1]) {
		pts = pts[:n-1]
	}
	minX, minY := math.MaxFloat64, math.MaxFloat64
	maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
	for _, p := range pts {
		minX, maxX = math.Min(minX, p.X), math.Max(maxX, p.X)
		minY, maxY = math.Min(minY, p.Y), math.Max(maxY, p.Y)
	}
	w, h := maxX-minX, maxY-minY
	rect := pdfRect{Left: minX, Bottom: minY, Right: maxX, Top: maxY}

	isRect := len(pts) == 4 && axisAligned(pts, true)
	if style.filled && !style.whiteFill && (isRect || len(pts) == 2) {
		switch {
		case h <= ruleThickness && w >= minRuleLength && w > h:
			g.hlines = append(g.hlines, pdfHLine{Y: (minY + maxY) / 2, X1: minX, X2: maxX})
			return
		case w <= ruleThickness && h >= minRuleLength && h > w:
			g.vlines = append(g.vlines, pdfVLine{X: (minX + maxX) / 2, Y1: minY, Y2: maxY})
			return
		case w <= ruleThickness && h <= ruleThickness:
			return // a dot or a border corner
		}
		if isRect && !style.stroked {
			g.rects = append(g.rects, rect)
			return
		}
	}
	if !style.stroked {
		return
	}
	// Stroked: every axis-aligned edge is a ruling line. A stroked rectangle
	// is also kept whole, so a grid of cell rectangles still has its cells.
	n := len(pts)
	edges := n - 1
	if sp.closed || isRect {
		edges = n
	}
	for i := 0; i < edges; i++ {
		a, b := pts[i], pts[(i+1)%n]
		switch {
		case math.Abs(a.Y-b.Y) <= 0.5 && math.Abs(a.X-b.X) >= minRuleLength:
			g.hlines = append(g.hlines, pdfHLine{Y: (a.Y + b.Y) / 2, X1: math.Min(a.X, b.X), X2: math.Max(a.X, b.X)})
		case math.Abs(a.X-b.X) <= 0.5 && math.Abs(a.Y-b.Y) >= minRuleLength:
			g.vlines = append(g.vlines, pdfVLine{X: (a.X + b.X) / 2, Y1: math.Min(a.Y, b.Y), Y2: math.Max(a.Y, b.Y)})
		}
	}
	if isRect && w > ruleThickness && h > ruleThickness {
		g.rects = append(g.rects, rect)
	}
}

func nearPoint(a, b point) bool {
	return math.Abs(a.X-b.X) <= 0.01 && math.Abs(a.Y-b.Y) <= 0.01
}

// axisAligned reports whether every edge of the polygon is horizontal or
// vertical (within half a point).
func axisAligned(pts []point, closed bool) bool {
	n := len(pts)
	edges := n - 1
	if closed {
		edges = n
	}
	for i := 0; i < edges; i++ {
		a, b := pts[i], pts[(i+1)%n]
		if math.Abs(a.X-b.X) > 0.5 && math.Abs(a.Y-b.Y) > 0.5 {
			return false
		}
	}
	return true
}

// readSubpaths walks a path object's segments and returns its subpaths in page
// coordinates (before the crop-box shift).
func readSubpaths(obj unsafe.Pointer, m fpdfMatrix) []subpath {
	n := fpdfPathCountSegments(obj)
	if n <= 0 {
		return nil
	}
	var out []subpath
	var cur *subpath
	for i := 0; i < n; i++ {
		seg := fpdfPathGetPathSegment(obj, i)
		if seg == nil {
			continue
		}
		var x, y float32
		if fpdfPathSegmentGetPoint(seg, &x, &y) == 0 {
			continue
		}
		p := m.apply(point{X: float64(x), Y: float64(y)})
		switch fpdfPathSegmentGetType(seg) {
		case segMoveTo:
			out = append(out, subpath{points: []point{p}})
			cur = &out[len(out)-1]
		case segLineTo:
			if cur == nil {
				out = append(out, subpath{})
				cur = &out[len(out)-1]
			}
			cur.points = append(cur.points, p)
		case segBezierTo:
			if cur != nil {
				cur.curved = true
				cur.points = append(cur.points, p)
			}
		}
		if cur != nil && fpdfPathSegmentGetClose(seg) != 0 {
			cur.closed = true
		}
	}
	return out
}

// pathStyleOf reads the draw mode and fill colour of a path object.
func pathStyleOf(obj unsafe.Pointer) pathStyle {
	var fillMode, stroke int32
	if fpdfPathGetDrawMode(obj, &fillMode, &stroke) == 0 {
		// Unknown: assume a visible stroked and filled shape.
		return pathStyle{filled: true, stroked: true}
	}
	st := pathStyle{filled: fillMode != 0, stroked: stroke != 0}
	if st.filled {
		var r, g, b, a uint32
		if fpdfPageObjGetFillColor(obj, &r, &g, &b, &a) != 0 {
			if a == 0 {
				st.filled = false
			} else if r >= 245 && g >= 245 && b >= 245 {
				st.whiteFill = true
			}
		}
	}
	if st.stroked {
		var r, g, b, a uint32
		if fpdfPageObjGetStrokeColor(obj, &r, &g, &b, &a) != 0 && a == 0 {
			st.stroked = false
		}
	}
	return st
}

// collectPaths adds every path inside obj (recursing into form XObjects) to g.
// parent maps obj's own space to page space.
func collectPaths(obj unsafe.Pointer, parent fpdfMatrix, g *pathGeometry, depth int) {
	switch fpdfPageObjGetType(obj) {
	case pageObjectPath:
		var m fpdfMatrix
		if fpdfPageObjGetMatrix(obj, &m) == 0 {
			m = identityMatrix
		}
		style := pathStyleOf(obj)
		for _, sp := range readSubpaths(obj, m.then(parent)) {
			g.addSubpath(sp, style)
		}
	case pageObjectForm:
		if depth > 8 {
			return
		}
		var m fpdfMatrix
		if fpdfPageObjGetMatrix(obj, &m) == 0 {
			m = identityMatrix
		}
		inner := m.then(parent)
		n := fpdfFormObjCountObjects(obj)
		for i := 0; i < n; i++ {
			if child := fpdfFormObjGetObject(obj, uint32(i)); child != nil {
				collectPaths(child, inner, g, depth+1)
			}
		}
	}
}

// shift moves the geometry so the crop-box left/bottom is the origin.
func (g *pathGeometry) shift(dx, dy float64) {
	for i := range g.rects {
		g.rects[i].Left -= dx
		g.rects[i].Right -= dx
		g.rects[i].Bottom -= dy
		g.rects[i].Top -= dy
	}
	for i := range g.hlines {
		g.hlines[i].Y -= dy
		g.hlines[i].X1 -= dx
		g.hlines[i].X2 -= dx
	}
	for i := range g.vlines {
		g.vlines[i].X -= dx
		g.vlines[i].Y1 -= dy
		g.vlines[i].Y2 -= dy
	}
}
