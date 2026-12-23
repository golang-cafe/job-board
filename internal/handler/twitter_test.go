package handler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/email"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/server"
	"github.com/golang-cafe/job-board/internal/twitter"
)

type fakeTwitterJobStore struct {
	meta       map[string]string
	jobs       []*job.JobPost
	fetchCalls int
	lastMax    int
	lastFromID int
	getErr     error
	setErr     error
	fetchErr   error
}

func (f *fakeTwitterJobStore) GetValue(key string) (string, error) {
	if f.getErr != nil {
		return "", f.getErr
	}
	v, ok := f.meta[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (f *fakeTwitterJobStore) SetValue(key, val string) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.meta == nil {
		f.meta = make(map[string]string)
	}
	f.meta[key] = val
	return nil
}

func (f *fakeTwitterJobStore) GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error) {
	f.fetchCalls++
	f.lastMax = max
	f.lastFromID = jobID
	if f.fetchErr != nil {
		return nil, f.fetchErr
	}
	var out []*job.JobPost
	for _, j := range f.jobs {
		if j.ID > jobID {
			out = append(out, j)
			if len(out) == max {
				break
			}
		}
	}
	return out, nil
}

type fakeTweetPoster struct {
	posted  []string
	failOn  map[int]error
	callIdx int
}

func (f *fakeTweetPoster) CreateTweet(_ context.Context, text string) (*twitter.TweetResponse, error) {
	f.callIdx++
	if err, ok := f.failOn[f.callIdx]; ok {
		return nil, err
	}
	f.posted = append(f.posted, text)
	return &twitter.TweetResponse{ID: "tweet-" + string(rune('0'+f.callIdx)), Text: text}, nil
}

func sampleTwitterConfig() config.Config {
	return config.Config{
		TwitterJobsToPost: 2,
		SiteJobCategory:   "golang",
		URLProtocol:       "https://",
		SiteHost:          "golang.cafe",
	}
}

func sampleJobs() []*job.JobPost {
	return []*job.JobPost{
		{ID: 11, JobTitle: "Go Developer", Company: "Alpha", Location: "Remote", SalaryRange: "$120k", Slug: "go-dev-alpha"},
		{ID: 12, JobTitle: "Staff Go Engineer", Company: "Beta", Location: "London", SalaryRange: "$160k", Slug: "staff-go-beta"},
		{ID: 13, JobTitle: "Principal Go Engineer", Company: "Gamma", Location: "NYC", SalaryRange: "$200k", Slug: "principal-go-gamma"},
	}
}

func TestShareDailyTwitterJobsWeekdaySuccess(t *testing.T) {
	store := &fakeTwitterJobStore{
		meta: map[string]string{metaKeyLastTwittedJobID: "10"},
		jobs: sampleJobs(),
	}
	poster := &fakeTweetPoster{}
	wednesday := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC) // Wednesday

	err := shareDailyTwitterJobs(context.Background(), sampleTwitterConfig(), store, poster, wednesday, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(poster.posted) != 2 {
		t.Fatalf("expected 2 tweets posted, got %d", len(poster.posted))
	}
	if store.lastMax != 2 || store.lastFromID != 10 {
		t.Fatalf("expected fetch(2, 10), got fetch(%d, %d)", store.lastMax, store.lastFromID)
	}
	if store.meta[metaKeyLastTwittedJobID] != "12" {
		t.Fatalf("expected last_twitted_job_id=12, got %q", store.meta[metaKeyLastTwittedJobID])
	}
	if store.meta[metaKeyLastTwittedDate] != "2026-12-23" {
		t.Fatalf("expected last_twitted_date=2026-12-23, got %q", store.meta[metaKeyLastTwittedDate])
	}
}

func TestShareDailyTwitterJobsSkipsWeekends(t *testing.T) {
	weekends := []time.Time{
		time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC), // Saturday
		time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC), // Sunday
	}
	for _, day := range weekends {
		store := &fakeTwitterJobStore{
			meta: map[string]string{metaKeyLastTwittedJobID: "10"},
			jobs: sampleJobs(),
		}
		poster := &fakeTweetPoster{}

		if err := shareDailyTwitterJobs(context.Background(), sampleTwitterConfig(), store, poster, day, nil); err != nil {
			t.Fatalf("weekend %s returned error: %v", day.Weekday(), err)
		}
		if store.fetchCalls != 0 || len(poster.posted) != 0 {
			t.Fatalf("expected no fetch or tweets on %s, got fetch=%d posted=%d", day.Weekday(), store.fetchCalls, len(poster.posted))
		}
	}
}

