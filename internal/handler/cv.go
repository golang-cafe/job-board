package handler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
	"github.com/golang-cafe/job-board/internal/user"
	"github.com/gorilla/mux"
)

const maxCVSize = 5 << 20

type developerCVStore interface {
	SaveCV(ctx context.Context, profileID, userID string, pdf []byte) error
	DownloadCV(ctx context.Context, profileID, userID string) ([]byte, error)
}

// DeveloperCVHandler handles authenticated profile PDFs separately from job applications.
func DeveloperCVHandler(svr server.Server, repo developerCVStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		viewer, err := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
		if err != nil || viewer.UserID == "" || viewer.Email == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		id := mux.Vars(r)["id"]
		switch r.Method {
		case http.MethodPut:
			if viewer.Type != user.UserTypeDeveloper {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/pdf" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			if r.ContentLength > maxCVSize {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			pdf, err := io.ReadAll(io.LimitReader(r.Body, maxCVSize+1))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(pdf) > maxCVSize {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			if http.DetectContentType(pdf) != "application/pdf" || !bytes.HasSuffix(bytes.TrimSpace(pdf), []byte("%%EOF")) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := repo.SaveCV(r.Context(), id, viewer.UserID, pdf); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				svr.Log(err, "unable to store developer CV")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			if viewer.Type != user.UserTypeRecruiter && viewer.Type != user.UserTypeAdmin {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			pdf, err := repo.DownloadCV(r.Context(), id, viewer.UserID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				svr.Log(err, "unable to record developer CV download")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="developer-cv.pdf"`)
			if _, err := w.Write(pdf); err != nil {
				svr.Log(err, "unable to send developer CV")
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}
