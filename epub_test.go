package folio

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestParseEPUBBlocks(t *testing.T) {
	markdown := `<!-- Page 1 -->
# Chapter One

Intro with <tag> & "quotes" and **bold** and *italic* and $x^2$.

- item one
- item two
1. step one
2. step two

| A | B |
| --- | --- |
| x\|y | **bold** |

$$a < b$$

![Image from page 1](page-001-1.png)

<!-- Page 2 -->
## Section Two

Body text.
`
	blocks := parseEPUBBlocks(markdown)
	var kinds []epubBlockKind
	for _, block := range blocks {
		kinds = append(kinds, block.kind)
	}
	want := []epubBlockKind{
		blockPageBreak, blockHeading, blockParagraph, blockList, blockList,
		blockTable, blockMath, blockImage, blockPageBreak, blockHeading, blockParagraph,
	}
	if len(kinds) != len(want) {
		t.Fatalf("block count = %d (%v), want %d", len(kinds), kinds, len(want))
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("block %d = %v, want %v (all: %v)", i, kinds[i], want[i], kinds)
		}
	}

	para := blocks[2].text
	for _, want := range []string{
		"&lt;tag&gt;", "&amp;", "<strong>bold</strong>", "<em>italic</em>",
		`<span class="math"><i>x</i><sup>2</sup></span>`,
	} {
		if !strings.Contains(para, want) {
			t.Errorf("paragraph missing %q:\n%s", want, para)
		}
	}

	if blocks[3].ordered || len(blocks[3].items) != 2 {
		t.Errorf("bullet list = %+v", blocks[3])
	}
	if !blocks[4].ordered || blocks[4].start != 1 || len(blocks[4].items) != 2 {
		t.Errorf("ordered list = %+v", blocks[4])
	}
	if got := blocks[5].header; len(got) != 2 || got[0] != "A" || got[1] != "B" {
		t.Errorf("table header = %v", got)
	}
	if len(blocks[5].rows) != 1 || blocks[5].rows[0][0] != "x|y" ||
		blocks[5].rows[0][1] != "<strong>bold</strong>" {
		t.Errorf("table row = %v", blocks[5].rows)
	}
	if len(blocks[6].math) != 1 || blocks[6].math[0] != "a < b" {
		t.Errorf("math = %v", blocks[6].math)
	}
	if blocks[7].imageSrc != "page-001-1.png" || blocks[7].imageAlt != "Image from page 1" {
		t.Errorf("image block = %+v", blocks[7])
	}
}

func TestBuildEPUBChapters(t *testing.T) {
	markdown := `<!-- Page 1 -->
# Chapter One

Body one.

## Section Two

Body two.

<!-- Page 3 -->
# Chapter Three

Body three.
`
	chapters, nav := buildEPUBChapters(markdown, "Book", 1)
	if len(chapters) != 2 {
		t.Fatalf("chapters = %d, want 2", len(chapters))
	}
	if chapters[0].title != "Chapter One" || chapters[1].title != "Chapter Three" {
		t.Errorf("chapter titles = %q / %q", chapters[0].title, chapters[1].title)
	}
	if chapters[0].file != "ch001.xhtml" || chapters[1].file != "ch002.xhtml" {
		t.Errorf("chapter files = %q / %q", chapters[0].file, chapters[1].file)
	}
	if len(chapters[1].blocks) == 0 || chapters[1].blocks[0].kind != blockPageBreak ||
		chapters[1].blocks[0].page != 3 {
		t.Errorf("page marker before the heading did not move to chapter two: %+v", chapters[1].blocks)
	}
	if len(nav) != 2 || len(nav[0].children) != 1 || nav[0].children[0].title != "Section Two" {
		t.Errorf("nav tree = %+v", nav)
	}

	two, _ := buildEPUBChapters(markdown, "Book", 2)
	if len(two) != 3 {
		t.Errorf("chapters at level 2 = %d, want 3", len(two))
	}
}

