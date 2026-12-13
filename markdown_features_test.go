package folio

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The feature fixtures build their own PDFs with outlines, page labels, table
// cell rectangles and image XObjects. They contain no document content.

type featureLine struct {
	x, y   float64
	size   float64
	bold   bool
	italic bool
	text   string
}

type featureRect struct {
	x, y, w, h float64
}

type featureImage struct {
	x, y, w, h float64
	pixels     int
}

type featureBookmark struct {
	title string
	page  int // 1-based
	depth int
}

type featureDoc struct {
	pages       [][]featureLine
	rects       map[int][]featureRect
	images      map[int][]featureImage
	bookmarks   []featureBookmark
	pageLabelNU string
	title       string
}

type featureBuilder struct {
	objects []string // 1-based object table
}

func (b *featureBuilder) add(obj string) int {
	b.objects = append(b.objects, obj)
	return len(b.objects)
}

func (b *featureBuilder) set(num int, obj string) {
	b.objects[num-1] = obj
}

func TestBookmarkHeadingsAndPageLabels(t *testing.T) {
	doc := featureDoc{
		title: "Doc Title",
		pages: [][]featureLine{
			{
				{x: 72, y: 700, size: 18, text: "First Chapter"},
				{x: 72, y: 680, size: 14, text: "First Section"},
				{x: 72, y: 650, size: 10, text: "Body of the first chapter."},
			},
			{
				{x: 72, y: 700, size: 18, text: "Second Chapter"},
				{x: 72, y: 680, size: 14, text: "Another Section"},
				{x: 72, y: 650, size: 10, text: "Body of the second chapter."},
			},
			{
				{x: 72, y: 700, size: 14, text: "Second Section"},
				{x: 72, y: 650, size: 10, text: "Body of the second section."},
			},
		},
		bookmarks: []featureBookmark{
			{"Doc Title", 1, 1},
			{"First Chapter", 1, 2},
			{"First Section", 1, 3},
			{"Second Chapter", 2, 2},
			{"Another Section", 2, 3},
			{"Second Section", 3, 3},
		},
		pageLabelNU: `[0 << /S /r >> 2 << /S /D /St 1 >>]`,
	}
	path := writeFeaturePDF(t, doc)
	open := openMarkdownDoc(t, path)
	defer open.Close()
	result, err := open.ExtractMarkdown(MarkdownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Title != "Doc Title" {
		t.Errorf("title = %q, want Doc Title", result.Title)
	}
	if got := result.PageLabels[1]; got != "i" {
		t.Errorf("page 1 label = %q, want i", got)
	}
	if got := result.PageLabels[2]; got != "ii" {
		t.Errorf("page 2 label = %q, want ii", got)
	}
	if got := result.PageLabels[3]; got != "1" {
		t.Errorf("page 3 label = %q, want 1", got)
	}
	for _, want := range []string{
		"# First Chapter",
		"## First Section",
		"# Second Chapter",
		"## Another Section",
		"## Second Section",
	} {
		if !strings.Contains(result.Markdown, want) {
			t.Errorf("missing %q\n%s", want, result.Markdown)
		}
	}
	if strings.Contains(result.Markdown, "# Doc Title") {
		t.Errorf("document title bookmark became a heading:\n%s", result.Markdown)
	}
}

func TestTableGridGFMAndHTML(t *testing.T) {
	doc := featureDoc{
		pages: [][]featureLine{{
			{x: 77, y: 628, size: 10, text: "Name"},
			{x: 207, y: 628, size: 10, text: "Value"},
			{x: 77, y: 608, size: 10, text: "Alpha"},
			{x: 207, y: 608, size: 10, text: "One"},
		}},
		rects: map[int][]featureRect{
			0: {
				{x: 72, y: 620, w: 128, h: 20},
				{x: 200, y: 620, w: 200, h: 20},
				{x: 72, y: 600, w: 128, h: 20},
				{x: 200, y: 600, w: 200, h: 20},
			},
		},
	}
	path := writeFeaturePDF(t, doc)
	open := openMarkdownDoc(t, path)
	defer open.Close()

	gfm, err := open.ExtractMarkdown(MarkdownOptions{Tables: TableGFM})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gfm.Markdown, "| Name | Value |") ||
		!strings.Contains(gfm.Markdown, "| Alpha | One |") {
		t.Errorf("GFM table missing:\n%s", gfm.Markdown)
	}

	htmlResult, err := open.ExtractMarkdown(MarkdownOptions{Tables: TableHTML})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlResult.Markdown, "<table>") ||
		!strings.Contains(htmlResult.Markdown, "<th>Name</th>") ||
		!strings.Contains(htmlResult.Markdown, "<td>Alpha</td>") {
		t.Errorf("HTML table missing:\n%s", htmlResult.Markdown)
	}
}

