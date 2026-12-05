package developer

import (
	"errors"
	"net/http"
	"time"
)

// MaxCVSize is the maximum accepted size, in bytes, of an uploaded CV.
const MaxCVSize = 5 * 1024 * 1024

// DeveloperCVDownload is one recorded download of a developer's CV.
// The cv column keeps a copy of the file exactly as it was downloaded,
// as specified for the developer_profile_cv_download table.
type DeveloperCVDownload struct {
	ID                 string
	DeveloperProfileID string
	CV                 []byte
	UserID             string
	DownloadedAt       time.Time
}

// ValidateCV checks that an uploaded CV is a non-empty PDF file within
// the maximum allowed size. It mirrors the validation the job
// application flow applies to CV files uploaded when applying for a job.
func ValidateCV(cv []byte) error {
	if len(cv) == 0 {
		return errors.New("cv file is empty")
	}
	if len(cv) > MaxCVSize {
		return errors.New("cv file is too large")
	}
	if contentType := http.DetectContentType(cv); contentType != "application/pdf" {
		return errors.New("cv file is not a PDF file")
	}
	return nil
}
