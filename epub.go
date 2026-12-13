package folio

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strings"
	"time"
)

// EPUBOptions configures EPUB extraction from an open Document. The body is
// the same text-layer reconstruction used by ExtractMarkdown; embedded images
// are always included so figures survive on an e-ink reader.
type EPUBOptions struct {
	// Pages lists the 1-based physical pages to include, in ascending order.
	// An empty list means every page.
	Pages []int

	// Tables selects GFM (default) or HTML table output. HTML tables keep
	// merged cells; both are converted to XHTML in the EPUB.
	Tables TableMode

	// Title, Author and Language override metadata taken from the PDF
	// (title and author) or from the default language ("en").
	Title    string
	Author   string
	Language string

	// ChapterLevel is the deepest heading level that starts a new XHTML
	// document: 1 (the default) splits on top-level headings. A document
	// with no such headings becomes a single document.
	ChapterLevel int

	// NoImages omits image objects from the EPUB.
	NoImages bool

	// Cover renders a PDF page as the EPUB cover image. By default it is the
	// first page of the PDF, even when Pages starts later.
	Cover bool

	// CoverPage selects the 1-based PDF page used when Cover is true. Zero
	// means the first page. It may be outside the Pages selection.
	CoverPage int

	// CSS is appended to the built-in stylesheet.
	CSS string
}

// EPUBResult is the generated EPUB plus what the extractor saw.
type EPUBResult struct {
	// Data is the complete EPUB file (a ZIP archive). Write it to a file with
	// the .epub extension.
	Data []byte

	Title    string
	Author   string
	Language string

	// Pages is the document's total page count; TextPages is how many of the
	// selected pages contributed text.
	Pages     int
	TextPages int

	// Chapters is the number of XHTML content documents.
	Chapters int

	// Images contains the embedded image assets that were packaged.
	Images []MarkdownImage
}

// ExtractEPUB converts the document's text layer to an EPUB 3 book with the
// PDF's embedded images. It reuses the Markdown layout pipeline: headings,
// paragraphs, lists, tables and optional page-break markers are the same, then
// rendered as XHTML. A PDF with no usable text layer is rejected with
// ErrNoTextLayer.
func (d *Document) ExtractEPUB(opts EPUBOptions) (EPUBResult, error) {
	result := EPUBResult{}
	mdOpts := MarkdownOptions{
		Pages:  opts.Pages,
		Tables: opts.Tables,
	}
	if !opts.NoImages {
		mdOpts.Images = ImagesSidecar
	}
	md, err := d.ExtractMarkdown(mdOpts)
	if err != nil {
		return result, err
	}

	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = strings.TrimSpace(md.Title)
	}
	if title == "" {
		title = titleFromFile(d.path)
	}
	author := strings.TrimSpace(opts.Author)
	if author == "" {
		author = d.documentAuthor()
	}
	language := strings.TrimSpace(opts.Language)
	if language == "" {
		language = "en"
	}

	chapters, nav := buildEPUBChapters(md.Markdown, title, opts.ChapterLevel)

	assets := make([]epubAsset, 0, len(md.Images)+1)
	for _, img := range md.Images {
		assets = append(assets, epubAsset{
			Name:      "images/" + img.Name,
			MediaType: imageMediaType(img.Name),
			Data:      img.Data,
		})
	}
	if opts.Cover {
		page := opts.CoverPage
		if page == 0 {
			page = 1
		}
		if page < 1 || page > d.PageCount() {
			return result, fmt.Errorf("cover page %d out of range [1,%d]", page, d.PageCount())
		}
		img, err := d.RenderPage(page - 1)
		if err != nil {
			return result, fmt.Errorf("render cover page %d: %w", page, err)
		}
		data, err := encodePNG(img)
		if err != nil {
			return result, fmt.Errorf("encode cover: %w", err)
		}
		assets = append(assets, epubAsset{
			Name:      "images/cover.png",
			MediaType: "image/png",
			Data:      data,
		})
	}

	book := &epubBook{
		Title:      title,
		Author:     author,
		Language:   language,
		Chapters:   chapters,
		Nav:        nav,
		Assets:     assets,
		HasCover:   opts.Cover,
		ExtraCSS:   opts.CSS,
		Identifier: epubIdentifier(title, author, chapters, assets),
	}
	data, err := book.archive()
	if err != nil {
		return result, err
	}

	result.Data = data
	result.Title = title
	result.Author = author
	result.Language = language
	result.Pages = md.Pages
	result.TextPages = md.TextPages
	result.Chapters = len(chapters)
	result.Images = md.Images
	return result, nil
}