func TestImageModes(t *testing.T) {
	doc := featureDoc{
		pages: [][]featureLine{{
			{x: 72, y: 450, size: 10, text: "Text below a picture."},
		}},
		images: map[int][]featureImage{
			0: {{x: 72, y: 500, w: 32, h: 32, pixels: 16}},
		},
	}
	path := writeFeaturePDF(t, doc)
	open := openMarkdownDoc(t, path)
	defer open.Close()

	off, err := open.ExtractMarkdown(MarkdownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Images) != 0 || strings.Contains(off.Markdown, "![") {
		t.Fatalf("images off produced output: %+v\n%s", off.Images, off.Markdown)
	}

	embed, err := open.ExtractMarkdown(MarkdownOptions{Images: ImagesEmbed})
	if err != nil {
		t.Fatal(err)
	}
	if len(embed.Images) != 1 {
		t.Fatalf("embedded images = %d, want 1", len(embed.Images))
	}
	if !strings.Contains(embed.Markdown, "data:image/png;base64,") {
		t.Errorf("embedded markdown missing data URI:\n%s", embed.Markdown)
	}

	sidecar, err := open.ExtractMarkdown(MarkdownOptions{Images: ImagesSidecar, ImageDir: "imgs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sidecar.Images) != 1 || sidecar.Images[0].Data == nil {
		t.Fatalf("sidecar images = %+v", sidecar.Images)
	}
	if !strings.Contains(sidecar.Markdown, "](imgs/page-001-1.png)") {
		t.Errorf("sidecar link missing:\n%s", sidecar.Markdown)
	}
}

func TestSplitIndexLines(t *testing.T) {
	line := func(y float64, left, right string) pdfLine {
		return pdfLine{y: y, size: 10, runs: []pdfRun{
			{text: left, x: 72, w: 100, size: 10},
			{text: right, x: 360, w: 100, size: 10},
		}}
	}
	lines := []pdfLine{
		line(700, "Alpha 1", "Beta 2"),
		line(680, "Gamma 3", "Delta 4"),
		line(660, "Epsilon 5", "Zeta 6"),
	}
	left, right, ok := splitIndexLines(lines, 612)
	if !ok || len(left) != 3 || len(right) != 3 {
		t.Fatalf("split = %v (%d/%d)", ok, len(left), len(right))
	}
	if left[0].text() != "Alpha 1" || right[0].text() != "Beta 2" {
		t.Errorf("columns = %q / %q", left[0].text(), right[0].text())
	}
}

func writeFeaturePDF(t *testing.T, doc featureDoc) string {
	t.Helper()
	b := &featureBuilder{}
	catalogNum := b.add("")
	pagesNum := b.add("")
	fonts := []string{"Helvetica", "Helvetica-Bold", "Helvetica-Oblique", "Helvetica-BoldOblique"}
	fontNums := make([]int, len(fonts))
	for i, name := range fonts {
		fontNums[i] = b.add(fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s >>", name))
	}

	n := len(doc.pages)
	pageNums := make([]int, n)
	contentNums := make([]int, n)
	for i := 0; i < n; i++ {
		pageNums[i] = b.add("")
		contentNums[i] = b.add("")
	}
	imageNums := map[int][]int{}
	for pi := range doc.images {
		for range doc.images[pi] {
			imageNums[pi] = append(imageNums[pi], b.add(""))
		}
	}
	for pi := 0; pi < n; pi++ {
		var content strings.Builder
		for _, line := range doc.pages[pi] {
			font := "F1"
			switch {
			case line.bold && line.italic:
				font = "F4"
			case line.bold:
				font = "F2"
			case line.italic:
				font = "F3"
			}
			size := line.size
			if size == 0 {
				size = 10
			}
			fmt.Fprintf(&content, "BT /%s %.1f Tf 1 0 0 1 %.1f %.1f Tm (%s) Tj ET\n",
				font, size, line.x, line.y, mdEscapePDF(line.text))
		}
		for _, r := range doc.rects[pi] {
			fmt.Fprintf(&content, "%.1f %.1f %.1f %.1f re S\n", r.x, r.y, r.w, r.h)
		}
		for ii, img := range doc.images[pi] {
			fmt.Fprintf(&content, "q %.1f 0 0 %.1f %.1f %.1f cm /Im%d Do Q\n",
				img.w, img.h, img.x, img.y, ii+1)
		}
		b.set(contentNums[pi], fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()))

		var xobjects strings.Builder
		for ii, img := range doc.images[pi] {
			px := img.pixels
			if px <= 0 {
				px = 16
			}
			data := featureImageData(px)
			b.set(imageNums[pi][ii], fmt.Sprintf(
				"<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length %d >>\nstream\n%sendstream",
				px, px, len(data), data))
			fmt.Fprintf(&xobjects, "/Im%d %d 0 R ", ii+1, imageNums[pi][ii])
		}
		resource := fmt.Sprintf("/Font << /F1 %d 0 R /F2 %d 0 R /F3 %d 0 R /F4 %d 0 R >>",
			fontNums[0], fontNums[1], fontNums[2], fontNums[3])
		if xobjects.Len() > 0 {
			resource += " /XObject << " + xobjects.String() + " >>"
		}
		b.set(pageNums[pi], fmt.Sprintf(
			"<< /Type /Page /Parent %d 0 R /MediaBox [0 0 612 792] /Resources << %s >> /Contents %d 0 R >>",
			pagesNum, resource, contentNums[pi]))
	}
	var kids []string
	for _, num := range pageNums {
		kids = append(kids, fmt.Sprintf("%d 0 R", num))
	}
	b.set(pagesNum, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))

	outlineRoot := 0
	if len(doc.bookmarks) > 0 {
		outlineRoot = b.add("")
		buildFeatureOutline(b, outlineRoot, doc.bookmarks, pageNums)
	}
	pageLabels := 0
	if doc.pageLabelNU != "" {
		pageLabels = b.add(fmt.Sprintf("<< /Nums %s >>", doc.pageLabelNU))
	}
	catalog := fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R", pagesNum)
	if outlineRoot > 0 {
		catalog += fmt.Sprintf(" /Outlines %d 0 R", outlineRoot)
	}
	if pageLabels > 0 {
		catalog += fmt.Sprintf(" /PageLabels %d 0 R", pageLabels)
	}
	catalog += " >>"
	b.set(catalogNum, catalog)

	info := 0
	if doc.title != "" {
		info = b.add(fmt.Sprintf("<< /Title (%s) >>", mdEscapePDF(doc.title)))
	}
	return writeFeatureObjects(t, b.objects, info)
}

