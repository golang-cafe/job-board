package developer

import "testing"

func TestValidateCV(t *testing.T) {
	pdf := append([]byte("%PDF-1.4\n"), []byte("fake pdf content")...)
	if err := ValidateCV(pdf); err != nil {
		t.Fatalf("expected valid PDF to pass, got %v", err)
	}
	if err := ValidateCV(nil); err == nil {
		t.Fatal("expected empty CV to fail")
	}
	if err := ValidateCV([]byte("this is not a pdf")); err == nil {
		t.Fatal("expected non-PDF content to fail")
	}
	oversized := make([]byte, MaxCVSize+1)
	copy(oversized, []byte("%PDF-1.4\n"))
	if err := ValidateCV(oversized); err == nil {
		t.Fatal("expected oversized CV to fail")
	}
}
