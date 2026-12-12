package folio

import "errors"

// Sentinel errors returned by the package. Use errors.Is to test for them.
var (
	// ErrNoLibrary is returned when the pdfium shared library cannot be
	// located (Options.LibPath empty and no candidate found on disk).
	ErrNoLibrary = errors.New("folio: pdfium shared library not found")

	// ErrNoTextLayer is returned by ExtractMarkdown when the document has no
	// usable text layer (for example a scanned PDF). folio does not OCR.
	ErrNoTextLayer = errors.New("folio: PDF has no text layer (OCR is not supported)")
)