type featureOutlineNode struct {
	bm       featureBookmark
	obj      int
	parent   *featureOutlineNode
	children []*featureOutlineNode
	prev     *featureOutlineNode
	next     *featureOutlineNode
}

func buildFeatureOutline(b *featureBuilder, rootNum int, bookmarks []featureBookmark, pageNums []int) {
	var root featureOutlineNode
	var stack []*featureOutlineNode
	for _, bm := range bookmarks {
		depth := bm.depth
		if depth < 1 {
			depth = 1
		}
		for len(stack) > 0 && stack[len(stack)-1].bm.depth >= depth {
			stack = stack[:len(stack)-1]
		}
		parent := &root
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		node := &featureOutlineNode{bm: bm, obj: b.add(""), parent: parent}
		if n := len(parent.children); n > 0 {
			node.prev = parent.children[n-1]
			node.prev.next = node
		}
		parent.children = append(parent.children, node)
		stack = append(stack, node)
	}
	var setNode func(n *featureOutlineNode) int
	setNode = func(node *featureOutlineNode) int {
		count := 0
		for _, child := range node.children {
			count += 1 + setNode(child)
		}
		parentNum := rootNum
		if node.parent != nil {
			parentNum = node.parent.obj
		}
		var parts []string
		parts = append(parts, "<< /Title ("+mdEscapePDF(node.bm.title)+")")
		parts = append(parts, fmt.Sprintf("/Parent %d 0 R", parentNum))
		if node.prev != nil {
			parts = append(parts, fmt.Sprintf("/Prev %d 0 R", node.prev.obj))
		}
		if node.next != nil {
			parts = append(parts, fmt.Sprintf("/Next %d 0 R", node.next.obj))
		}
		if len(node.children) > 0 {
			parts = append(parts, fmt.Sprintf("/First %d 0 R /Last %d 0 R /Count %d",
				node.children[0].obj, node.children[len(node.children)-1].obj, count))
		}
		if node.bm.page >= 1 && node.bm.page <= len(pageNums) {
			parts = append(parts, fmt.Sprintf("/Dest [%d 0 R /Fit]", pageNums[node.bm.page-1]))
		}
		parts = append(parts, ">>")
		b.set(node.obj, strings.Join(parts, " "))
		return count
	}
	count := 0
	for _, child := range root.children {
		count += 1 + setNode(child)
	}
	var parts []string
	parts = append(parts, "<< /Type /Outlines")
	if len(root.children) > 0 {
		parts = append(parts, fmt.Sprintf("/First %d 0 R /Last %d 0 R /Count %d",
			root.children[0].obj, root.children[len(root.children)-1].obj, count))
	}
	parts = append(parts, ">>")
	b.set(rootNum, strings.Join(parts, " "))
}

