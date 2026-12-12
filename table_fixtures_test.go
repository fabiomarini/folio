package folio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// End-to-end checks on real documents in testdata/. Each fixture has a
// reference Markdown file in testdata/golden/; the test compares the
// extraction with it and, on a mismatch, reports a per-table score (column
// count, matching cells, empty columns) so a heuristic change shows up as a
// number rather than a wall of diff. Regenerate the references after an
// intended change with:
//
//	UPDATE_GOLDEN=1 go test -run TestFixtureGolden .
//
// Fixtures that are not present (they are not all redistributable) are
// skipped.

var goldenFixtures = []string{
	"BollaDoganale_1.pdf",
	"CENSIMENTO DISPOSITIVI_Collegamento RT e POS_2026.pdf",
	"Cumulocity GmbH_GN Techonomy S.r.l._Percona_Upgrade (1).pdf",
	"Sezione Documentale - Specifiche - Rev2.pdf",
	"STEINER_326002570_20260715.pdf",
	"AI_Capabilities_&_Limitations_Framework_Overview.pdf",
	"Claude_Certified_Architect_-_Foundations_Exam_Guide.pdf",
	"EXPE20261112P1_OneDB - Licenze v2.pdf",
}

func extractFixture(t *testing.T, name string) (string, bool) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	doc := openMarkdownDoc(t, path)
	defer doc.Close()
	res, err := doc.ExtractMarkdown(MarkdownOptions{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Markdown, true
}

func TestFixtureGolden(t *testing.T) {
	for _, name := range goldenFixtures {
		t.Run(name, func(t *testing.T) {
			got, ok := extractFixture(t, name)
			if !ok {
				t.Skip("fixture not present")
			}
			golden := filepath.Join("testdata", "golden", strings.TrimSuffix(name, ".pdf")+".md")
			if os.Getenv("UPDATE_GOLDEN") != "" {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			wantBytes, err := os.ReadFile(golden)
			if err != nil {
				t.Skipf("no reference output (run with UPDATE_GOLDEN=1): %v", err)
			}
			want := string(wantBytes)
			if got == want {
				return
			}
			t.Errorf("output differs from %s\n%s", golden, tableReport(parseGFMTables(want), parseGFMTables(got)))
		})
	}
}

// TestFixturesHaveNoPhantomColumns checks every PDF in testdata: no GFM table
// may contain a column that is empty in every row, header included.
func TestFixturesHaveNoPhantomColumns(t *testing.T) {
	paths, _ := filepath.Glob(filepath.Join("testdata", "*.pdf"))
	for _, path := range paths {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			doc := openMarkdownDoc(t, path)
			defer doc.Close()
			res, err := doc.ExtractMarkdown(MarkdownOptions{})
			if err != nil {
				t.Skipf("no markdown: %v", err)
			}
			for i, tab := range parseGFMTables(res.Markdown) {
				if empty := emptyColumns(tab); len(empty) > 0 {
					t.Errorf("table %d has empty columns %v:\n%s", i+1, empty, formatTable(tab))
				}
			}
		})
	}
}

// parseGFMTables extracts the GFM tables of a Markdown document as rows of
// cells (header first, separator dropped).
func parseGFMTables(md string) [][][]string {
	var tables [][][]string
	var cur [][]string
	flush := func() {
		if len(cur) > 0 {
			tables = append(tables, cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(md, "\n") {
		if !strings.HasPrefix(line, "|") {
			flush()
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
		if strings.Trim(inner, "|- ") == "" {
			continue // separator row
		}
		var cells []string
		for _, c := range strings.Split(strings.ReplaceAll(inner, `\|`, "\x00"), "|") {
			cells = append(cells, strings.ReplaceAll(strings.TrimSpace(c), "\x00", "|"))
		}
		cur = append(cur, cells)
	}
	flush()
	return tables
}

func emptyColumns(tab [][]string) []int {
	width := 0
	for _, row := range tab {
		width = max(width, len(row))
	}
	var out []int
	for c := 0; c < width; c++ {
		empty := true
		for _, row := range tab {
			if c < len(row) && row[c] != "" {
				empty = false
				break
			}
		}
		if empty {
			out = append(out, c)
		}
	}
	return out
}

// tableReport scores the actual tables against the expected ones, pairing
// them in document order.
func tableReport(want, got [][][]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tables: want %d, got %d\n", len(want), len(got))
	for i := 0; i < len(want) || i < len(got); i++ {
		switch {
		case i >= len(got):
			fmt.Fprintf(&b, "  table %d: missing (want %dx%d)\n", i+1, cols(want[i]), len(want[i]))
		case i >= len(want):
			fmt.Fprintf(&b, "  table %d: extra (%dx%d)\n", i+1, cols(got[i]), len(got[i]))
		default:
			match, total := cellMatches(want[i], got[i])
			fmt.Fprintf(&b, "  table %d: cols %d/%d rows %d/%d cells %d/%d match, empty cols %d\n",
				i+1, cols(got[i]), cols(want[i]), len(got[i]), len(want[i]), match, total, len(emptyColumns(got[i])))
		}
	}
	return b.String()
}

func cols(tab [][]string) int {
	n := 0
	for _, row := range tab {
		n = max(n, len(row))
	}
	return n
}

func cellMatches(want, got [][]string) (int, int) {
	match, total := 0, 0
	for r, row := range want {
		for c, cell := range row {
			total++
			if r < len(got) && c < len(got[r]) && got[r][c] == cell {
				match++
			}
		}
	}
	return match, total
}
