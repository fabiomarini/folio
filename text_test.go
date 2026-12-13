package folio

import (
	"os"
	"path/filepath"
	"testing"
)

// newTestRenderer builds a Renderer for integration tests, skipping when the
// pdfium library is not found (mirrors the renderer_test.go pattern).
func newTestRenderer(t *testing.T) *Renderer {
	t.Helper()
	return New(Options{LibPath: testLibPath(t)})
}

// openTextFixture opens a PDF under testdata, skipping when the fixture is
// absent: the test data is local-only and is not checked into the repository.
func openTextFixture(t *testing.T, name string) *Document {
	t.Helper()
	path := filepath.Join("testdata", name)
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture not present: %v", err)
	}
	doc, err := newTestRenderer(t).OpenDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestPageTextInfo_Digital(t *testing.T) {
	doc := openTextFixture(t, "text.pdf")
	defer doc.Close()

	info, err := doc.PageTextInfo(0)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasTextLayer {
		t.Fatalf("text.pdf should have a text layer, got %+v", info)
	}
	if !info.HasMeaningfulText {
		t.Fatalf("text.pdf should be meaningful text, got %+v", info)
	}
	if info.CharCount < 11 {
		t.Fatalf("expected >= 11 chars, got %d", info.CharCount)
	}
}

func TestPageTextInfo_Scanned(t *testing.T) {
	doc := openTextFixture(t, "scanned.pdf")
	defer doc.Close()

	info, err := doc.PageTextInfo(0)
	if err != nil {
		t.Fatal(err)
	}
	if info.HasTextLayer || info.HasMeaningfulText {
		t.Fatalf("scanned.pdf should have no text layer, got %+v", info)
	}
}

func TestPageTextInfo_OutOfRange(t *testing.T) {
	doc := openTextFixture(t, "text.pdf")
	defer doc.Close()
	if _, err := doc.PageTextInfo(99); err == nil {
		t.Fatal("expected out-of-range error for page 99")
	}
}

func TestTextSummary(t *testing.T) {
	doc := openTextFixture(t, "text.pdf")
	defer doc.Close()
	s, err := doc.TextSummary()
	if err != nil {
		t.Fatal(err)
	}
	if !s.AllText || s.Mixed || s.AllScanned {
		t.Fatalf("expected AllText summary, got %+v", s)
	}
}