type epubAsset struct {
	Name      string
	MediaType string
	Data      []byte
}

type epubBook struct {
	Title      string
	Author     string
	Language   string
	Identifier string
	Chapters   []*epubChapter
	Nav        []*epubNavEntry
	Assets     []epubAsset
	HasCover   bool
	ExtraCSS   string
}

type epubFile struct {
	name string
	data []byte
}

// archive builds the EPUB container: an uncompressed mimetype entry first,
// then the OCF metadata, package document, navigation, stylesheet, content
// documents and images.
func (b *epubBook) archive() ([]byte, error) {
	files := []epubFile{
		{name: "mimetype", data: []byte("application/epub+zip")},
		{name: "META-INF/container.xml", data: []byte(containerXML)},
		{name: "OEBPS/package.opf", data: []byte(b.packageOPF())},
		{name: "OEBPS/nav.xhtml", data: b.navXHTML()},
		{name: "OEBPS/toc.ncx", data: b.ncx()},
		{name: "OEBPS/style.css", data: []byte(b.stylesheet())},
	}
	if b.HasCover {
		files = append(files, epubFile{name: "OEBPS/cover.xhtml", data: b.coverXHTML()})
	}
	for _, chapter := range b.Chapters {
		files = append(files, epubFile{name: "OEBPS/" + chapter.file, data: b.chapterXHTML(chapter)})
	}
	for _, asset := range b.Assets {
		files = append(files, epubFile{name: "OEBPS/" + asset.Name, data: asset.Data})
	}
	return writeEPUBZip(files)
}

