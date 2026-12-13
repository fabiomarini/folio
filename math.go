package folio

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Math formatting. A PDF has no notion of a formula, but TeX-set math keeps
// its font identity in the text layer: Computer Modern (CMR, CMMI, CMSY,
// CMBX, CMEX) and the AMS blackboard/script faces. Runs in those faces are
// converted to LaTeX and wrapped in $...$ (inline) or $$...$$ (display).
//
// The reconstruction is structural, not semantic: scripts come from the
// baseline offset and size of a run, and operators from their Unicode glyph.
// Stacked fractions and radicals are kept as separate display blocks; the
// extractor never guesses a fraction bar that is not in the text layer.

// mathFonts are the TeX math families. The list is deliberately narrow:
// ordinary body fonts are never reformatted as math.
var mathFonts = []string{"CMR", "CMBX", "CMMI", "CMSY", "CMEX", "CMBSY", "CMSL", "CMSS", "CMTT", "MSBM", "MSAM", "MSYM", "EUFM", "EUSM", "RSFS"}

func isMathFont(font string) bool {
	upper := strings.ToUpper(font)
	for _, prefix := range mathFonts {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// mathVariable is one token of a math run: a symbol or a word.
type mathVariable struct {
	text string
	size float64
	y    float64
	font string
}

// mathLatex converts a sequence of math runs to LaTeX. Scripts are recognised
// by their smaller size and baseline offset; a run of same-side scripts is
// emitted as one group, so R, d_model and d_k stay valid even where the text
// layer flattens the nesting.
func mathLatex(runs []pdfRun) string {
	atoms := mathAtoms(runs)
	if len(atoms) == 0 {
		return ""
	}
	baseSize, baseY := 0.0, atoms[0].y
	for _, a := range atoms {
		if a.size > baseSize {
			baseSize, baseY = a.size, a.y
		}
	}
	var b strings.Builder
	writeAtom := func(text string) {
		if text == "" {
			return
		}
		if b.Len() > 0 && needsMathSpace(b.String(), text) {
			b.WriteString(" ")
		}
		b.WriteString(text)
	}
	var sub, sup []string
	flushScripts := func() {
		if len(sub) > 0 {
			b.WriteString("_{" + strings.Join(sub, " ") + "}")
			sub = nil
		}
		if len(sup) > 0 {
			b.WriteString("^{" + strings.Join(sup, " ") + "}")
			sup = nil
		}
	}
	for _, a := range atoms {
		switch {
		case a.size >= baseSize*0.9:
			flushScripts()
			writeAtom(a.text)
		case math.Abs(a.y-baseY) <= 0.5:
			writeAtom(a.text)
		case a.y > baseY:
			sup = append(sup, a.text)
		default:
			sub = append(sub, a.text)
		}
	}
	flushScripts()
	return strings.TrimSpace(b.String())
}

// needsMathSpace keeps the source readable without changing its rendering:
// TeX ignores spaces in math mode, but a space between two words makes the
// emitted Markdown legible.
func needsMathSpace(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	last := prev[len(prev)-1]
	first := next[0]
	return !strings.ContainsRune("_^{(", rune(last)) && !strings.ContainsRune("_^})([,;:.", rune(first))
}

// mathAtoms splits runs into symbols and words, mapping each glyph to LaTeX.
func mathAtoms(runs []pdfRun) []mathVariable {
	var out []mathVariable
	for _, r := range runs {
		y := runBaseline(r)
		for _, tok := range splitMathText(r.text) {
			text := mathToken(tok, r.font)
			if text == "" {
				continue
			}
			out = append(out, mathVariable{text: text, size: r.size, y: y, font: r.font})
		}
	}
	return out
}

func runBaseline(r pdfRun) float64 {
	if len(r.glyphs) == 0 {
		return 0
	}
	return r.glyphs[0].y
}

// splitMathText divides a run into alphabetic words, digit groups and single
// symbols. A word in a roman math face becomes \mathrm{...}; a word in the
// math italic face stays italic.
func splitMathText(text string) []string {
	var out []string
	var word []rune
	flush := func() {
		if len(word) > 0 {
			out = append(out, string(word))
			word = nil
		}
	}
	for _, r := range text {
		if unicode.IsSpace(r) {
			flush()
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word = append(word, r)
			continue
		}
		flush()
		out = append(out, string(r))
	}
	flush()
	return out
}

func mathToken(tok, font string) string {
	if tok == "" {
		return ""
	}
	upper := strings.ToUpper(font)
	// TeX's extension font encodes the big operators as ASCII letters.
	if strings.HasPrefix(upper, "CMEX") {
		switch tok {
		case "P":
			return `\sum `
		case "Q":
			return `\prod `
		case "R":
			return `\int `
		}
	}
	if sym, ok := mathSymbols[tok]; ok {
		return sym
	}
	letters := true
	for _, r := range tok {
		if !unicode.IsLetter(r) {
			letters = false
			break
		}
	}
	if letters {
		lower := strings.ToLower(tok)
		if fn, ok := mathFunctions[lower]; ok {
			return fn
		}
		switch {
		case strings.HasPrefix(upper, "CMBX"), strings.HasPrefix(upper, "CMB"):
			return `\mathbf{` + tok + `}`
		case strings.HasPrefix(upper, "MSBM"):
			return `\mathbb{` + tok + `}`
		case strings.HasPrefix(upper, "CMMI"), strings.HasPrefix(upper, "CMSY"):
			return tok
		case lower == "softmax":
			return `\operatorname{softmax}`
		default:
			return `\mathrm{` + tok + `}`
		}
	}
	if strings.HasPrefix(upper, "CMBX") {
		return `\mathbf{` + tok + `}`
	}
	return tok
}

// mathFunctions are words set upright in math that TeX treats as operators.
var mathFunctions = map[string]string{
	"sin": `\sin `,
	"cos": `\cos `,
	"tan": `\tan `,
	"log": `\log `,
	"ln":  `\ln `,
	"exp": `\exp `,
	"max": `\max `,
	"min": `\min `,
	"lim": `\lim `,
	"sup": `\sup `,
	"inf": `\inf `,
	"det": `\det `,
	"gcd": `\gcd `,
	"arg": `\arg `,
}

var mathSymbols = map[string]string{
	"√": `\surd `,
	"·": `\cdot `,
	"⋅": `\cdot `,
	"×": `\times `,
	"−": "-",
	"–": "-",
	"—": "-",
	"∈": `\in `,
	"∉": `\notin `,
	"≤": `\leq `,
	"≥": `\geq `,
	"≠": `\neq `,
	"≈": `\approx `,
	"∼": `\sim `,
	"≃": `\simeq `,
	"≡": `\equiv `,
	"≪": `\ll `,
	"≫": `\gg `,
	"→": `\to `,
	"←": `\leftarrow `,
	"↦": `\mapsto `,
	"∞": `\infty `,
	"∑": `\sum `,
	"∏": `\prod `,
	"∫": `\int `,
	"∂": `\partial `,
	"∇": `\nabla `,
	"±": `\pm `,
	"∓": `\mp `,
	"∘": `\circ `,
	"…": `\ldots `,
	"⋯": `\cdots `,
	"⟨": `\langle `,
	"⟩": `\rangle `,
	"∗": "*",
	"′": "'",
	"″": "''",
	"α": `\alpha `,
	"β": `\beta `,
	"γ": `\gamma `,
	"δ": `\delta `,
	"ϵ": `\epsilon `,
	"ε": `\varepsilon `,
	"ζ": `\zeta `,
	"η": `\eta `,
	"θ": `\theta `,
	"ι": `\iota `,
	"κ": `\kappa `,
	"λ": `\lambda `,
	"μ": `\mu `,
	"ν": `\nu `,
	"ξ": `\xi `,
	"π": `\pi `,
	"ρ": `\rho `,
	"σ": `\sigma `,
	"τ": `\tau `,
	"υ": `\upsilon `,
	"φ": `\phi `,
	"χ": `\chi `,
	"ψ": `\psi `,
	"ω": `\omega `,
	"Γ": `\Gamma `,
	"Δ": `\Delta `,
	"Θ": `\Theta `,
	"Λ": `\Lambda `,
	"Ξ": `\Xi `,
	"Π": `\Pi `,
	"Σ": `\Sigma `,
	"Υ": `\Upsilon `,
	"Φ": `\Phi `,
	"Ψ": `\Psi `,
	"Ω": `\Omega `,
	"ℝ": `\mathbb{R} `,
}

// mathConnector reports a punctuation run that belongs inside an inline math
// span when it sits between two math runs ("W , W", "x = y").
func mathConnector(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 2 {
		return false
	}
	for _, r := range text {
		switch r {
		case ',', ';', ':', '=', '+', '-', '(', ')', '[', ']', '/', '|', '<', '>':
		default:
			return false
		}
	}
	return true
}

// wrapMathRuns replaces each inline math span with a single pseudo-run whose
// text is already $...$ so the emphasis and spacing pass treats it as text.
func wrapMathRuns(runs []pdfRun, lineSize float64) []pdfRun {
	var out []pdfRun
	for i := 0; i < len(runs); {
		r := runs[i]
		if !isMathStart(r) {
			out = append(out, r)
			i++
			continue
		}
		j := i + 1
		for j < len(runs) {
			next := runs[j]
			if strings.TrimSpace(next.text) == "" {
				j++
				continue
			}
			if isMathFont(next.font) || next.size < lineSize*0.85 {
				j++
				continue
			}
			if mathConnector(next.text) && j+1 < len(runs) &&
				(isMathFont(runs[j+1].font) || runs[j+1].size < lineSize*0.85) {
				j++
				continue
			}
			break
		}
		group := runs[i:j]
		latex := mathLatex(group)
		if latex == "" {
			out = append(out, r)
			i++
			continue
		}
		last := group[len(group)-1]
		lead, trail := "", ""
		if strings.HasPrefix(r.text, " ") {
			lead = " "
		}
		if strings.HasSuffix(last.text, " ") {
			trail = " "
		}
		out = append(out, pdfRun{
			text: lead + "$" + latex + "$" + trail, size: lineSize,
			x: r.x, w: last.x + last.w - r.x,
		})
		i = j
	}
	return out
}

// isMathStart reports a run that begins an inline math span. Footnote markers
// are set in a math font but are not math.
func isMathStart(r pdfRun) bool {
	if !isMathFont(r.font) || strings.TrimSpace(r.text) == "" {
		return false
	}
	for _, c := range r.text {
		switch c {
		case '*', '∗', '†', '‡', '§', '¶', ' ', '\t':
		default:
			return true
		}
	}
	return false
}

// attachMathSymbols moves a lone raised math symbol (a radical or a big
// operator whose glyph sits above the baseline) onto the prose line below it.
// Its text layer baseline is higher than the line it belongs to, so it would
// otherwise break the sentence into its own display block.
func attachMathSymbols(lines []pdfLine) {
	for i := 0; i+1 < len(lines); i++ {
		sym := &lines[i]
		if sym.size <= 0 || len(sym.runs) == 0 || !mathOnlySymbolLine(*sym) {
			continue
		}
		j := i + 1
		for j < len(lines) && (lines[j].size <= 0 || len(lines[j].runs) == 0) {
			j++
		}
		if j >= len(lines) {
			break
		}
		next := &lines[j]
		if mathCharRatio(*next) >= 0.6 {
			continue // a real formula, not prose
		}
		if math.Abs(sym.y-next.y) > next.size*0.9 {
			continue
		}
		if !runsNearTol(next, sym.runs, next.size*2) {
			continue
		}
		next.runs = append(next.runs, sym.runs...)
		sort.SliceStable(next.runs, func(a, b int) bool { return next.runs[a].x < next.runs[b].x })
		next.size = lineSize(next.runs)
		sym.runs = nil
		sym.size = 0
	}
}

// mathOnlySymbolLine reports a line that is a single short math marker.
func mathOnlySymbolLine(line pdfLine) bool {
	n := 0
	for _, r := range line.runs {
		if strings.TrimSpace(r.text) == "" {
			continue
		}
		if !isMathFont(r.font) {
			return false
		}
		n += len([]rune(strings.TrimSpace(r.text)))
	}
	return n > 0 && n <= 3
}

// mathCharRatio is the share of a line's characters set in a math face.
func mathCharRatio(line pdfLine) float64 {
	mathChars, total := 0, 0
	for _, r := range line.runs {
		for _, c := range r.text {
			if unicode.IsSpace(c) {
				continue
			}
			total++
			if isMathFont(r.font) {
				mathChars++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return float64(mathChars) / float64(total)
}

// equationNumber matches a display formula's number, e.g. "(1)" or "(12a)".
var equationNumber = regexp.MustCompile(`^\((\d+[a-zA-Z]?)\)$`)

// displayMath renders a line that is mostly math as a $$...$$ block. It
// returns false for prose with a few inline symbols.
func displayMath(line pdfLine, body float64) (string, bool) {
	if len(line.runs) == 0 || line.heading > 0 {
		return "", false
	}
	if _, isItem := listItem(line.text()); isItem {
		return "", false
	}
	if mathCharRatio(line) < 0.6 {
		return "", false
	}
	runs := line.runs
	tag := ""
	if n := len(runs); n > 1 && !isMathFont(runs[n-1].font) {
		if m := equationNumber.FindStringSubmatch(strings.TrimSpace(runs[n-1].text)); m != nil {
			tag = m[1]
			runs = runs[:n-1]
		}
	}
	latex := mathLatex(runs)
	if latex == "" {
		return "", false
	}
	var b strings.Builder
	b.WriteString("$$\n")
	b.WriteString(latex)
	if tag != "" {
		b.WriteString(` \tag{` + tag + `}`)
	}
	b.WriteString("\n$$")
	return b.String(), true
}
