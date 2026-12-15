// Author: Justyn Aaron Fraley
package handler

import (
"context"
"encoding/json"
"io"
"net/http"
"net/http/httptest"
"strings"
"testing"
"time"

"github.com/golang-cafe/job-board/internal/config"
"github.com/golang-cafe/job-board/internal/job"
)

type mockTwitterJobStore struct {
kv   map[string]string
jobs []*job.JobPost
}

func (m *mockTwitterJobStore) GetValue(key string) (string, error) { return m.kv[key], nil }
func (m *mockTwitterJobStore) SetValue(key, val string) error      { m.kv[key] = val; return nil }
func (m *mockTwitterJobStore) GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error) {
var res []*job.JobPost
for _, j := range m.jobs {
if j.ID > jobID {
res = append(res, j)
if len(res) >= max {
break
}
}
}
return res, nil
}

func TestOAuth1SignatureGeneration(t *testing.T) {
client := &TwitterV2Client{
Endpoint:          "https://" + "https://twitter.com",
ConsumerKey:       "xvz1evFS4wEEPTGEFPHBog",
ConsumerSecret:    "kAcSOqF21Fu85e7zjz7ZN2U4ZRhfV3WpwPAoE3Z7kBw",
AccessToken:       "370773112-GmHxMAgYyLbNEtIKZeRNFsMKPR9EyMZeS9weJAEb",
AccessTokenSecret: "LswwdoUaIvS8ltyTt5jkRh4J50vUPVVHtR2YPi5kE",
}
header, err := client.buildOAuthHeader(http.MethodPost, client.Endpoint, "1318622958", "kYjzVBB8Y0ZFabxSWbWovY3uYSQ2pTgmZeNu2VS4cg")
if err != nil || !strings.HasPrefix(header, "OAuth ") || !strings.Contains(header, `oauth_signature="`) {
t.Fatalf("invalid oauth header (err=%v): %s", err, header)
}
}

func TestIsWeekdayUTC(t *testing.T) {
mon := time.Date(2026, time.December, 14, 12, 0, 0, 0, time.UTC)
fri := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
sat := time.Date(2026, time.December, 19, 12, 0, 0, 0, time.UTC)
sun := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
if !isWeekdayUTC(mon) || !isWeekdayUTC(fri) || isWeekdayUTC(sat) || isWeekdayUTC(sun) {
t.Fatal("weekday/weekend classification failed")
}
}

func TestRunTwitterV2JobShare_WeekdayPostsAndCursor(t *testing.T) {
var received []string
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
if !strings.HasPrefix(r.Header.Get("Authorization"), "OAuth ") {
t.Fatalf("missing OAuth header")
}
body, _ := io.ReadAll(r.Body)
var req tweetV2Request
_ = json.Unmarshal(body, &req)
received = append(received, req.Text)
w.WriteHeader(http.StatusCreated)
_, _ = w.Write([]byte(`{"data":{"id":"12345","text":"ok"}}`))
}))
defer srv.Close()

cfg := config.Config{
SiteJobCategory:          "golang",
URLProtocol:              "https",
SiteHost:                 "golang.cafe",
TwitterJobsToPost:        2,
TwitterClientKey:         "ck",
TwitterClientSecret:      "cs",
TwitterAccessToken:       "at",
TwitterAccessTokenSecret: "as",
}
store := &mockTwitterJobStore{
kv: map[string]string{"last_twitted_job_id": "100"},
jobs: []*job.JobPost{
{ID: 101, JobTitle: "Senior Go Engineer", Company: "Acme", Location: "Remote", SalaryRange: "$150k-$180k", Slug: "go-101"},
{ID: 102, JobTitle: "Backend Go Developer", Company: "Beta", Location: "NYC", SalaryRange: "$140k-$170k", Slug: "go-102"},
{ID: 103, JobTitle: "Staff Go Architect", Company: "Gamma", Location: "SF", SalaryRange: "$190k-$220k", Slug: "go-103"},
},
}
client := NewTwitterV2Client(cfg)
client.Endpoint = srv.URL

sat := time.Date(2026, time.December, 19, 10, 0, 0, 0, time.UTC)
if posted, skipped, err := runTwitterV2JobShare(context.Background(), cfg, store, client, sat, nil); err != nil || !skipped || posted != 0 {
t.Fatalf("weekend failed: posted=%d skipped=%v err=%v", posted, skipped, err)
}

mon := time.Date(2026, time.December, 14, 10, 0, 0, 0, time.UTC)
if posted, skipped, err := runTwitterV2JobShare(context.Background(), cfg, store, client, mon, nil); err != nil || skipped || posted != 2 {
t.Fatalf("weekday failed: posted=%d skipped=%v err=%v", posted, skipped, err)
}
if store.kv["last_twitted_job_id"] != "102" || len(received) != 2 {
t.Fatalf("unexpected cursor/tweets: cursor=%s count=%d", store.kv["last_twitted_job_id"], len(received))
}
}