func writeEPUBZip(files []epubFile) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, file := range files {
		var w io.Writer
		if i == 0 {
			// OCF requires the mimetype entry first and uncompressed, with no
			// extra field and no data descriptor. CreateRaw writes the sizes
			// and CRC up front, so the local header is complete. Leaving
			// Modified zero keeps Go from adding an extended timestamp field.
			header := &zip.FileHeader{
				Name:               file.name,
				Method:             zip.Store,
				CRC32:              crc32.ChecksumIEEE(file.data),
				CompressedSize64:   uint64(len(file.data)),
				UncompressedSize64: uint64(len(file.data)),
			}
			header.SetMode(0o644)
			raw, err := zw.CreateRaw(header)
			if err != nil {
				return nil, err
			}
			w = raw
		} else {
			header := &zip.FileHeader{Name: file.name, Method: zip.Deflate}
			header.SetMode(0o644)
			entry, err := zw.CreateHeader(header)
			if err != nil {
				return nil, err
			}
			w = entry
		}
		if _, err := w.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const containerXML = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/package.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>
`

func (b *epubBook) packageOPF() string {
	var manifest strings.Builder
	fmt.Fprintf(&manifest, "    <item id=\"nav\" href=\"nav.xhtml\" media-type=\"application/xhtml+xml\" properties=\"nav\"/>\n")
	fmt.Fprintf(&manifest, "    <item id=\"ncx\" href=\"toc.ncx\" media-type=\"application/x-dtbncx+xml\"/>\n")
	fmt.Fprintf(&manifest, "    <item id=\"css\" href=\"style.css\" media-type=\"text/css\"/>\n")
	if b.HasCover {
		fmt.Fprintf(&manifest, "    <item id=\"cover\" href=\"cover.xhtml\" media-type=\"application/xhtml+xml\"/>\n")
		fmt.Fprintf(&manifest, "    <item id=\"cover-image\" href=\"images/cover.png\" media-type=\"image/png\" properties=\"cover-image\"/>\n")
	}
	for i, chapter := range b.Chapters {
		fmt.Fprintf(&manifest, "    <item id=\"ch%03d\" href=\"%s\" media-type=\"application/xhtml+xml\"/>\n",
			i+1, escapeXML(chapter.file))
	}
	imgIndex := 0
	for _, asset := range b.Assets {
		if asset.Name == "images/cover.png" {
			continue
		}
		imgIndex++
		fmt.Fprintf(&manifest, "    <item id=\"img%03d\" href=\"%s\" media-type=\"%s\"/>\n",
			imgIndex, escapeXML(asset.Name), escapeXML(asset.MediaType))
	}

	var spine strings.Builder
	if b.HasCover {
		spine.WriteString("    <itemref idref=\"cover\"/>\n")
	}
	for i := range b.Chapters {
		fmt.Fprintf(&spine, "    <itemref idref=\"ch%03d\"/>\n", i+1)
	}

	var metadata strings.Builder
	fmt.Fprintf(&metadata, "    <dc:identifier id=\"bookid\">%s</dc:identifier>\n", escapeXML(b.Identifier))
	fmt.Fprintf(&metadata, "    <dc:title>%s</dc:title>\n", escapeXML(b.Title))
	fmt.Fprintf(&metadata, "    <dc:language>%s</dc:language>\n", escapeXML(b.Language))
	if b.Author != "" {
		fmt.Fprintf(&metadata, "    <dc:creator>%s</dc:creator>\n", escapeXML(b.Author))
	}
	fmt.Fprintf(&metadata, "    <meta property=\"dcterms:modified\">%s</meta>\n",
		time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	if b.HasCover {
		metadata.WriteString("    <meta name=\"cover\" content=\"cover-image\"/>\n")
	}

	var guide strings.Builder
	if b.HasCover {
		guide.WriteString("  <guide>\n    <reference type=\"cover\" title=\"Cover\" href=\"cover.xhtml\"/>\n  </guide>\n")
	}

	return `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid" xml:lang="` + escapeXML(b.Language) + `">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
` + metadata.String() + `  </metadata>
  <manifest>
` + manifest.String() + `  </manifest>
  <spine toc="ncx">
` + spine.String() + `  </spine>
` + guide.String() + `</package>
`
}

func (b *epubBook) navXHTML() []byte {
	var body strings.Builder
	body.WriteString("<nav epub:type=\"toc\" id=\"toc\">\n")
	body.WriteString("<h1>Contents</h1>\n")
	body.WriteString(renderNavList(b.Nav))
	body.WriteString("\n</nav>")
	return []byte(xhtmlDocument(b.Language, "Contents", body.String()))
}

func renderNavList(entries []*epubNavEntry) string {
	if len(entries) == 0 {
		return "<ol></ol>"
	}
	var b strings.Builder
	b.WriteString("<ol>")
	for _, entry := range entries {
		fmt.Fprintf(&b, "<li><a href=\"%s\">%s</a>", escapeXML(entry.href), escapeXML(entry.title))
		if len(entry.children) > 0 {
			b.WriteString(renderNavList(entry.children))
		}
		b.WriteString("</li>")
	}
	b.WriteString("</ol>")
	return b.String()
}

func (b *epubBook) ncx() []byte {
	type point struct {
		entry *epubNavEntry
		depth int
	}
	var flat []point
	var walk func(entries []*epubNavEntry, depth int)
	walk = func(entries []*epubNavEntry, depth int) {
		for _, entry := range entries {
			flat = append(flat, point{entry: entry, depth: depth})
			walk(entry.children, depth+1)
		}
	}
	walk(b.Nav, 1)
	maxDepth := 1
	for _, p := range flat {
		if p.depth > maxDepth {
			maxDepth = p.depth
		}
	}

	var navMap strings.Builder
	for i, p := range flat {
		fmt.Fprintf(&navMap,
			"    <navPoint id=\"navPoint-%d\" playOrder=\"%d\">\n"+
				"      <navLabel><text>%s</text></navLabel>\n"+
				"      <content src=\"%s\"/>\n"+
				"    </navPoint>\n",
			i+1, i+1, escapeXML(p.entry.title), escapeXML(p.entry.href))
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head>
    <meta name="dtb:uid" content="` + escapeXML(b.Identifier) + `"/>
    <meta name="dtb:depth" content="` + fmt.Sprint(maxDepth) + `"/>
    <meta name="dtb:totalPageCount" content="0"/>
    <meta name="dtb:maxPageNumber" content="0"/>
  </head>
  <docTitle><text>` + escapeXML(b.Title) + `</text></docTitle>
  <navMap>
` + navMap.String() + `  </navMap>
</ncx>
`)
}