func TestMathHTML(t *testing.T) {
	cases := []struct {
		latex string
		want  []string
	}{
		{
			`QK^{T}`,
			[]string{`<i>QK</i><sup><i>T</i></sup>`},
		},
		{
			`\mathrm{Attention}(Q, K, V) = \operatorname{softmax}(\surd ) V \tag{1}`,
			[]string{
				`Attention`, `<i>Q</i>`, `softmax`, `√`,
				`<span class="eqno">(1)</span>`,
			},
		},
		{
			`d_{k}`,
			[]string{`<i>d</i><sub><i>k</i></sub>`},
		},
		{
			`\mathrm{MultiHead}(Q, K, V) = \mathrm{Concat}(\mathrm{head}_{1},..., \mathrm{head}_{\mathrm{h}}) W^{O}`,
			[]string{
				`MultiHead`, `Concat`, `head<sub>1</sub>`, `…`,
				`head<sub>h</sub>`, `<i>W</i><sup><i>O</i></sup>`,
			},
		},
		{
			`\mathbf{z} =(z_{1},..., z_{n})`,
			[]string{`<b>z</b>`, `<i>z</i><sub>1</sub>`, `<i>z</i><sub><i>n</i></sub>`},
		},
		{
			`\sum_{i=1}^{n} x_i`,
			[]string{`<span class="big">∑</span><sub><i>i</i>=1</sub><sup><i>n</i></sup>`, `<i>x</i><sub><i>i</i></sub>`},
		},
		{
			`\mathbb{R}`,
			[]string{`ℝ`},
		},
		{
			`\frac{a}{b}`,
			[]string{`<span class="frac">`, `<span class="num"><i>a</i></span>`, `<span class="den"><i>b</i></span>`},
		},
		{
			`x < y & z`,
			[]string{`&lt;`, `&amp;`},
		},
	}
	for _, c := range cases {
		got := mathHTML(c.latex)
		if strings.Contains(got, `\`) {
			t.Errorf("mathHTML(%q) kept a backslash: %s", c.latex, got)
		}
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("mathHTML(%q) = %s\nmissing %q", c.latex, got, want)
			}
		}
	}
}

func TestNormalizeXHTMLTable(t *testing.T) {
	in := `<table><tr><td>a<br>b</td><td><br /></td></tr><hr></table>`
	got := normalizeXHTMLTable(in)
	for _, bad := range []string{"<br>", "<br />", "<hr>"} {
		if strings.Contains(got, bad) {
			t.Errorf("normalizeXHTMLTable left %q in %q", bad, got)
		}
	}
	if !strings.Contains(got, "<br/>") || !strings.Contains(got, "<hr/>") {
		t.Errorf("normalizeXHTMLTable = %q", got)
	}
}

func TestEPUBIdentifierDeterministic(t *testing.T) {
	chapters, _ := buildEPUBChapters("# One\n\nText.\n", "Book", 1)
	a := epubIdentifier("Book", "Author", chapters, nil)
	b := epubIdentifier("Book", "Author", chapters, nil)
	if a != b {
		t.Errorf("identifier is not deterministic: %q != %q", a, b)
	}
	if !strings.HasPrefix(a, "urn:uuid:") || len(a) != len("urn:uuid:")+36 {
		t.Errorf("identifier has unexpected form: %q", a)
	}
}

func TestExtractEPUB(t *testing.T) {
	doc := featureDoc{
		title: "Feature Book",
		pages: [][]featureLine{
			{
				{x: 72, y: 700, size: 18, text: "Chapter One"},
				{x: 72, y: 660, size: 10, text: "Body of the first chapter."},
			},
			{
				{x: 72, y: 700, size: 18, text: "Chapter Two"},
				{x: 72, y: 660, size: 10, text: "Body of the second chapter."},
			},
		},
		images: map[int][]featureImage{
			0: {{x: 72, y: 500, w: 32, h: 32, pixels: 16}},
		},
	}
	docPath := writeFeaturePDF(t, doc)
	open := openMarkdownDoc(t, docPath)
	defer open.Close()

	result, err := open.ExtractEPUB(EPUBOptions{Cover: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Title != "Feature Book" {
		t.Errorf("title = %q", result.Title)
	}
	if result.Chapters != 2 {
		t.Errorf("chapters = %d, want 2", result.Chapters)
	}
	if len(result.Images) != 1 {
		t.Fatalf("images = %d, want 1", len(result.Images))
	}

	files := unzipEPUB(t, result.Data)
	for _, name := range []string{
		"mimetype", "META-INF/container.xml", "OEBPS/package.opf",
		"OEBPS/nav.xhtml", "OEBPS/toc.ncx", "OEBPS/style.css",
		"OEBPS/cover.xhtml", "OEBPS/ch001.xhtml", "OEBPS/ch002.xhtml",
		"OEBPS/images/page-001-1.png", "OEBPS/images/cover.png",
	} {
		if _, ok := files[name]; !ok {
			t.Errorf("EPUB missing %s", name)
		}
	}
	if string(files["mimetype"]) != "application/epub+zip" {
		t.Errorf("mimetype = %q", files["mimetype"])
	}
	if !strings.Contains(string(files["META-INF/container.xml"]), `full-path="OEBPS/package.opf"`) {
		t.Errorf("container.xml missing package path:\n%s", files["META-INF/container.xml"])
	}

	opf := string(files["OEBPS/package.opf"])
	for _, want := range []string{
		`<dc:title>Feature Book</dc:title>`,
		`properties="cover-image"`,
		`properties="nav"`,
		`idref="ch001"`,
		`idref="ch002"`,
		`href="images/page-001-1.png"`,
	} {
		if !strings.Contains(opf, want) {
			t.Errorf("package.opf missing %q:\n%s", want, opf)
		}
	}

	ch1 := string(files["OEBPS/ch001.xhtml"])
	for _, want := range []string{
		"<h1 ", "Chapter One", `<img src="images/page-001-1.png"`,
		`epub:type="pagebreak"`,
	} {
		if !strings.Contains(ch1, want) {
			t.Errorf("chapter one missing %q:\n%s", want, ch1)
		}
	}

	// Every XML document in the container must parse.
	for name, data := range files {
		if !strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".opf") &&
			!strings.HasSuffix(name, ".ncx") && !strings.HasSuffix(name, ".xhtml") {
			continue
		}
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			_, err := dec.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Errorf("%s is not well-formed XML: %v", name, err)
				break
			}
		}
	}

	if _, err := png.Decode(bytes.NewReader(files["OEBPS/images/page-001-1.png"])); err != nil {
		t.Errorf("packaged image is not a PNG: %v", err)
	}
}

func TestExtractEPUBCoverPage(t *testing.T) {
	doc := featureDoc{
		pages: [][]featureLine{
			{
				{x: 72, y: 700, size: 18, text: "Page One"},
				{x: 72, y: 650, size: 10, text: "Body text for the first page."},
			},
			{
				{x: 72, y: 700, size: 18, text: "Page Two"},
				{x: 72, y: 650, size: 10, text: "Body text for the second page."},
			},
		},
	}
	path := writeFeaturePDF(t, doc)
	open := openMarkdownDoc(t, path)
	defer open.Close()

	want, err := open.RenderPage(1)
	if err != nil {
		t.Fatal(err)
	}
	wantPNG, err := encodePNG(want)
	if err != nil {
		t.Fatal(err)
	}

	result, err := open.ExtractEPUB(EPUBOptions{
		Cover:     true,
		CoverPage: 2,
		NoImages:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	files := unzipEPUB(t, result.Data)
	if !bytes.Equal(files["OEBPS/images/cover.png"], wantPNG) {
		t.Error("cover is not the requested PDF page")
	}

	if _, err := open.ExtractEPUB(EPUBOptions{
		Cover:     true,
		CoverPage: 99,
		NoImages:  true,
	}); err == nil {
		t.Fatal("expected an out-of-range cover page error")
	}
}

func TestExtractEPUBNoTextLayer(t *testing.T) {
	open := openMarkdownDoc(t, "testdata/scanned.pdf")
	defer open.Close()
	if _, err := open.ExtractEPUB(EPUBOptions{}); !errors.Is(err, ErrNoTextLayer) {
		t.Fatalf("ExtractEPUB on a scan = %v, want ErrNoTextLayer", err)
	}
}

func unzipEPUB(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) == 0 || zr.File[0].Name != "mimetype" || zr.File[0].Method != zip.Store {
		t.Fatalf("first ZIP entry must be the stored mimetype, got %+v", zr.File[0])
	}
	files := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = data
	}
	return files
}
