package folio

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The EPUB pipeline receives the small LaTeX subset built by mathLatex. EPUB
// readers do not typeset TeX, and MathML support is uneven on e-ink devices,
// so this file renders that subset as ordinary XHTML: Unicode operators,
// italic variables, upright function names, and real superscript/subscript
// elements. Every reader can display the result.

var latexTagRe = regexp.MustCompile(`\\tag\{([^{}]*)\}`)

// mathHTML converts one LaTeX math expression to XHTML.
func mathHTML(latex string) string {
	latex = strings.TrimSpace(latex)
	tag := ""
	if m := latexTagRe.FindStringSubmatch(latex); m != nil {
		tag = strings.TrimSpace(m[1])
		latex = strings.TrimSpace(latexTagRe.ReplaceAllString(latex, ""))
	}
	p := &mathParser{src: latex}
	out := normalizeMathSpaces(p.renderSeq(0, false))
	if tag != "" {
		out += ` <span class="eqno">(` + escapeXML(tag) + `)</span>`
	}
	return out
}

type mathParser struct {
	src string
	pos int
}

// renderSeq renders tokens until stop (or the end of the expression).
func (p *mathParser) renderSeq(stop byte, upright bool) string {
	var b strings.Builder
	space := func() {
		if b.Len() == 0 {
			return
		}
		s := b.String()
		if s[len(s)-1] != ' ' {
			b.WriteByte(' ')
		}
	}

	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if stop != 0 && c == stop {
			p.pos++
			return strings.TrimSpace(b.String())
		}
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			space()
			p.pos++
		case c == '{':
			p.pos++
			b.WriteString(p.renderSeq('}', upright))
		case c == '}':
			p.pos++
			return strings.TrimSpace(b.String())
		case c == '\\':
			b.WriteString(p.renderCommand(upright))
		case c == '_' || c == '^':
			p.pos++
			arg := tightMath(p.renderScript(upright))
			if arg == "" {
				continue
			}
			if c == '_' {
				b.WriteString("<sub>" + arg + "</sub>")
			} else {
				b.WriteString("<sup>" + arg + "</sup>")
			}
		case c == '\'':
			p.pos++
			b.WriteString("<sup>′</sup>")
		case c == '.' && strings.HasPrefix(p.src[p.pos:], "..."):
			p.pos += 3
			b.WriteString("…")
		case c < utf8.RuneSelf:
			b.WriteString(p.renderASCII(c, upright))
		default:
			b.WriteString(p.renderUnicode(upright))
		}
	}
	return strings.TrimSpace(b.String())
}

func (p *mathParser) renderASCII(c byte, upright bool) string {
	if isASCIILetter(c) {
		start := p.pos
		for p.pos < len(p.src) && isASCIILetter(p.src[p.pos]) {
			p.pos++
		}
		return mathLetters(p.src[start:p.pos], upright)
	}
	if c >= '0' && c <= '9' {
		start := p.pos
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
		return p.src[start:p.pos]
	}
	p.pos++
	switch c {
	case '=':
		return " = "
	case '+':
		return " + "
	case '-':
		return " − "
	case '<':
		return " &lt; "
	case '>':
		return " &gt; "
	case ',':
		return ", "
	case ';':
		return "; "
	case ':':
		return ": "
	case '*':
		return " ∗ "
	case '(', ')', '[', ']', '|', '/', '!', '?':
		return string(c)
	case '.':
		return "."
	case '&':
		return "&amp;"
	default:
		return escapeXML(string(c))
	}
}

func (p *mathParser) renderUnicode(upright bool) string {
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	if unicode.IsLetter(r) {
		return mathLetters(string(r), upright)
	}
	switch r {
	case '−':
		return " − "
	case '·', '⋅':
		return " · "
	case '×':
		return " × "
	case '√':
		return "√"
	case '∑', '∏', '∫', '∮', '⋃', '⋂':
		return `<span class="big">` + escapeXML(string(r)) + `</span>`
	}
	return escapeXML(string(r))
}