func (b *epubBook) stylesheet() string {
	css := `@charset "utf-8";
html, body { margin: 0; padding: 0; }
body { margin: 0 5%; color: #000; background: #fff; font-family: serif; line-height: 1.5; }
h1, h2, h3, h4, h5, h6 { line-height: 1.25; margin: 1.4em 0 0.6em; page-break-after: avoid; }
p { margin: 0 0 0.8em; text-align: justify; }
ul, ol { margin: 0 0 1em 1.4em; padding: 0; }
li { margin: 0.25em 0; }
img { max-width: 100%; height: auto; }
figure { margin: 1em 0; text-align: center; page-break-inside: avoid; }
figure img { max-height: 95vh; }
table { border-collapse: collapse; width: 100%; margin: 1em 0; font-size: 0.9em; }
th, td { border: 1px solid #444; padding: 0.25em 0.4em; vertical-align: top; text-align: left; }
th { font-weight: bold; background: #eee; }
.math { font-family: serif; }
.math i { font-style: italic; }
.math sup, .math sub { font-size: 0.72em; line-height: 0; }
.math .big { font-size: 1.2em; }
.math .fn { font-style: normal; }
.math .eqno { margin-left: 1em; }
.math.display { text-align: center; margin: 1em 0; }
.math .frac { display: inline-block; vertical-align: middle; text-align: center; }
.math .frac .num { display: block; border-bottom: 1px solid #000; padding: 0 0.15em; }
.math .frac .den { display: block; padding: 0 0.15em; }
.math .radicand { border-top: 1px solid #000; padding: 0 0.1em; }
.pagebreak { display: none; }
.cover { margin: 0; padding: 0; text-align: center; }
.cover img { max-width: 100%; max-height: 100vh; }
`
	if strings.TrimSpace(b.ExtraCSS) != "" {
		css += "\n" + strings.TrimSpace(b.ExtraCSS) + "\n"
	}
	return css
}

func (b *epubBook) coverXHTML() []byte {
	body := `<div class="cover"><img src="images/cover.png" alt="Cover"/></div>`
	return []byte(xhtmlDocument(b.Language, "Cover", body))
}

