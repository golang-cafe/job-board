package handler

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/segmentio/ksuid"

	"github.com/golang-cafe/job-board/internal/developer"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

// maxDeveloperCVSize mirrors the upload limit already used by
// ApplyForJobPageHandler for job application CVs.
const maxDeveloperCVSize = 5 * 1024 * 1024

var (
	errCVEmpty    = errors.New("cv file is empty")
	errCVTooLarge = errors.New("cv file is too large")
	errCVNotPDF   = errors.New("cv file is not a pdf")
)

// validateDeveloperCV checks an uploaded developer CV against the same rules
// applied to job application CVs in ApplyForJobPageHandler: at most 5MB and
// the sniffed content type must be application/pdf.
func validateDeveloperCV(fileBytes []byte, size int64) error {
	if len(fileBytes) == 0 {
		return errCVEmpty
	}
	if size > int64(maxDeveloperCVSize) || len(fileBytes) > maxDeveloperCVSize {
		return errCVTooLarge
	}
	if contentType := http.DetectContentType(fileBytes); contentType != "application/pdf" {
		return errCVNotPDF
	}
	return nil
}

func cvValidationStatus(err error) int {
	switch {
	case errors.Is(err, errCVTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, errCVNotPDF):
		return http.StatusUnsupportedMediaType
	default:
		return http.StatusBadRequest
	}
}

// UploadDeveloperCVHandler lets a developer upload (or replace) the PDF CV
// attached to their own profile. Admins may upload on behalf of a developer
// by passing the developer profile email as the "email" form field.
func UploadDeveloperCVHandler(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
	return middleware.UserAuthenticatedMiddleware(
		svr.SessionStore,
		svr.GetJWTSigningKey(),
		func(w http.ResponseWriter, r *http.Request) {
			profile, err := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
			if err != nil {
				svr.Log(err, "unable to get user from JWT")
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}
			// limits upload form size to 5mb, same as ApplyForJobPageHandler
			r.Body = http.MaxBytesReader(w, r.Body, int64(maxDeveloperCVSize))
			cv, header, err := r.FormFile("cv")
			if err != nil {
				svr.Log(err, "unable to read cv file")
				svr.JSON(w, http.StatusRequestEntityTooLarge, nil)
				return
			}
			defer cv.Close()
			fileBytes, err := io.ReadAll(cv)
			if err != nil {
				svr.Log(err, "unable to read cv file content")
				svr.JSON(w, http.StatusRequestEntityTooLarge, nil)
				return
			}
			if validationErr := validateDeveloperCV(fileBytes, header.Size); validationErr != nil {
				svr.Log(validationErr, "invalid developer cv upload")
				svr.JSON(w, cvValidationStatus(validationErr), validationErr.Error())
				return
			}
			email := profile.Email
			if profile.IsAdmin {
				if formEmail := r.FormValue("email"); formEmail != "" {
					email = formEmail
				}
			}
			dev, err := devRepo.DeveloperProfileByEmail(email)
			if err != nil {
				svr.Log(err, "unable to find developer profile by email")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			if dev.ID == "" {
				svr.JSON(w, http.StatusNotFound, "developer profile not found")
				return
			}
			if err := devRepo.UpdateDeveloperCV(dev.ID, fileBytes); err != nil {
				svr.Log(err, "unable to save developer cv")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			svr.JSON(w, http.StatusOK, nil)
		},
	)
}

// DownloadDeveloperCVHandler serves the CV attached to a developer profile.
// As specified in issue #74 only logged in recruiters and admins can download
// a CV; the profile owner manages their CV from the edit profile page and
// does not get a download here. Every download is recorded in
// developer_profile_cv_download (including a snapshot of the CV) before the
// file is served.
func DownloadDeveloperCVHandler(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		profile, err := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
		if err != nil {
			svr.JSON(w, http.StatusUnauthorized, nil)
			return
		}
		if !profile.IsRecruiter && !profile.IsAdmin {
			svr.JSON(w, http.StatusForbidden, nil)
			return
		}
		vars := mux.Vars(r)
		slug := vars["slug"]
		devID, cv, err := devRepo.DeveloperCVBySlug(slug)
		if err != nil {
			svr.Log(err, "unable to find developer cv by slug "+slug)
			svr.TEXT(w, http.StatusNotFound, "CV not uploaded")
			return
		}
		if len(cv) == 0 {
			svr.TEXT(w, http.StatusNotFound, "CV not uploaded")
			return
		}
		k, err := ksuid.NewRandom()
		if err != nil {
			svr.Log(err, "unable to generate download tracking id")
			svr.JSON(w, http.StatusInternalServerError, nil)
			return
		}
		if err := devRepo.TrackCVDownload(k.String(), devID, cv, profile.UserID); err != nil {
			svr.Log(err, "unable to track developer cv download")
			svr.JSON(w, http.StatusInternalServerError, nil)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-cv.pdf\"", slug))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(cv); err != nil {
			svr.Log(err, "unable to write developer cv response")
		}
	}
}