func TestShareDailyTwitterJobsOncePerDayIdempotent(t *testing.T) {
	store := &fakeTwitterJobStore{
		meta: map[string]string{
			metaKeyLastTwittedJobID: "12",
			metaKeyLastTwittedDate:  "2026-12-23",
		},
		jobs: sampleJobs(),
	}
	poster := &fakeTweetPoster{}
	wednesdayLater := time.Date(2026, 12, 23, 18, 30, 0, 0, time.UTC)

	if err := shareDailyTwitterJobs(context.Background(), sampleTwitterConfig(), store, poster, wednesdayLater, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.fetchCalls != 0 || len(poster.posted) != 0 {
		t.Fatalf("expected idempotent skip on same day, got fetch=%d posted=%d", store.fetchCalls, len(poster.posted))
	}
}

func TestShareDailyTwitterJobsCapsAtTwoPerDay(t *testing.T) {
	cfg := sampleTwitterConfig()
	cfg.TwitterJobsToPost = 10

	store := &fakeTwitterJobStore{
		meta: map[string]string{},
		jobs: sampleJobs(),
	}
	poster := &fakeTweetPoster{}
	thursday := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)

	if err := shareDailyTwitterJobs(context.Background(), cfg, store, poster, thursday, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.lastMax != 2 || len(poster.posted) != 2 {
		t.Fatalf("expected daily cap of 2 jobs, got max=%d posted=%d", store.lastMax, len(poster.posted))
	}
	if store.meta[metaKeyLastTwittedJobID] != "12" {
		t.Fatalf("expected cursor 12 from fresh DB, got %q", store.meta[metaKeyLastTwittedJobID])
	}
}

func TestShareDailyTwitterJobsPartialAndTotalFailure(t *testing.T) {
	friday := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("partial failure still advances cursor for succeeded tweet", func(t *testing.T) {
		store := &fakeTwitterJobStore{
			meta: map[string]string{metaKeyLastTwittedJobID: "10"},
			jobs: sampleJobs(),
		}
		poster := &fakeTweetPoster{failOn: map[int]error{1: errors.New("temporary 503")}}
		var logged int

		err := shareDailyTwitterJobs(context.Background(), sampleTwitterConfig(), store, poster, friday, func(err error, msg string) {
			logged++
		})
		if err != nil {
			t.Fatalf("expected nil on partial success, got %v", err)
		}
		if logged != 1 || len(poster.posted) != 1 {
			t.Fatalf("expected 1 logged error and 1 posted tweet, got logged=%d posted=%d", logged, len(poster.posted))
		}
		if store.meta[metaKeyLastTwittedJobID] != "12" || store.meta[metaKeyLastTwittedDate] != "2026-12-25" {
			t.Fatalf("unexpected meta after partial success: %+v", store.meta)
		}
	})

	t.Run("total failure does not advance cursor or date", func(t *testing.T) {
		store := &fakeTwitterJobStore{
			meta: map[string]string{metaKeyLastTwittedJobID: "10"},
			jobs: sampleJobs(),
		}
		poster := &fakeTweetPoster{failOn: map[int]error{
			1: errors.New("403 forbidden"),
			2: errors.New("403 forbidden"),
		}}

		err := shareDailyTwitterJobs(context.Background(), sampleTwitterConfig(), store, poster, friday, nil)
		if err == nil {
			t.Fatalf("expected error when all tweets fail")
		}
		if store.meta[metaKeyLastTwittedJobID] != "10" {
			t.Fatalf("cursor should remain 10, got %q", store.meta[metaKeyLastTwittedJobID])
		}
		if _, exists := store.meta[metaKeyLastTwittedDate]; exists {
			t.Fatalf("last_twitted_date should not be written on total failure")
		}
	})
}

func TestTriggerTwitterJobsSchedulerAuth(t *testing.T) {
	svr := server.NewServer(config.Config{MachineToken: "secret-machine-token"}, nil, nil, nil, email.Client{}, nil)
	h := TriggerTwitterJobsScheduler(svr, nil)

	reqUnauthorized := httptest.NewRequest(http.MethodPost, "/x/task/twitter-jobs-scheduler", nil)
	recUnauthorized := httptest.NewRecorder()
	h.ServeHTTP(recUnauthorized, reqUnauthorized)
	if recUnauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", recUnauthorized.Code)
	}
}