func (b *epubBook) chapterXHTML(chapter *epubChapter) []byte {
	images := make(map[string]bool, len(b.Assets))
	for _, asset := range b.Assets {
		images[asset.Name] = true
	}
	var body strings.Builder
	for _, block := range chapter.blocks {
		switch block.kind {
		case blockHeading:
			fmt.Fprintf(&body, "<h%d id=\"%s\">%s</h%d>\n",
				block.level, escapeXML(block.anchor), block.text, block.level)
		case blockParagraph:
			if strings.TrimSpace(block.text) != "" {
				body.WriteString("<p>" + block.text + "</p>\n")
			}
		case blockList:
			tag := "ul"
			attr := ""
			if block.ordered {
				tag = "ol"
				if block.start > 1 {
					attr = fmt.Sprintf(" start=\"%d\"", block.start)
				}
			}
			body.WriteString("<" + tag + attr + ">\n")
			for _, item := range block.items {
				if strings.TrimSpace(item) != "" {
					body.WriteString("<li>" + item + "</li>\n")
				}
			}
			body.WriteString("</" + tag + ">\n")
		case blockTable:
			body.WriteString(renderXHTMLTable(block))
		case blockHTMLTable:
			if strings.TrimSpace(block.raw) != "" {
				body.WriteString(block.raw + "\n")
			}
		case blockMath:
			if len(block.math) > 0 {
				body.WriteString("<div class=\"math display\">" +
					mathHTML(strings.Join(block.math, " ")) + "</div>\n")
			}
		case blockPageBreak:
			fmt.Fprintf(&body,
				"<span class=\"pagebreak\" epub:type=\"pagebreak\" role=\"doc-pagebreak\" id=\"page-%d\" title=\"%d\"></span>\n",
				block.page, block.page)
		case blockImage:
			if images["images/"+block.imageSrc] {
				fmt.Fprintf(&body, "<figure><img src=\"images/%s\" alt=\"%s\"/></figure>\n",
					escapeXML(block.imageSrc), escapeXML(block.imageAlt))
			}
		}
	}
	return []byte(xhtmlDocument(b.Language, chapter.title, body.String()))
}

func renderXHTMLTable(block epubBlock) string {
	if len(block.header) == 0 && len(block.rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<table>\n")
	if len(block.header) > 0 {
		b.WriteString("<thead><tr>")
		for _, cell := range block.header {
			b.WriteString("<th>" + cell + "</th>")
		}
		b.WriteString("</tr></thead>\n")
	}
	if len(block.rows) > 0 {
		b.WriteString("<tbody>\n")
		for _, row := range block.rows {
			b.WriteString("<tr>")
			for _, cell := range row {
				b.WriteString("<td>" + cell + "</td>")
			}
			b.WriteString("</tr>\n")
		}
		b.WriteString("</tbody>\n")
	}
	b.WriteString("</table>\n")
	return b.String()
}

func xhtmlDocument(language, title, body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="` +
		escapeXML(language) + `" lang="` + escapeXML(language) + `">
<head>
<meta charset="utf-8"/>
<title>` + escapeXML(title) + `</title>
<link rel="stylesheet" type="text/css" href="style.css"/>
</head>
<body>
` + body + `
</body>
</html>
`
}

func imageMediaType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	}
	return "application/octet-stream"
}

// epubIdentifier derives a stable UUID-form identifier from the book content,
// so regenerating an unchanged PDF produces the same dc:identifier.
func epubIdentifier(title, author string, chapters []*epubChapter, assets []epubAsset) string {
	h := sha256.New()
	h.Write([]byte(title))
	h.Write([]byte{0})
	h.Write([]byte(author))
	for _, chapter := range chapters {
		h.Write([]byte{0})
		h.Write([]byte(chapter.file))
		for _, block := range chapter.blocks {
			fmt.Fprintf(h, "%d|%d|%s|%s|%s|%d|%s|%v|%v|%s|%v|%d|%s|%s\x00",
				block.kind, block.level, block.anchor, block.text, block.plainText,
				block.start, block.raw, block.items, block.header, block.imageSrc,
				block.rows, block.page, block.imageAlt,
				strings.Join(block.math, "\n"))
		}
	}
	for _, asset := range assets {
		h.Write([]byte{0})
		h.Write([]byte(asset.Name))
		h.Write(asset.Data)
	}
	var uuid [16]byte
	copy(uuid[:], h.Sum(nil))
	uuid[6] = (uuid[6] & 0x0f) | 0x50 // version 5 (name-based)
	uuid[8] = (uuid[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x",
		uuid[0:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:16])
}
