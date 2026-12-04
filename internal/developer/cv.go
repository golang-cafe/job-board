package developer

import (
	"bytes"
	"errors"
	"net/http"
)

// MaxCVSize is the maximum accepted CV upload size (5MB), matching the
// media upload limit used elsewhere in this codebase.
const MaxCVSize = 5 * 1024 * 1024

var (
	ErrCVEmpty    = errors.New("cv file is empty")
	ErrCVTooLarge = errors.New("cv file is too large")
	ErrCVNotPDF   = errors.New("cv file must be a PDF")
)

// ValidateCV checks that data is an acceptable CV upload: non-empty, at
// most MaxCVSize bytes, and a real PDF (magic header + detected content
// type). Only PDFs are accepted so the file can be served back safely to
// recruiters/admins as application/pdf.
func ValidateCV(data []byte) error {
	if len(data) == 0 {
		return ErrCVEmpty
	}
	if len(data) > MaxCVSize {
		return ErrCVTooLarge
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return ErrCVNotPDF
	}
	if ct := http.DetectContentType(data); ct != "application/pdf" {
		return ErrCVNotPDF
	}
	return nil
}
