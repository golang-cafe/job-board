package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/linkedin"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

const lastLinkedinJobIDMetaKey = "last_linkedin_job_id"

type linkedinJobStore interface {
	GetValue(key string) (string, error)
	SetValue(key, val string) error
	GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error)
}

type linkedinPoster interface {
	ShareArticle(ctx context.Context, commentary, title, description, articleURL string) (string, error)
}

// TriggerLinkedinShareJobs handles POST /x/task/linkedin-share-jobs.
// It authenticates using x-machine-token, starts an async goroutine to share newly approved
// jobs to LinkedIn via the UGC Posts API, and immediately responds with 200 OK.
func TriggerLinkedinShareJobs(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			go func() {
				cfg := svr.GetConfig()
				client, err := linkedin.NewClient(cfg.LinkedinAccessToken, cfg.LinkedinAuthorURN)
				if err != nil {
					svr.Log(err, "linkedin share jobs task is not properly configured")
					return
				}
				shareJobsToLinkedin(context.Background(), cfg, jobRepo, client, svr.Log)
			}()
			svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		},
	)
}

func shareJobsToLinkedin(
	ctx context.Context,
	cfg config.Config,
	store linkedinJobStore,
	poster linkedinPoster,
	logErr func(err error, msg string),
) {
	lastLinkedinJobID := 0
	lastLinkedinJobIDStr, err := store.GetValue(lastLinkedinJobIDMetaKey)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logErr(err, "unable to retrieve last linkedin job id")
			return
		}
	} else if strings.TrimSpace(lastLinkedinJobIDStr) != "" {
		lastLinkedinJobID, err = strconv.Atoi(strings.TrimSpace(lastLinkedinJobIDStr))
		if err != nil {
			logErr(err, "unable to convert last linkedin job id str to int")
			return
		}
	}

	maxJobs := cfg.LinkedinJobsToPost
	if maxJobs <= 0 {
		maxJobs = cfg.TwitterJobsToPost
	}
	if maxJobs <= 0 {
		maxJobs = 1
	}

	jobPosts, err := store.GetLastNJobsFromID(maxJobs, lastLinkedinJobID)
	if err != nil {
		logErr(err, "unable to retrieve jobs to post on linkedin")
		return
	}
	log.Printf("found %d/%d jobs to post on linkedin\n", len(jobPosts), maxJobs)
	if len(jobPosts) == 0 {
		return
	}

	lastJobID := lastLinkedinJobID
	postedCount := 0
	for _, j := range jobPosts {
		commentary, title, description, jobURL := formatLinkedinJobPost(cfg, j)
		if _, err := poster.ShareArticle(ctx, commentary, title, description, jobURL); err != nil {
			logErr(err, fmt.Sprintf("unable to post job %d on linkedin", j.ID))
			break
		}
		lastJobID = j.ID
		postedCount++
	}

	if postedCount == 0 {
		return
	}

	lastJobIDStr := strconv.Itoa(lastJobID)
	if err := store.SetValue(lastLinkedinJobIDMetaKey, lastJobIDStr); err != nil {
		logErr(err, fmt.Sprintf("unable to save last linkedin job id to db as %s", lastJobIDStr))
		return
	}
	log.Printf("updated last linkedin job id to %s\n", lastJobIDStr)
	log.Printf("posted last %d jobs to linkedin\n", postedCount)
}

func formatLinkedinJobPost(cfg config.Config, j *job.JobPost) (commentary, title, description, jobURL string) {
	jobURL = fmt.Sprintf("%s%s/job/%s", cfg.URLProtocol, cfg.SiteHost, j.Slug)
	hashtagCategory := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(cfg.SiteJobCategory)), " ", "")
	commentary = fmt.Sprintf(
		"%s with %s - %s | %s\n\n#%s #%sjobs\n\n%s",
		j.JobTitle,
		j.Company,
		j.Location,
		j.SalaryRange,
		hashtagCategory,
		hashtagCategory,
		jobURL,
	)
	title = fmt.Sprintf("%s at %s", j.JobTitle, j.Company)
	description = fmt.Sprintf("%s | %s", j.Location, j.SalaryRange)
	return commentary, title, description, jobURL
}
