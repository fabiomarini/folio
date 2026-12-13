package main

import (
	"bufio"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/fabiomarini/folio"
)

func parseTableMode(s string) (folio.TableMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "gfm":
		return folio.TableGFM, nil
	case "html":
		return folio.TableHTML, nil
	case "auto":
		return folio.TableAuto, nil
	}
	return folio.TableGFM, fmt.Errorf("unknown table mode %q (want gfm, html or auto)", s)
}

func parseImageMode(s string) (folio.ImageMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off", "none":
		return folio.ImagesOff, nil
	case "embed":
		return folio.ImagesEmbed, nil
	case "sidecar":
		return folio.ImagesSidecar, nil
	default:
		return folio.ImagesOff, fmt.Errorf("bad --images %q (use off, embed, or sidecar)", s)
	}
}

func writeMarkdownImages(dir string, images []folio.MarkdownImage) error {
	if len(images) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, img := range images {
		if err := os.WriteFile(filepath.Join(dir, img.Name), img.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeImage(path string, img image.Image, format string, quality int) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	// A failed Close on a written file can signal a flush/disk-full error that
	// Encode alone won't catch, so surface it when nothing else already failed.
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	w := bufio.NewWriter(f)
	switch format {
	case "png":
		err = png.Encode(w, img)
	case "jpeg", "jpg":
		err = jpeg.Encode(w, img, &jpeg.Options{Quality: quality})
	default:
		return fmt.Errorf("unsupported format %q (use png or jpeg)", format)
	}
	if err != nil {
		return err
	}
	return w.Flush()
}

// parsePages parses a 1-based page spec like "1-5,8" into a sorted, de-duped
// list of page numbers. An empty spec means all pages.
func parsePages(spec string, total int) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		all := make([]int, total)
		for i := range all {
			all[i] = i + 1
		}
		return all, nil
	}

	seen := make(map[int]bool)
	var out []int
	add := func(p int) error {
		if p < 1 || p > total {
			return fmt.Errorf("page %d out of range [1,%d]", p, total)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
		return nil
	}

	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			a, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return nil, fmt.Errorf("bad page range %q", part)
			}
			b, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return nil, fmt.Errorf("bad page range %q", part)
			}
			if a > b {
				a, b = b, a
			}
			for p := a; p <= b; p++ {
				if err := add(p); err != nil {
					return nil, err
				}
			}
		} else {
			a, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("bad page %q", part)
			}
			if err := add(a); err != nil {
				return nil, err
			}
		}
	}
	sort.Ints(out)
	return out, nil
}
