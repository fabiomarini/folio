package folio

import "testing"

// TestGlyphAdvance pins the advance used for gap detection. The ink box of a
// narrow glyph in tabular figures is far shorter than its advance; using it
// made numbers split ("15, 00", "1 8"). Metrics are PDFium's, measured on a
// 12pt monospace invoice ("," in "15,00") and a 10pt proportional one ("1"
// in "18").
func TestGlyphAdvance(t *testing.T) {
	loose := func(l, r float32) func(*fpdfRectF) bool {
		return func(rect *fpdfRectF) bool { rect.Left, rect.Right = l, r; return true }
	}
	none := func(*fpdfRectF) bool { return false }
	cases := []struct {
		name               string
		inkW, ox, inkRight float64
		loose              func(*fpdfRectF) bool
		want               float64
	}{
		// "," origin 640.80, ink 642.55..645.02, next glyph at 648.00.
		{"comma uses loose advance", 2.47, 640.80, 645.02, loose(640.80, 648.00), 7.20},
		// "1" origin 111.79, ink 112.88..115.52, next glyph at 118.10.
		{"digit one uses loose advance", 2.64, 111.79, 115.52, loose(111.79, 118.10), 6.31},
		// No loose box: the ink extent from the origin includes the bearing.
		{"fallback ink extent from origin", 2.47, 640.80, 645.02, none, 4.22},
		// A loose box not anchored at the origin (rotated text) is ignored.
		{"rotated loose box ignored", 2.47, 640.80, 645.02, loose(600, 610), 4.22},
		// Italic overhang: the ink reaches past the advance; keep the ink.
		{"overhang keeps ink width", 6.0, 10, 16.5, loose(10, 15), 6.0},
	}
	for _, c := range cases {
		got := glyphAdvance(c.inkW, c.ox, c.inkRight, true, c.loose)
		if d := got - c.want; d > 0.01 || d < -0.01 {
			t.Errorf("%s: glyphAdvance = %.2f, want %.2f", c.name, got, c.want)
		}
	}
}

// TestRunsTextKeepsNumbersWhole checks the layout end to end on the glyph
// level: with advances, "15,00" is one token.
func TestRunsTextKeepsNumbersWhole(t *testing.T) {
	var glyphs []pdfGlyph
	x := 626.40
	for _, r := range "15,00" {
		glyphs = append(glyphs, pdfGlyph{text: string(r), font: "Courier", size: 12, x: x, y: 100, w: 7.20})
		x += 7.20
	}
	lines := buildLines(glyphs, 1)
	if len(lines) != 1 || lines[0].text() != "15,00" {
		t.Fatalf("lines = %+v, want one line \"15,00\"", lines)
	}
}