func mathLetters(word string, upright bool) string {
	if word == "" {
		return ""
	}
	if upright {
		return escapeXML(word)
	}
	return "<i>" + escapeXML(word) + "</i>"
}

// renderCommand renders a backslash command and its argument, if any.
func (p *mathParser) renderCommand(upright bool) string {
	p.pos++ // backslash
	if p.pos >= len(p.src) {
		return ""
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	if !unicode.IsLetter(r) {
		p.pos += size
		switch r {
		case ',', ';', ':', ' ':
			return " "
		case '!':
			return ""
		case '{', '}':
			return escapeXML(string(r))
		case '\\':
			return ""
		default:
			return escapeXML(string(r))
		}
	}
	start := p.pos
	for p.pos < len(p.src) {
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		if !unicode.IsLetter(r) {
			break
		}
		p.pos += size
	}
	return p.renderNamedCommand(p.src[start:p.pos], upright)
}

func (p *mathParser) renderNamedCommand(name string, upright bool) string {
	switch name {
	case "mathrm", "operatorname", "text", "textrm", "textnormal", "mbox":
		return p.braced(true)
	case "mathbf":
		return "<b>" + p.braced(true) + "</b>"
	case "mathbb":
		return doubleStruckHTML(p.bracedRaw())
	case "mathit", "mathcal", "mathscr", "mathfrak":
		return p.braced(false)
	case "tag":
		// Normally removed by mathHTML; keep the label if it survives.
		return `<span class="eqno">(` + p.braced(true) + `)</span>`
	case "frac", "dfrac", "tfrac":
		num := p.braced(false)
		den := p.braced(false)
		return `<span class="frac"><span class="num">` + num +
			`</span><span class="den">` + den + `</span></span>`
	case "sqrt":
		index := ""
		if p.peek('[') {
			p.pos++
			index = p.renderSeq(']', false)
		}
		body := p.braced(false)
		if index != "" {
			return `<sup>` + index + `</sup>√<span class="radicand">` + body + `</span>`
		}
		return `√<span class="radicand">` + body + `</span>`
	case "left", "right":
		return p.renderDelimiter()
	case "begin", "end":
		_ = p.braced(true)
		return ""
	case "quad":
		return " "
	case "qquad":
		return "  "
	}

	switch name {
	case "sum", "prod", "int", "oint", "bigcup", "bigcap":
		return `<span class="big">` + escapeXML(bigOperator(name)) + `</span>`
	}
	if fn, ok := latexFunctions["\\"+name]; ok {
		return `<span class="fn">` + escapeXML(fn) + `</span>`
	}
	if sym, ok := latexToUnicode["\\"+name]; ok {
		if spacedMathCommands["\\"+name] {
			return " " + escapeXML(sym) + " "
		}
		return escapeXML(sym)
	}
	// Unknown command: show its argument (or its name) rather than a
	// backslash sequence the reader cannot interpret.
	if inner := p.braced(true); inner != "" {
		return escapeXML(name) + inner
	}
	return escapeXML(name)
}

func (p *mathParser) renderScript(upright bool) string {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return ""
	}
	switch p.src[p.pos] {
	case '{':
		p.pos++
		return p.renderSeq('}', upright)
	case '\\':
		return p.renderCommand(upright)
	}
	return p.renderOneAtom(upright)
}

func (p *mathParser) renderOneAtom(upright bool) string {
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	if unicode.IsLetter(r) {
		return mathLetters(string(r), upright)
	}
	if unicode.IsDigit(r) {
		return escapeXML(string(r))
	}
	return escapeXML(string(r))
}

// braced renders a following {group} (or one atom) and consumes it.
func (p *mathParser) braced(upright bool) string {
	p.skipSpaces()
	if p.pos < len(p.src) && p.src[p.pos] == '{' {
		p.pos++
		return p.renderSeq('}', upright)
	}
	return p.renderScript(upright)
}

// bracedRaw returns the raw text of a following {group}, without rendering.
func (p *mathParser) bracedRaw() string {
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] != '{' {
		return p.renderOneRaw()
	}
	start := p.pos + 1
	depth := 1
	for p.pos = start; p.pos < len(p.src); p.pos++ {
		switch p.src[p.pos] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				raw := p.src[start:p.pos]
				p.pos++
				return raw
			}
		}
	}
	return p.src[start:]
}

