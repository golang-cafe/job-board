package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/garyburd/go-oauth/oauth"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

type twitterJobStore interface {
	GetValue(string) (string, error)
	SetValue(string, string) error
	GetLastNJobsFromID(int, int) ([]*job.JobPost, error)
	ClaimTwitterDay(string) (bool, error)
}

func TriggerTwitterJobsScheduler(svr server.Server, repo *job.Repository) http.HandlerFunc {
	cfg := svr.GetConfig()
	client := &http.Client{Timeout: 10 * time.Second}
	return middleware.MachineAuthenticatedMiddleware(cfg.MachineToken, func(w http.ResponseWriter, r *http.Request) {
		err := shareTwitterJobs(repo, time.Now().UTC(), func(j *job.JobPost) error {
			return postTweet(r.Context(), client, cfg, j)
		})
		if err != nil {
			svr.Log(err, "unable to share jobs on Twitter")
			http.Error(w, "unable to share jobs on Twitter", http.StatusInternalServerError)
			return
		}
		svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
	})
}

func shareTwitterJobs(repo twitterJobStore, now time.Time, post func(*job.JobPost) error) error {
	if now.Weekday() == time.Saturday || now.Weekday() == time.Sunday {
		return nil
	}

	const cursor = "last_twitted_job_id"
	value, err := repo.GetValue(cursor)
	if err == sql.ErrNoRows {
		value = "0"
	} else if err != nil {
		return err
	}
	lastID, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("invalid last tweeted job ID: %w", err)
	}
	jobs, err := repo.GetLastNJobsFromID(2, lastID)
	if err != nil || len(jobs) == 0 {
		return err
	}
	claimed, err := repo.ClaimTwitterDay(now.Format("2006-01-02"))
	if err != nil || !claimed {
		return err
	}
	for _, j := range jobs {
		if err := post(j); err != nil {
			return fmt.Errorf("tweet job %d: %w", j.ID, err)
		}
		if err := repo.SetValue(cursor, strconv.Itoa(j.ID)); err != nil {
			return fmt.Errorf("save last tweeted job ID: %w", err)
		}
	}
	return nil
}

func postTweet(ctx context.Context, client *http.Client, cfg config.Config, j *job.JobPost) error {
	text := fmt.Sprintf("%s with %s - %s | %s\n\n#%s #%sjobs\n\n%s%s/job/%s",
		j.JobTitle, j.Company, j.Location, j.SalaryRange, cfg.SiteJobCategory, cfg.SiteJobCategory,
		cfg.URLProtocol, cfg.SiteHost, j.Slug)
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.x.com/2/tweets", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	signer := oauth.Client{Credentials: oauth.Credentials{Token: cfg.TwitterClientKey, Secret: cfg.TwitterClientSecret}}
	user := oauth.Credentials{Token: cfg.TwitterAccessToken, Secret: cfg.TwitterAccessTokenSecret}
	if err := signer.SetAuthorizationHeader(req.Header, &user, req.Method, req.URL, nil); err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("Twitter returned HTTP %d", resp.StatusCode)
	}
	return nil
}
