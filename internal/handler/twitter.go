package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
	"github.com/golang-cafe/job-board/internal/twitter"
)

const (
	metaKeyLastTwittedJobID = "last_twitted_job_id"
	metaKeyLastTwittedDate  = "last_twitted_date"
	maxDailyTwitterJobs     = 2
	twitterTaskTimeout      = 2 * time.Minute
)

type twitterJobStore interface {
	GetValue(key string) (string, error)
	SetValue(key, val string) error
	GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error)
}

type tweetPoster interface {
	CreateTweet(ctx context.Context, text string) (*twitter.TweetResponse, error)
}

// TriggerTwitterJobsScheduler handles POST /x/task/twitter-jobs-scheduler.
// It shares up to 2 approved jobs once per day on weekdays (Monday-Friday UTC)
// using the Twitter/X API v2 Manage Tweets endpoint.
func TriggerTwitterJobsScheduler(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), twitterTaskTimeout)
				defer cancel()

				cfg := svr.GetConfig()
				client := twitter.NewClient(twitter.Credentials{
					ConsumerKey:       cfg.TwitterClientKey,
					ConsumerSecret:    cfg.TwitterClientSecret,
					AccessToken:       cfg.TwitterAccessToken,
					AccessTokenSecret: cfg.TwitterAccessTokenSecret,
				}, nil)

				if err := shareDailyTwitterJobs(ctx, cfg, jobRepo, client, time.Now().UTC(), svr.Log); err != nil {
					svr.Log(err, "twitter jobs scheduler failed")
				}
			}()
			svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		},
	)
}

// isWeekday reports whether t (in UTC) falls on Monday through Friday.
func isWeekday(t time.Time) bool {
	wd := t.UTC().Weekday()
	return wd >= time.Monday && wd <= time.Friday
}

func dailyTwitterJobLimit(configured int) int {
	if configured <= 0 || configured > maxDailyTwitterJobs {
		return maxDailyTwitterJobs
	}
	return configured
}

func shareDailyTwitterJobs(
	ctx context.Context,
	cfg config.Config,
	store twitterJobStore,
	poster tweetPoster,
	now time.Time,
	logErr func(err error, msg string),
) error {
	nowUTC := now.UTC()
	if !isWeekday(nowUTC) {
		log.Printf("skipping twitter jobs scheduler on weekend (%s)\n", nowUTC.Weekday().String())
		return nil
	}

	today := nowUTC.Format("2006-01-02")
	lastSharedDate, err := store.GetValue(metaKeyLastTwittedDate)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("unable to retrieve %s: %w", metaKeyLastTwittedDate, err)
	}
	if lastSharedDate == today {
		log.Printf("twitter jobs already shared for %s, skipping\n", today)
		return nil
	}

	lastTwittedJobID := 0
	lastTwittedJobIDStr, err := store.GetValue(metaKeyLastTwittedJobID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("unable to retrieve %s: %w", metaKeyLastTwittedJobID, err)
		}
	} else if lastTwittedJobIDStr != "" {
		lastTwittedJobID, err = strconv.Atoi(lastTwittedJobIDStr)
		if err != nil {
			return fmt.Errorf("unable to convert %s %q to int: %w", metaKeyLastTwittedJobID, lastTwittedJobIDStr, err)
		}
	}

	limit := dailyTwitterJobLimit(cfg.TwitterJobsToPost)
	jobPosts, err := store.GetLastNJobsFromID(limit, lastTwittedJobID)
	if err != nil {
		return fmt.Errorf("unable to fetch jobs from id %d: %w", lastTwittedJobID, err)
	}
	log.Printf("found %d/%d jobs to post on twitter\n", len(jobPosts), limit)
	if len(jobPosts) == 0 {
		return nil
	}

	lastJobID := lastTwittedJobID
	postedCount := 0
	for _, j := range jobPosts {
		tweetText := twitter.FormatJobTweet(j, cfg)
		res, postErr := poster.CreateTweet(ctx, tweetText)
		if postErr != nil {
			if logErr != nil {
				logErr(postErr, fmt.Sprintf("unable to post tweet for job %d", j.ID))
			}
			continue
		}
		postedCount++
		if j.ID > lastJobID {
			lastJobID = j.ID
		}
		log.Printf("posted job %d to twitter (tweet_id=%s)\n", j.ID, res.ID)
	}

	if postedCount == 0 {
		return errors.New("unable to post any jobs to twitter")
	}

	lastJobIDStr := strconv.Itoa(lastJobID)
	if err := store.SetValue(metaKeyLastTwittedJobID, lastJobIDStr); err != nil {
		return fmt.Errorf("unable to save %s=%s: %w", metaKeyLastTwittedJobID, lastJobIDStr, err)
	}
	if err := store.SetValue(metaKeyLastTwittedDate, today); err != nil {
		return fmt.Errorf("unable to save %s=%s: %w", metaKeyLastTwittedDate, today, err)
	}

	log.Printf("updated %s to %s and %s to %s (posted %d jobs)\n", metaKeyLastTwittedJobID, lastJobIDStr, metaKeyLastTwittedDate, today, postedCount)
	return nil
}