func featureImageData(px int) string {
	data := make([]byte, 0, px*px*3)
	for y := 0; y < px; y++ {
		for x := 0; x < px; x++ {
			data = append(data, byte(x*255/px), byte(y*255/px), 128)
		}
	}
	return string(data)
}

func writeFeatureObjects(t *testing.T, objects []string, info int) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objects)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R", len(objects)+1)
	if info > 0 {
		fmt.Fprintf(&b, " /Info %d 0 R", info)
	}
	fmt.Fprintf(&b, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	path := filepath.Join(t.TempDir(), "features.pdf")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGridTableRowspanHTML(t *testing.T) {
	rects := []pdfRect{
		{Left: 72, Bottom: 640, Right: 200, Top: 660},
		{Left: 200, Bottom: 640, Right: 400, Top: 660},
		{Left: 72, Bottom: 600, Right: 200, Top: 640}, // merged down two rows
		{Left: 200, Bottom: 620, Right: 400, Top: 640},
		{Left: 200, Bottom: 600, Right: 400, Top: 620},
	}
	lines := []pdfLine{
		{y: 648, size: 10, runs: []pdfRun{{text: "Name", x: 77, w: 20, size: 10}, {text: "Value", x: 207, w: 20, size: 10}}},
		{y: 632, size: 10, runs: []pdfRun{{text: "Merged", x: 77, w: 30, size: 10}, {text: "One", x: 207, w: 20, size: 10}}},
		{y: 612, size: 10, runs: []pdfRun{{text: "Two", x: 207, w: 20, size: 10}}},
	}
	table := buildGridTable(rects, lines, 10)
	if table == nil {
		t.Fatal("no table")
	}
	md := table.markdown(TableHTML)
	if !strings.Contains(md, `rowspan="2"`) || !strings.Contains(md, `<td rowspan="2">Merged</td>`) {
		t.Errorf("HTML rowspan missing:\n%s", md)
	}
	gfm := table.markdown(TableGFM)
	if !strings.Contains(gfm, "|  | Two |") {
		t.Errorf("GFM rowspan degradation missing:\n%s", gfm)
	}
}

func TestLineGridMergedCells(t *testing.T) {
	pg := &pdfPage{
		number: 1, width: 600, height: 800,
		hlines: []pdfHLine{
			{Y: 700, X1: 50, X2: 550},
			{Y: 650, X1: 50, X2: 550},
			{Y: 600, X1: 50, X2: 550},
		},
		vlines: []pdfVLine{
			{X: 50, Y1: 600, Y2: 700},
			{X: 550, Y1: 600, Y2: 700},
			// Only the header row has internal dividers; the body row is merged.
			{X: 220, Y1: 650, Y2: 700},
			{X: 380, Y1: 650, Y2: 700},
		},
	}
	pg.lines = []pdfLine{
		{y: 675, size: 10, runs: []pdfRun{{text: "A", x: 60, w: 10, size: 10}, {text: "B", x: 230, w: 10, size: 10}, {text: "C", x: 390, w: 10, size: 10}}},
		{y: 620, size: 10, runs: []pdfRun{{text: "wide cell", x: 60, w: 60, size: 10}}},
	}
	tables := buildPageTables(pg, pg.lines, 10)
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	tab := tables[0]
	if tab.Cols != 3 || tab.Rows != 2 {
		t.Fatalf("grid = %d cols x %d rows, want 3x2", tab.Cols, tab.Rows)
	}
	if got := tab.spanAt[0][0].Text; got != "A" {
		t.Errorf("header A = %q", got)
	}
	if got := tab.spanAt[0][1].Text; got != "B" {
		t.Errorf("header B = %q", got)
	}
	if got := tab.spanAt[1][0]; got == nil || got.ColSpan != 3 || got.Text != "wide cell" {
		t.Errorf("merged body cell = %+v", got)
	}
}
