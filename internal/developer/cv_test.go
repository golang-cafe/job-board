package developer

import (
	"bytes"
	"testing"
)

func TestValidateCV(t *testing.T) {
	validPDF := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")

	if err := ValidateCV(validPDF); err != nil {
		t.Fatalf("expected valid PDF to pass, got %v", err)
	}
	if err := ValidateCV(nil); err != ErrCVEmpty {
		t.Fatalf("expected ErrCVEmpty, got %v", err)
	}
	if err := ValidateCV([]byte("")); err != ErrCVEmpty {
		t.Fatalf("expected ErrCVEmpty for empty slice, got %v", err)
	}
	if err := ValidateCV([]byte("this is not a pdf")); err != ErrCVNotPDF {
		t.Fatalf("expected ErrCVNotPDF, got %v", err)
	}
	// an HTML file renamed to .pdf must be rejected
	if err := ValidateCV([]byte("<html><body>fake</body></html>")); err != ErrCVNotPDF {
		t.Fatalf("expected ErrCVNotPDF for html, got %v", err)
	}
	tooLarge := bytes.Repeat([]byte("%PDF-"), MaxCVSize)
	if err := ValidateCV(tooLarge); err != ErrCVTooLarge {
		t.Fatalf("expected ErrCVTooLarge, got %v", err)
	}
}
