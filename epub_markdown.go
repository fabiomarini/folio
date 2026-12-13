package folio

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The Markdown emitted by renderPDF is deliberately a small, predictable
// subset: ATX headings, paragraphs, flat bullet/numbered lists, GFM or HTML
// tables, TeX display math, image references and "<!-- Page N -->" markers.
// Instead of pulling in a general-purpose Markdown parser, the EPUB exporter
// converts that subset directly to XHTML. Everything outside the subset is
// escaped as text, so a PDF glyph can never inject markup.

type epubBlockKind int

const (
	blockHeading epubBlockKind = iota
	blockParagraph
	blockList
	blockTable
	blockHTMLTable
	blockMath
	blockPageBreak
	blockImage
)

type epubBlock struct {
	kind epubBlockKind

	// heading / paragraph: inline HTML; heading also carries its level,
	// navigation anchor and the plain text used as a navigation label.
	level     int
	anchor    string
	text      string
	plainText string

	// list
	items   []string
	ordered bool
	start   int

	// GFM table: header cells plus body rows (inline HTML).
	header []string
	rows   [][]string

	// raw HTML table (already well-formed XHTML).
	raw string

	// display math lines, as raw LaTeX for mathHTML.
	math []string

	// page break marker (physical page number) or image reference.
	page     int
	imageSrc string
	imageAlt string
}

type epubChapter struct {
	title  string
	file   string
	blocks []epubBlock
}

type epubNavEntry struct {
	title    string
	href     string
	level    int
	children []*epubNavEntry
}

