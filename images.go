package folio

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
)

// filterPageImages drops running logos and decorative icons. A repeated image
// is one whose exact bounds and pixel dimensions occur on at least
// max(3, pages/20) pages.
func filterPageImages(images []pdfImageRef, counts map[string]int, total int) []pdfImageRef {
	repeat := total / 20
	if repeat < 3 {
		repeat = 3
	}
	out := make([]pdfImageRef, 0, len(images))
	for _, img := range images {
		if counts[img.Key] >= repeat {
			continue
		}
		if img.PixelWidth < 16 || img.PixelHeight < 16 {
			continue
		}
		out = append(out, img)
	}
	return out
}

// loadPageImages renders the images that survived filtering, encodes them as
// PNG, and fills page.images with the final assets. The pages slice shares its
// backing array with the caller, so the Markdown renderer sees the names.
func (d *Document) loadPageImages(pages []pdfPage, opts MarkdownOptions) ([]MarkdownImage, error) {
	var assets []MarkdownImage
	for pi := range pages {
		pg := &pages[pi]
		if len(pg.images) == 0 {
			continue
		}
		keep := make(map[int]bool, len(pg.images))
		for _, img := range pg.images {
			keep[img.Index] = true
		}
		rendered, err := d.renderImageObjects(pg.number-1, keep)
		if err != nil {
			return nil, err
		}
		kept := make([]pdfImageRef, 0, len(pg.images))
		for _, img := range pg.images {
			src, ok := rendered[img.Index]
			if !ok {
				continue
			}
			data, err := encodePNG(src)
			if err != nil {
				return nil, err
			}
			img.Data = data
			img.Name = fmt.Sprintf("page-%03d-%d.png", pg.number, len(kept)+1)
			kept = append(kept, img)
			assets = append(assets, MarkdownImage{
				Page:      pg.number,
				Index:     img.Index,
				Name:      img.Name,
				MediaType: "image/png",
				Data:      data,
				Bounds:    Rect(img.Rect),
				Alt:       fmt.Sprintf("Image from page %d", pg.number),
			})
		}
		pg.images = kept
	}
	return assets, nil
}

func encodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// imageMarkdown renders one image reference for the selected image mode.
func imageMarkdown(img pdfImageRef, page int, opts MarkdownOptions) string {
	alt := fmt.Sprintf("Image from page %d", page)
	switch opts.Images {
	case ImagesEmbed:
		if len(img.Data) == 0 {
			return ""
		}
		return fmt.Sprintf("![%s](data:image/png;base64,%s)",
			alt, base64.StdEncoding.EncodeToString(img.Data))
	case ImagesSidecar:
		if img.Name == "" {
			return ""
		}
		link := img.Name
		if prefix := strings.TrimRight(opts.ImageDir, "/"); prefix != "" {
			link = prefix + "/" + link
		}
		return fmt.Sprintf("![%s](%s)", alt, link)
	default:
		return ""
	}
}
