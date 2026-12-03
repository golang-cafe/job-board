package handler

import (
	"errors"
	"testing"
)

func TestValidateDeveloperCV(t *testing.T) {
	validPDF := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")

	tests := []struct {
		name      string
		fileBytes []byte
		size      int64
		wantErr   error
	}{
		{
			name:      "valid pdf",
			fileBytes: validPDF,
			size:      int64(len(validPDF)),
			wantErr:   nil,
		},
		{
			name:      "empty file",
			fileBytes: []byte{},
			size:      0,
			wantErr:   errCVEmpty,
		},
		{
			name:      "nil file",
			fileBytes: nil,
			size:      0,
			wantErr:   errCVEmpty,
		},
		{
			name:      "plain text is not a pdf",
			fileBytes: []byte("this is definitely not a pdf file"),
			size:      33,
			wantErr:   errCVNotPDF,
		},
		{
			name:      "png is not a pdf",
			fileBytes: []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
			size:      8,
			wantErr:   errCVNotPDF,
		},
		{
			name:      "reported size above limit",
			fileBytes: validPDF,
			size:      int64(maxDeveloperCVSize) + 1,
			wantErr:   errCVTooLarge,
		},
		{
			name:      "content above limit",
			fileBytes: make([]byte, maxDeveloperCVSize+1),
			size:      int64(maxDeveloperCVSize) + 1,
			wantErr:   errCVTooLarge,
		},
		{
			name:      "exactly at limit with pdf content",
			fileBytes: append(validPDF, make([]byte, maxDeveloperCVSize-len(validPDF))...),
			size:      int64(maxDeveloperCVSize),
			wantErr:   nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDeveloperCV(tt.fileBytes, tt.size)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("validateDeveloperCV() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestCVValidationStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "too large", err: errCVTooLarge, want: 413},
		{name: "not pdf", err: errCVNotPDF, want: 415},
		{name: "empty", err: errCVEmpty, want: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cvValidationStatus(tt.err); got != tt.want {
				t.Errorf("cvValidationStatus(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}