var (
	pageMarkerRe  = regexp.MustCompile(`^<!--\s*Page\s+([0-9]+)\s*-->$`)
	headingLineRe = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	orderedItemRe = regexp.MustCompile(`^([0-9]{1,3})([.)])\s+(.+)$`)
	bulletItemRe  = regexp.MustCompile(`^[-*]\s+(.+)$`)
	imageLineRe   = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)]+)\)$`)
	imageRe       = regexp.MustCompile(`!\[([^\]]*)\]\(([^)]+)\)`)
	linkRe        = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	inlineMathRe  = regexp.MustCompile(`\$([^$\n]+)\$`)
	tripleEmRe    = regexp.MustCompile(`\*\*\*([^*]+)\*\*\*`)
	doubleEmRe    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	singleEmRe    = regexp.MustCompile(`\*([^*]+)\*`)
)

// parseEPUBBlocks turns the exporter's Markdown into XHTML-ready blocks.
func parseEPUBBlocks(markdown string) []epubBlock {
	markdown = strings.ReplaceAll(markdown, "\r\n", "\n")
	lines := strings.Split(markdown, "\n")
	var blocks []epubBlock

	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		if m := pageMarkerRe.FindStringSubmatch(line); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				blocks = append(blocks, epubBlock{kind: blockPageBreak, page: n})
			}
			i++
			continue
		}
		if m := headingLineRe.FindStringSubmatch(line); m != nil {
			level := len(m[1])
			text := strings.TrimSpace(m[2])
			blocks = append(blocks, epubBlock{
				kind:      blockHeading,
				level:     level,
				text:      inlineHTML(text),
				plainText: plainText(text),
			})
			i++
			continue
		}
		if line == "$$" {
			var math []string
			i++
			for i < len(lines) && strings.TrimSpace(lines[i]) != "$$" {
				math = append(math, strings.TrimSpace(lines[i]))
				i++
			}
			if i < len(lines) {
				i++ // closing $$
			}
			blocks = append(blocks, epubBlock{kind: blockMath, math: math})
			continue
		}
		if strings.HasPrefix(line, "$$") && strings.HasSuffix(line, "$$") && len(line) >= 4 {
			body := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "$$"), "$$"))
			blocks = append(blocks, epubBlock{kind: blockMath, math: []string{body}})
			i++
			continue
		}
		if strings.HasPrefix(line, "<table") {
			var raw []string
			for i < len(lines) {
				raw = append(raw, lines[i])
				done := strings.Contains(lines[i], "</table>")
				i++
				if done {
					break
				}
			}
			blocks = append(blocks, epubBlock{kind: blockHTMLTable, raw: normalizeXHTMLTable(strings.Join(raw, "\n"))})
			continue
		}
		if strings.HasPrefix(line, "|") {
			var table []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				table = append(table, strings.TrimSpace(lines[i]))
				i++
			}
			blocks = append(blocks, parseGFMTable(table))
			continue
		}
		if item, ok := parseListItem(line); ok {
			block := epubBlock{kind: blockList, ordered: item.number > 0, start: item.number}
			if block.start <= 0 {
				block.start = 1
			}
			block.items = append(block.items, item.text)
			i++
			for i < len(lines) {
				next := strings.TrimSpace(lines[i])
				nitem, ok := parseListItem(next)
				if !ok || (nitem.number > 0) != block.ordered {
					break
				}
				block.items = append(block.items, nitem.text)
				i++
			}
			blocks = append(blocks, block)
			continue
		}
		if m := imageLineRe.FindStringSubmatch(line); m != nil {
			blocks = append(blocks, epubBlock{
				kind:     blockImage,
				imageAlt: m[1],
				imageSrc: imageBasename(m[2]),
			})
			i++
			continue
		}

		// A paragraph runs until a blank line or the start of another block.
		var para []string
		for i < len(lines) {
			text := strings.TrimSpace(lines[i])
			if text == "" || (len(para) > 0 && startsEPUBBlock(text)) {
				break
			}
			para = append(para, text)
			i++
		}
		if len(para) > 0 {
			blocks = append(blocks, epubBlock{kind: blockParagraph, text: inlineHTML(strings.Join(para, " "))})
		}
	}
	return blocks
}

func startsEPUBBlock(line string) bool {
	if line == "" || pageMarkerRe.MatchString(line) || headingLineRe.MatchString(line) ||
		line == "$$" || (strings.HasPrefix(line, "$$") && strings.HasSuffix(line, "$$")) ||
		strings.HasPrefix(line, "<table") || strings.HasPrefix(line, "|") ||
		imageLineRe.MatchString(line) {
		return true
	}
	_, ok := parseListItem(line)
	return ok
}

type epubListItem struct {
	number int // 0 for a bullet
	text   string
}

func parseListItem(line string) (epubListItem, bool) {
	if m := bulletItemRe.FindStringSubmatch(line); m != nil {
		return epubListItem{text: inlineHTML(strings.TrimSpace(m[1]))}, true
	}
	if m := orderedItemRe.FindStringSubmatch(line); m != nil {
		rest := strings.TrimSpace(m[3])
		// "2.1 Scope" is a section number, not step 2. Same rule as listItem.
		if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return epubListItem{}, false
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return epubListItem{}, false
		}
		return epubListItem{number: n, text: inlineHTML(rest)}, true
	}
	return epubListItem{}, false
}

// parseGFMTable converts a "| a | b |" table into header and body rows.
func parseGFMTable(lines []string) epubBlock {
	block := epubBlock{kind: blockTable}
	if len(lines) == 0 {
		return block
	}
	block.header = splitGFMRow(lines[0])
	for i := 0; i < len(block.header); i++ {
		block.header[i] = inlineHTML(block.header[i])
	}
	start := 1
	if len(lines) > 1 && isGFMSeparator(lines[1]) {
		start = 2
	}
	for _, line := range lines[start:] {
		if isGFMSeparator(line) {
			continue
		}
		row := splitGFMRow(line)
		for i := range row {
			row[i] = inlineHTML(row[i])
		}
		block.rows = append(block.rows, row)
	}
	return block
}

func isGFMSeparator(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	dashes := 0
	for _, r := range line {
		switch r {
		case '-':
			dashes++
		case '|', ':', ' ':
		default:
			return false
		}
	}
	return dashes > 0
}

// splitGFMRow splits a table row on unescaped pipes and unescapes "\|".
func splitGFMRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	var cells []string
	var cur strings.Builder
	escaped := false
	for _, r := range line {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			cur.WriteRune(r)
			continue
		}
		if r == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	for i := range cells {
		cells[i] = strings.ReplaceAll(cells[i], `\|`, "|")
	}
	return cells
}

// buildEPUBChapters parses the Markdown, splits it into chapters at headings
// up to chapterLevel and builds the navigation tree. Every heading gets an
// anchor so the table of contents can link straight to it.
func buildEPUBChapters(markdown, docTitle string, chapterLevel int) ([]*epubChapter, []*epubNavEntry) {
	if chapterLevel < 1 {
		chapterLevel = 1
	}
	if chapterLevel > 6 {
		chapterLevel = 6
	}
	blocks := parseEPUBBlocks(markdown)

	section := 0
	for i := range blocks {
		if blocks[i].kind == blockHeading {
			section++
			blocks[i].anchor = fmt.Sprintf("sec-%d", section)
		}
	}

	var chapters []*epubChapter
	cur := &epubChapter{title: docTitle}
	for _, block := range blocks {
		if block.kind == blockHeading && block.level <= chapterLevel {
			// A page-break marker immediately before the heading starts the
			// new chapter's page, not the previous chapter's last page.
			carry := trailingPageBreaks(cur.blocks)
			if len(carry) > 0 {
				cur.blocks = cur.blocks[:len(cur.blocks)-len(carry)]
			}
			if chapterHasContent(cur) {
				chapters = append(chapters, cur)
			}
			cur = &epubChapter{title: plainHeading(block), blocks: carry}
		}
		cur.blocks = append(cur.blocks, block)
	}
	if chapterHasContent(cur) || len(chapters) == 0 {
		chapters = append(chapters, cur)
	}
	if len(chapters) == 0 {
		chapters = append(chapters, &epubChapter{title: docTitle})
	}
	for i, chapter := range chapters {
		chapter.file = fmt.Sprintf("ch%03d.xhtml", i+1)
		if strings.TrimSpace(chapter.title) == "" {
			chapter.title = docTitle
		}
	}

	// Navigation follows document order. A chapter without a heading (front
	// matter) gets a synthetic top-level entry so it is never unreachable.
	var entries []*epubNavEntry
	for _, chapter := range chapters {
		hasHeading := false
		for _, block := range chapter.blocks {
			if block.kind != blockHeading {
				continue
			}
			hasHeading = true
			entries = append(entries, &epubNavEntry{
				title: block.plainText,
				href:  chapter.file + "#" + block.anchor,
				level: block.level,
			})
		}
		if !hasHeading && chapterHasContent(chapter) {
			entries = append(entries, &epubNavEntry{
				title: chapter.title,
				href:  chapter.file,
				level: 1,
			})
		}
	}
	if len(entries) == 0 {
		entries = append(entries, &epubNavEntry{title: docTitle, href: chapters[0].file, level: 1})
	}
	return chapters, buildNavTree(entries)
}

func chapterHasContent(chapter *epubChapter) bool {
	for _, block := range chapter.blocks {
		if block.kind != blockPageBreak {
			return true
		}
	}
	return false
}

// trailingPageBreaks returns the page-break blocks at the end of blocks.
func trailingPageBreaks(blocks []epubBlock) []epubBlock {
	i := len(blocks)
	for i > 0 && blocks[i-1].kind == blockPageBreak {
		i--
	}
	return blocks[i:]
}

func plainHeading(block epubBlock) string {
	return block.plainText
}

func plainText(s string) string {
	return plain(stripInlineMarkup(s))
}

func buildNavTree(entries []*epubNavEntry) []*epubNavEntry {
	var roots []*epubNavEntry
	var stack []*epubNavEntry
	for _, entry := range entries {
		for len(stack) > 0 && stack[len(stack)-1].level >= entry.level {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, entry)
		} else {
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, entry)
		}
		stack = append(stack, entry)
	}
	return roots
}

// inlineHTML renders one Markdown inline span as escaped XHTML. Images are
// pointed at the EPUB's images/ directory; math, emphasis and links are kept.
func inlineHTML(s string) string {
	// Extract math from the raw source before escaping: mathHTML needs the
	// LaTeX commands intact, and a formula must not be parsed as emphasis.
	var math []string
	var protected strings.Builder
	for {
		loc := inlineMathRe.FindStringIndex(s)
		if loc == nil {
			protected.WriteString(escapeXML(s))
			break
		}
		protected.WriteString(escapeXML(s[:loc[0]]))
		body := s[loc[0]+1 : loc[1]-1]
		math = append(math, mathHTML(body))
		protected.WriteString("\x00M" + strconv.Itoa(len(math)-1) + "\x00")
		s = s[loc[1]:]
	}
	escaped := protected.String()

	escaped = imageRe.ReplaceAllStringFunc(escaped, func(m string) string {
		parts := imageRe.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		return `<img src="images/` + imageBasename(parts[2]) + `" alt="` + parts[1] + `"/>`
	})
	escaped = linkRe.ReplaceAllString(escaped, `<a href="$2">$1</a>`)

	escaped = tripleEmRe.ReplaceAllString(escaped, `<strong><em>$1</em></strong>`)
	escaped = doubleEmRe.ReplaceAllString(escaped, `<strong>$1</strong>`)
	escaped = singleEmRe.ReplaceAllString(escaped, `<em>$1</em>`)

	for i, body := range math {
		escaped = strings.Replace(escaped, "\x00M"+strconv.Itoa(i)+"\x00",
			`<span class="math">`+body+`</span>`, 1)
	}
	return escaped
}

// imageBasename reduces a Markdown image path to the file name used in the
// EPUB manifest. ImagesSidecar links carry no directory because the exporter
// sets ImageDir to "", but a caller-supplied prefix must not leak through.
func imageBasename(src string) string {
	src = strings.TrimSpace(src)
	if i := strings.LastIndexAny(src, `/\`); i >= 0 {
		src = src[i+1:]
	}
	return src
}

// escapeXML escapes text for XML content and attributes, dropping code points
// XML 1.0 does not allow (which would make the XHTML unparseable).
func escapeXML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&#34;")
		case '\'':
			b.WriteString("&#39;")
		default:
			if validXMLRune(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func validXMLRune(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return true
	case r >= 0x20 && r <= 0xD7FF:
		return true
	case r >= 0xE000 && r <= 0xFFFD:
		return true
	case r >= 0x10000 && r <= 0x10FFFF:
		return true
	}
	return false
}

// normalizeXHTMLTable repairs the two non-XHTML tags the table renderer
// emits. All table text is already HTML-escaped by that renderer.
func normalizeXHTMLTable(raw string) string {
	raw = strings.ReplaceAll(raw, "<br>", "<br/>")
	raw = strings.ReplaceAll(raw, "<br />", "<br/>")
	raw = strings.ReplaceAll(raw, "<hr>", "<hr/>")
	raw = strings.ReplaceAll(raw, "<hr />", "<hr/>")
	return raw
}

// stripInlineMarkup removes the Markdown emphasis/link syntax from a heading
// so it can be used as a navigation label.
func stripInlineMarkup(s string) string {
	s = imageRe.ReplaceAllString(s, "")
	s = linkRe.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "***", "")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "*", "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.Join(strings.Fields(s), " ")
}

func plain(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
