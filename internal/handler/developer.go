package handler

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"time"

	"github.com/golang-cafe/job-board/internal/developer"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
	"github.com/gorilla/mux"
	"github.com/segmentio/ksuid"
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

// UploadDeveloperCVHandler processes and validates a CV file uploaded
// for a developer profile and stores it on the profile. Only the
// profile owner (or an admin) can upload or replace a CV.
func UploadDeveloperCVHandler(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
	return middleware.UserAuthenticatedMiddleware(
		svr.SessionStore,
		svr.GetJWTSigningKey(),
		func(w http.ResponseWriter, r *http.Request) {
			vars := mux.Vars(r)
			profileID := vars["id"]
			profile, err := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
			if err != nil {
				svr.Log(err, "unable to get user from JWT")
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}
			dev, err := devRepo.DeveloperProfileByID(profileID)
			if err != nil {
				svr.Log(err, "unable to find developer profile")
				svr.JSON(w, http.StatusNotFound, nil)
				return
			}
			if dev.Email != profile.Email && !profile.IsAdmin {
				svr.JSON(w, http.StatusForbidden, nil)
				return
			}
			// limits upload form size to 5mb
			r.Body = http.MaxBytesReader(w, r.Body, int64(developer.MaxCVSize))
			cvFile, _, err := r.FormFile("cv")
			if err != nil {
				svr.Log(err, "unable to read cv file")
				svr.JSON(w, http.StatusBadRequest, nil)
				return
			}
			defer cvFile.Close()
			fileBytes, err := ioutil.ReadAll(cvFile)
			if err != nil {
				svr.Log(err, "unable to read cv file content")
				svr.JSON(w, http.StatusBadRequest, nil)
				return
			}
			if err := developer.ValidateCV(fileBytes); err != nil {
				svr.Log(err, "cv file failed validation")
				svr.JSON(w, http.StatusUnsupportedMediaType, nil)
				return
			}
			if err := devRepo.SaveDeveloperCV(dev.ID, fileBytes); err != nil {
				svr.Log(err, "unable to save developer cv")
				svr.JSON(w, http.StatusInternalServerError, nil)
				return
			}
			svr.JSON(w, http.StatusOK, nil)
		},
	)
}

// DownloadDeveloperCVHandler serves the CV of a developer profile to
// logged in recruiters and admins only, and records every download in
// the developer_profile_cv_download table.
func DownloadDeveloperCVHandler(svr server.Server, devRepo *developer.Repository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		profile, _ := middleware.GetUserFromJWT(r, svr.SessionStore, svr.GetJWTSigningKey())
		if profile == nil || (!profile.IsRecruiter && !profile.IsAdmin) {
			svr.JSON(w, http.StatusForbidden, nil)
			return
		}
		vars := mux.Vars(r)
		dev, err := devRepo.DeveloperProfileBySlug(vars["slug"])
		if err != nil {
			svr.Log(err, "unable to find developer profile")
			svr.JSON(w, http.StatusNotFound, nil)
			return
		}
		if !dev.HasCV {
			svr.JSON(w, http.StatusNotFound, nil)
			return
		}
		cv, err := devRepo.DeveloperCVByProfileID(dev.ID)
		if err != nil || len(cv) == 0 {
			svr.Log(err, "unable to retrieve developer cv")
			svr.JSON(w, http.StatusNotFound, nil)
			return
		}
		k, err := ksuid.NewRandom()
		if err != nil {
			svr.Log(err, "unable to generate download id")
			svr.JSON(w, http.StatusInternalServerError, nil)
			return
		}
		err = devRepo.TrackDeveloperCVDownload(developer.DeveloperCVDownload{
			ID:                 k.String(),
			DeveloperProfileID: dev.ID,
			CV:                 cv,
			UserID:             profile.UserID,
			DownloadedAt:       time.Now().UTC(),
		})
		if err != nil {
			svr.Log(err, "unable to track developer cv download")
			svr.JSON(w, http.StatusInternalServerError, nil)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", dev.Slug+"-cv.pdf"))
		w.WriteHeader(http.StatusOK)
		w.Write(cv)
	}
}