func (p *mathParser) renderOneRaw() string {
	if p.pos >= len(p.src) {
		return ""
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	return string(r)
}

func (p *mathParser) renderDelimiter() string {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return ""
	}
	if p.src[p.pos] == '\\' {
		p.pos++
		if p.pos < len(p.src) {
			r, size := utf8.DecodeRuneInString(p.src[p.pos:])
			p.pos += size
			if r == '{' || r == '}' {
				return escapeXML(string(r))
			}
			return escapeXML(string(r))
		}
		return ""
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	if r == '.' {
		return ""
	}
	return escapeXML(string(r))
}

func (p *mathParser) peek(c byte) bool {
	p.skipSpaces()
	return p.pos < len(p.src) && p.src[p.pos] == c
}

func (p *mathParser) skipSpaces() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func bigOperator(name string) string {
	switch name {
	case "sum":
		return "∑"
	case "prod":
		return "∏"
	case "int":
		return "∫"
	case "oint":
		return "∮"
	case "bigcup":
		return "⋃"
	case "bigcap":
		return "⋂"
	}
	return name
}

// latexFunctions inverts mathFunctions: "\sin" -> "sin".
var latexFunctions = func() map[string]string {
	out := make(map[string]string, len(mathFunctions))
	for name, cmd := range mathFunctions {
		out[strings.TrimSpace(cmd)] = name
	}
	return out
}()

// latexToUnicode inverts the single-symbol entries in mathSymbols.
var latexToUnicode = func() map[string]string {
	out := make(map[string]string, len(mathSymbols))
	for uni, cmd := range mathSymbols {
		cmd = strings.TrimSpace(cmd)
		if !strings.HasPrefix(cmd, `\`) || strings.ContainsAny(cmd, "{}") {
			continue
		}
		if _, exists := out[cmd]; !exists {
			out[cmd] = uni
		}
	}
	return out
}()

var spacedMathCommands = map[string]bool{
	`\cdot`: true, `\times`: true, `\pm`: true, `\mp`: true, `\circ`: true,
	`\in`: true, `\notin`: true, `\leq`: true, `\geq`: true, `\neq`: true,
	`\approx`: true, `\sim`: true, `\simeq`: true, `\equiv`: true,
	`\ll`: true, `\gg`: true, `\to`: true, `\leftarrow`: true, `\mapsto`: true,
}

var doubleStruckRunes = map[rune]rune{
	'C': 'ℂ', 'H': 'ℍ', 'N': 'ℕ', 'P': 'ℙ', 'Q': 'ℚ', 'R': 'ℝ', 'Z': 'ℤ',
	'1': '𝟙',
}

func doubleStruckHTML(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if mapped, ok := doubleStruckRunes[r]; ok {
			b.WriteRune(mapped)
		} else {
			b.WriteRune(r)
		}
	}
	return escapeXML(b.String())
}

// tightMath removes operator padding inside a script, where "i = 1" would be
// unnecessarily wide ("i=1" is the conventional set notation).
func tightMath(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, " = ", "=")
	s = strings.ReplaceAll(s, " + ", "+")
	s = strings.ReplaceAll(s, " − ", "−")
	s = strings.ReplaceAll(s, " < ", "<")
	s = strings.ReplaceAll(s, " > ", ">")
	return s
}

// normalizeMathSpaces collapses the spaces the renderer inserts while keeping
// HTML tags intact (their attributes contain single spaces only), and pulls
// closing punctuation back against the preceding token.
func normalizeMathSpaces(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for _, pair := range [][2]string{
		{" )", ")"}, {" ]", "]"}, {" ,", ","}, {" .", "."}, {" ;", ";"}, {" :", ":"},
		{"( ", "("}, {"[ ", "["}, {"√ ", "√"},
		{" <sub>", "<sub>"}, {" <sup>", "<sup>"},
	} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}
