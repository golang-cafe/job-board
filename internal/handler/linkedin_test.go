package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/email"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/linkedin"
	"github.com/golang-cafe/job-board/internal/server"
)

type fakeLinkedinJobStore struct {
	values      map[string]string
	jobs        []*job.JobPost
	getValueErr error
	setValueErr error
	getJobsErr  error
	lastMax     int
	lastFromID  int
}

func (f *fakeLinkedinJobStore) GetValue(key string) (string, error) {
	if f.getValueErr != nil {
		return "", f.getValueErr
	}
	v, ok := f.values[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (f *fakeLinkedinJobStore) SetValue(key, val string) error {
	if f.setValueErr != nil {
		return f.setValueErr
	}
	if f.values == nil {
		f.values = map[string]string{}
	}
	f.values[key] = val
	return nil
}

func (f *fakeLinkedinJobStore) GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error) {
	f.lastMax = max
	f.lastFromID = jobID
	if f.getJobsErr != nil {
		return nil, f.getJobsErr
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

func TestShareJobsToLinkedinFirstRunAndBatch(t *testing.T) {
	var postedURLs []string
	var postedCommentaries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		sc := body["specificContent"].(map[string]interface{})["com.linkedin.ugc.ShareContent"].(map[string]interface{})
		commentary := sc["shareCommentary"].(map[string]interface{})["text"].(string)
		media := sc["media"].([]interface{})[0].(map[string]interface{})
		postedCommentaries = append(postedCommentaries, commentary)
		postedURLs = append(postedURLs, media["originalUrl"].(string))
		w.Header().Set("X-RestLi-Id", "urn:li:share:1001")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	client, err := linkedin.NewClient("test-token", "urn:li:organization:55555")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.BaseURL = srv.URL

	store := &fakeLinkedinJobStore{
		values: map[string]string{}, // simulates sql.ErrNoRows on first run
		jobs: []*job.JobPost{
			{ID: 10, JobTitle: "Senior Go Developer", Company: "Acme", Location: "Remote", SalaryRange: "$150k-$180k", Slug: "senior-go-dev-acme"},
			{ID: 11, JobTitle: "Staff Backend Engineer", Company: "BetaCorp", Location: "EU Remote", SalaryRange: "€120k-€140k", Slug: "staff-backend-betacorp"},
			{ID: 12, JobTitle: "Go Platform Engineer", Company: "Gamma", Location: "US", SalaryRange: "$160k", Slug: "go-platform-gamma"},
		},
	}

	cfg := config.Config{
		URLProtocol:        "https://",
		SiteHost:           "golang.cafe",
		SiteJobCategory:    "Golang",
		LinkedinJobsToPost: 2,
		TwitterJobsToPost:  5,
	}

	var loggedErrors []string
	shareJobsToLinkedin(context.Background(), cfg, store, client, func(err error, msg string) {
		loggedErrors = append(loggedErrors, msg+": "+err.Error())
	})

	if len(loggedErrors) != 0 {
		t.Fatalf("unexpected logged errors: %v", loggedErrors)
	}
	if store.lastFromID != 0 || store.lastMax != 2 {
		t.Fatalf("GetLastNJobsFromID called with max=%d, fromID=%d; want max=2, fromID=0", store.lastMax, store.lastFromID)
	}
	if len(postedURLs) != 2 {
		t.Fatalf("posted %d jobs, want 2", len(postedURLs))
	}
	if postedURLs[0] != "https://golang.cafe/job/senior-go-dev-acme" {
		t.Fatalf("first posted URL = %q", postedURLs[0])
	}
	if !strings.Contains(postedCommentaries[0], "#golang #golangjobs") {
		t.Fatalf("commentary missing hashtags: %q", postedCommentaries[0])
	}
	if got := store.values[lastLinkedinJobIDMetaKey]; got != "11" {
		t.Fatalf("last_linkedin_job_id = %q, want %q", got, "11")
	}
}

type failingPoster struct {
	failOnCall int
	calls      int
}

func (p *failingPoster) ShareArticle(ctx context.Context, commentary, title, description, articleURL string) (string, error) {
	p.calls++
	if p.calls == p.failOnCall {
		return "", errors.New("rate limit exceeded")
	}
	return "urn:li:share:ok", nil
}

func TestShareJobsToLinkedinStopsOnErrorAndPreservesCursor(t *testing.T) {
	store := &fakeLinkedinJobStore{
		values: map[string]string{lastLinkedinJobIDMetaKey: "5"},
		jobs: []*job.JobPost{
			{ID: 6, JobTitle: "Go Eng 1", Company: "A", Location: "Remote", SalaryRange: "$100k", Slug: "go-1"},
			{ID: 7, JobTitle: "Go Eng 2", Company: "B", Location: "Remote", SalaryRange: "$110k", Slug: "go-2"},
			{ID: 8, JobTitle: "Go Eng 3", Company: "C", Location: "Remote", SalaryRange: "$120k", Slug: "go-3"},
		},
	}
	cfg := config.Config{
		URLProtocol:       "https://",
		SiteHost:          "golang.cafe",
		SiteJobCategory:   "Golang",
		TwitterJobsToPost: 3, // verifies fallback when LinkedinJobsToPost == 0
	}
	poster := &failingPoster{failOnCall: 2}
	var logged int
	shareJobsToLinkedin(context.Background(), cfg, store, poster, func(err error, msg string) {
		logged++
	})

	if logged != 1 {
		t.Fatalf("logged = %d, want 1", logged)
	}
	if poster.calls != 2 {
		t.Fatalf("poster.calls = %d, want 2 (stop on error)", poster.calls)
	}
	if got := store.values[lastLinkedinJobIDMetaKey]; got != "6" {
		t.Fatalf("last_linkedin_job_id = %q, want %q (only advance to last succeeded job)", got, "6")
	}
}

func TestTriggerLinkedinShareJobsMachineAuth(t *testing.T) {
	svr := server.NewServer(config.Config{MachineToken: "super-secret"}, nil, nil, nil, email.Client{}, nil)
	h := TriggerLinkedinShareJobs(svr, nil)

	// Missing token -> 401
	reqUnauth := httptest.NewRequest(http.MethodPost, "/x/task/linkedin-share-jobs", nil)
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", recUnauth.Code)
	}

	// Valid token -> 200 OK {"status":"ok"}
	reqAuth := httptest.NewRequest(http.MethodPost, "/x/task/linkedin-share-jobs", nil)
	reqAuth.Header.Set("x-machine-token", "super-secret")
	recAuth := httptest.NewRecorder()
	h.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", recAuth.Code)
	}
	if !strings.Contains(recAuth.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected body: %s", recAuth.Body.String())
	}
}
