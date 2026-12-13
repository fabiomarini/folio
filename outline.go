package folio

import (
	"strings"
	"unicode"
)

// assignBookmarkHeadings matches outline entries to lines on their destination
// page and records the Markdown heading level. Font-size tiers remain the
// fallback for documents without a usable outline.
func assignBookmarkHeadings(pages []pdfPage, bookmarks []pdfBookmark, title string, furniture map[string]bool, body float64) {
	if len(bookmarks) == 0 {
		return
	}
	docTitle := normalizeHeading(title)
	base := 0
	for _, bm := range bookmarks {
		if bm.Page <= 0 || bm.Title == "" {
			continue
		}
		if bm.Depth == 1 && docTitle != "" && normalizeHeading(bm.Title) == docTitle {
			continue
		}
		if base == 0 || bm.Depth < base {
			base = bm.Depth
		}
	}
	if base == 0 {
		base = 1
	}

	byPage := map[int][]pdfBookmark{}
	for _, bm := range bookmarks {
		if bm.Page > 0 && bm.Title != "" {
			byPage[bm.Page] = append(byPage[bm.Page], bm)
		}
	}
	for pi := range pages {
		pg := &pages[pi]
		if pg.index {
			continue
		}
		bms := byPage[pg.number]
		if len(bms) == 0 {
			continue
		}
		used := map[int]bool{}
		for _, bm := range bms {
			if bm.Depth == 1 && docTitle != "" && normalizeHeading(bm.Title) == docTitle {
				continue
			}
			level := bm.Depth - base + 1
			if level < 1 {
				level = 1
			}
			if level > 6 {
				level = 6
			}
			index := bestHeadingLine(pg.lines, bm.Title, used, furniture, body)
			if index < 0 {
				continue
			}
			used[index] = true
			if pg.lines[index].heading == 0 || level < pg.lines[index].heading {
				pg.lines[index].heading = level
			}
		}
	}
}

func bestHeadingLine(lines []pdfLine, title string, used map[int]bool, furniture map[string]bool, body float64) int {
	want := normalizeHeading(title)
	if want == "" {
		return -1
	}
	wantTokens := strings.Fields(want)
	best, bestScore := -1, 0
	for i, line := range lines {
		if used[i] || line.size <= 0 {
			continue
		}
		text := line.text()
		if isPageNumber(text) || furniture[furnitureKey(text)] {
			continue
		}
		got := normalizeHeading(text)
		if got == "" {
			continue
		}
		// A bookmark points at a heading, not at the first body line that
		// happens to repeat one of its words. A line far longer than the
		// bookmark text is prose, however many words it shares. A section
		// number ("3.2.1") adds a few tokens of its own.
		if gotTokens := len(strings.Fields(got)); gotTokens > len(wantTokens)+4 {
			continue
		}
		score := headingMatchScore(got, want)
		if score == 0 {
			continue
		}
		// Prefer the styled heading over an incidental match: a figure label
		// or a caption can carry the same words as the section title.
		if lineBold(line) {
			score += 20
		}
		if body > 0 && line.size > body*1.05 {
			score += 10
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if bestScore < 60 {
		return -1
	}
	return best
}

// lineBold reports whether the line's text is set in a bold face.
func lineBold(line pdfLine) bool {
	seen := false
	for _, r := range line.runs {
		if strings.TrimSpace(r.text) == "" {
			continue
		}
		if !r.bold {
			return false
		}
		seen = true
	}
	return seen
}

func headingMatchScore(got, want string) int {
	gt := strings.Fields(got)
	wt := strings.Fields(want)
	switch {
	case got == want:
		return 100
	case len(gt) <= len(wt)+1 && strings.HasPrefix(got, want):
		return 90
	case len(gt) >= len(wt)*2/3 && strings.HasPrefix(want, got):
		return 80
	}
	// Token overlap catches a title split over a wrapped line or one with a
	// changed punctuation mark. Each wanted token needs its own match: a
	// repeated word in the body line must not stand in for two title words.
	if len(gt) == 0 || len(wt) == 0 {
		return 0
	}
	matched := 0
	usedGot := make([]bool, len(gt))
	for _, b := range wt {
		for i, a := range gt {
			if !usedGot[i] && a == b {
				usedGot[i] = true
				matched++
				break
			}
		}
	}
	ratio := float64(matched) / float64(len(wt))
	if ratio >= 0.85 {
		return 70
	}
	return 0
}

// normalizeHeading folds case, punctuation and whitespace so a bookmark title
// and the visible heading can be compared.
func normalizeHeading(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
			continue
		}
		space = true
	}
	return strings.TrimSpace(b.String())
}

// markIndexPages flags navigation index and table-of-contents pages. A page is
// an index page when the outline names it (the Index bookmark and its range) or
// when it carries several dot-leader entries.
func markIndexPages(pages []pdfPage, bookmarks []pdfBookmark) {
	indexStart, indexEnd := 0, 0
	lastPage := 0
	if len(pages) > 0 {
		lastPage = pages[len(pages)-1].number
	}
	for i, bm := range bookmarks {
		if normalizeHeading(bm.Title) != "index" || bm.Page <= 0 {
			continue
		}
		indexStart, indexEnd = bm.Page, lastPage
		for _, next := range bookmarks[i+1:] {
			if next.Page > 0 && next.Depth <= bm.Depth {
				indexEnd = next.Page - 1
				break
			}
		}
		break
	}
	for pi := range pages {
		pg := &pages[pi]
		if indexStart > 0 && pg.number >= indexStart && pg.number <= indexEnd {
			pg.index = true
			continue
		}
		leaders := 0
		for _, line := range pg.lines {
			if len(dotLeader.FindAllString(line.text(), -1)) > 0 {
				leaders++
			}
		}
		if leaders >= 3 {
			pg.index = true
		}
	}
}
