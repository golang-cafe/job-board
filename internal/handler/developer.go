package handler

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"github.com/segmentio/ksuid"

	"github.com/golang-cafe/job-board/internal/developer"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

func ReceivedMessages(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
	return middleware.UserAuthenticatedMiddleware(
		svr.SessionStore,
		svr.GetJWTSigningKey(),
		func(w http.ResponseWriter, r *http.Request) {
			profile, _ := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
			if !profile.IsAdmin && !profile.IsDeveloper {
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}

			dev, err := devRepo.DeveloperProfileByEmail(profile.Email)
			if err != nil {
				svr.Log(err, "DeveloperProfileByEmail")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}

			messages, err := devRepo.GetDeveloperMessagesSentTo(dev.ID)
			if err != nil {
				svr.Log(err, "GetDeveloperMessagesSentTo")
			}

			viewCount, err := devRepo.GetViewCountForProfile(dev.ID)
			if err != nil {
				svr.Log(err, fmt.Sprintf("unable to retrieve job view count for dev id %s", dev.ID))
			}
			messagesCount, err := devRepo.GetMessagesCountForJob(dev.ID)
			if err != nil {
				svr.Log(err, fmt.Sprintf("unable to retrieve job messages count for dev id %s", dev.ID))
			}
			stats, err := devRepo.GetStatsForProfile(dev.ID)
			if err != nil {
				svr.Log(err, fmt.Sprintf("unable to retrieve stats for dev id %s", dev.ID))
			}
			statsSet, err := json.Marshal(stats)
			if err != nil {
				svr.Log(err, fmt.Sprintf("unable to marshal stats for dev id %s", dev.ID))
			}

			err = svr.Render(r, w, http.StatusOK, "messages.html", map[string]interface{}{
				"Messages":      messages,
				"ViewCount":     viewCount,
				"MessagesCount": messagesCount,
				"Stats":         string(statsSet),
			})
			if err != nil {
				svr.Log(err, "unable to render sent messages page")
			}
		})
}

// UploadDeveloperCVHandler handles POST /x/udp/cv (multipart form field
// "cv", form value "id" = developer profile id). Only the profile owner
// or an admin may upload; uploading again replaces the previous CV.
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
			// limit request size to the CV limit plus multipart overhead
			r.Body = http.MaxBytesReader(w, r.Body, developer.MaxCVSize+(1<<20))
			file, _, err := r.FormFile("cv")
			if err != nil {
				svr.Log(err, "unable to read cv file from form")
				svr.JSON(w, http.StatusBadRequest, "cv file is required")
				return
			}
			defer file.Close()
			cvBytes, err := ioutil.ReadAll(file)
			if err != nil {
				svr.Log(err, "unable to read cv file content")
				svr.JSON(w, http.StatusBadRequest, nil)
				return
			}
			if err := developer.ValidateCV(cvBytes); err != nil {
				status := http.StatusBadRequest
				if err == developer.ErrCVTooLarge {
					status = http.StatusRequestEntityTooLarge
				}
				if err == developer.ErrCVNotPDF {
					status = http.StatusUnsupportedMediaType
				}
				svr.JSON(w, status, err.Error())
				return
			}
			profileID := r.FormValue("id")
			var dev developer.Developer
			if profileID != "" {
				dev, err = devRepo.DeveloperProfileByID(profileID)
			} else {
				dev, err = devRepo.DeveloperProfileByEmail(profile.Email)
			}
			if err != nil || dev.ID == "" {
				svr.Log(err, "unable to find developer profile for cv upload")
				svr.JSON(w, http.StatusNotFound, "developer profile not found")
				return
			}
			if dev.Email != profile.Email && !profile.IsAdmin {
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}
			if err := devRepo.SaveDeveloperCV(dev.ID, cvBytes); err != nil {
				svr.Log(err, "unable to save developer cv")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			svr.JSON(w, http.StatusOK, map[string]interface{}{"has_cv": true})
		})
}

// DownloadDeveloperCVHandler handles GET /developer/{slug}/cv.
// Only logged-in recruiters and admins may view/download a CV (per
// issue #74). Every download is recorded in developer_cv_download.
func DownloadDeveloperCVHandler(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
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
			if !profile.IsAdmin && !profile.IsRecruiter {
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}
			profileSlug := mux.Vars(r)["slug"]
			dev, err := devRepo.DeveloperProfileBySlug(profileSlug)
			if err != nil {
				svr.Log(err, "unable to find developer profile by slug "+profileSlug)
				svr.JSON(w, http.StatusNotFound, "developer profile not found")
				return
			}
			cvBytes, err := devRepo.DeveloperCV(dev.ID)
			if err != nil {
				svr.Log(err, "unable to load developer cv")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			if len(cvBytes) == 0 {
				svr.JSON(w, http.StatusNotFound, "CV not uploaded")
				return
			}
			k, err := ksuid.NewRandom()
			if err != nil {
				svr.Log(err, "unable to generate download id")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			err = devRepo.RecordDeveloperCVDownload(developer.DeveloperCVDownload{
				ID:                 k.String(),
				DeveloperProfileID: dev.ID,
				CV:                 cvBytes,
				UserID:             profile.UserID,
			})
			if err != nil {
				svr.Log(err, "unable to record cv download")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-cv.pdf\"", dev.Slug))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Length", strconv.Itoa(len(cvBytes)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(cvBytes)
		})
}
