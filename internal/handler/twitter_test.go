package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

type fakeTwitterStore struct {
	cursor string
	day    string
}

func (s *fakeTwitterStore) GetValue(key string) (string, error) {
	if s.cursor == "" {
		return "", sql.ErrNoRows
	}
	return s.cursor, nil
}

func (s *fakeTwitterStore) SetValue(key, value string) error {
	s.cursor = value
	return nil
}

func (s *fakeTwitterStore) ClaimTwitterDay(day string) (bool, error) {
	if day <= s.day {
		return false, nil
	}
	s.day = day
	return true, nil
}

func (s *fakeTwitterStore) GetLastNJobsFromID(limit, after int) ([]*job.JobPost, error) {
	var jobs []*job.JobPost
	for id := after + 1; id <= 5 && len(jobs) < limit; id++ {
		jobs = append(jobs, &job.JobPost{ID: id})
	}
	return jobs, nil
}

func TestShareTwitterJobsWeekdays(t *testing.T) {
	store := &fakeTwitterStore{}
	friday := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	var posted []int
	post := func(j *job.JobPost) error {
		posted = append(posted, j.ID)
		return nil
	}
	for _, hours := range []int{0, 1, 24, 48} {
		if err := shareTwitterJobs(store, friday.Add(time.Duration(hours)*time.Hour), post); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(posted, []int{1, 2}) || store.day != "2026-01-02" {
		t.Fatalf("through Sunday posted %v, last day %q", posted, store.day)
	}
	if err := shareTwitterJobs(store, friday.AddDate(0, 0, 3), post); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(posted, []int{1, 2, 3, 4}) || store.cursor != "4" {
		t.Fatalf("through Monday posted %v, cursor %q", posted, store.cursor)
	}
}

func TestShareTwitterJobsStopsAtFailedPost(t *testing.T) {
	store := &fakeTwitterStore{cursor: "1"}
	failure := errors.New("post failed")
	err := shareTwitterJobs(store, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), func(j *job.JobPost) error {
		if j.ID == 3 {
			return failure
		}
		return nil
	})
	if !errors.Is(err, failure) || store.cursor != "2" {
		t.Fatalf("got error %v, cursor %q", err, store.cursor)
	}
}

type twitterTransport func(*http.Request) (*http.Response, error)

func (f twitterTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPostTweet(t *testing.T) {
	cfg := config.Config{SiteJobCategory: "Go", URLProtocol: "https://", SiteHost: "example.org"}
	j := &job.JobPost{JobTitle: "Engineer", Company: "A & B", Location: "Remote", SalaryRange: "100k", Slug: "engineer"}
	for _, status := range []int{http.StatusCreated, http.StatusTooManyRequests} {
		client := &http.Client{Transport: twitterTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || r.URL.String() != "https://api.x.com/2/tweets" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			}
			if r.Header.Get("Content-Type") != "application/json" || !strings.Contains(r.Header.Get("Authorization"), "oauth_signature=") {
				t.Fatal("expected signed JSON request")
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			const want = "Engineer with A & B - Remote | 100k\n\n#Go #Gojobs\n\nhttps://example.org/job/engineer"
			if len(body) != 1 || body["text"] != want {
				t.Fatalf("unexpected tweet body %v", body)
			}
			return &http.Response{StatusCode: status, Body: http.NoBody}, nil
		})}
		err := postTweet(context.Background(), client, cfg, j)
		if (err == nil) != (status == http.StatusCreated) {
			t.Fatalf("HTTP %d returned error %v", status, err)
		}
	}
}
