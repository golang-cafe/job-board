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

"github.com/golang-cafe/job-board/internal/config"
"github.com/golang-cafe/job-board/internal/job"
)

type mockLinkedInJobStore struct {
kv   map[string]string
jobs []*job.JobPost
}

func (m *mockLinkedInJobStore) GetValue(key string) (string, error) { return m.kv[key], nil }
func (m *mockLinkedInJobStore) SetValue(key, val string) error      { m.kv[key] = val; return nil }
func (m *mockLinkedInJobStore) GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error) {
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

func TestNormalizeLinkedInAuthorURN(t *testing.T) {
if got := normalizeLinkedInAuthorURN("urn:li:organization:123456"); got != "urn:li:organization:123456" {
t.Fatalf("unexpected URN: %s", got)
}
if got := normalizeLinkedInAuthorURN("https://" + "https:///company/987654/"); got != "urn:li:organization:987654" {
t.Fatalf("expected organization URN from company URL, got: %s", got)
}
if got := normalizeLinkedInAuthorURN("abc123xyz"); got != "urn:li:person:abc123xyz" {
t.Fatalf("expected person URN, got: %s", got)
}
}
func TestRunLinkedInJobShare_PostsAndUpdatesCursor(t *testing.T) {
var payloads []linkedInUGCPostRequest
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
if r.Header.Get("Authorization") != "Bearer test-li-token" {
t.Fatalf("unexpected auth header: %s", r.Header.Get("Authorization"))
}
if r.Header.Get("X-Restli-Protocol-Version") != "2.0.0" {
t.Fatalf("missing X-Restli-Protocol-Version header")
}
body, _ := io.ReadAll(r.Body)
var req linkedInUGCPostRequest
if err := json.Unmarshal(body, &req); err != nil {
t.Fatalf("invalid json payload: %v", err)
}
payloads = append(payloads, req)
w.WriteHeader(http.StatusCreated)
_, _ = w.Write([]byte(`{"id":"urn:li:share:999"}`))
}))
defer srv.Close()
cfg := config.Config{
SiteJobCategory:     "golang",
URLProtocol:         "https",
SiteHost:            "golang.cafe",
TwitterJobsToPost:   2,
LinkedInAccessToken: "test-li-token",
LinkedInAuthorURN:   "urn:li:organization:555111",
}
store := &mockLinkedInJobStore{
		kv: map[string]string{"last_linkedin_job_id": "50"},
		jobs: []*job.JobPost{
{ID: 51, JobTitle: "Go Systems Engineer", Company: "Alpha", Location: "Remote", SalaryRange: "$160k", Slug: "go-51"},
{ID: 52, JobTitle: "Distributed Go Dev", Company: "Beta", Location: "London", SalaryRange: "$145k", Slug: "go-52"},
{ID: 53, JobTitle: "Principal Go Engineer", Company: "Gamma", Location: "Berlin", SalaryRange: "$180k", Slug: "go-53"},
},
}
client := NewLinkedInClient(cfg)
client.Endpoint = srv.URL
posted, err := runLinkedInJobShare(context.Background(), cfg, store, client, nil)
if err != nil || posted != 2 {
t.Fatalf("expected 2 shared posts, got posted=%d err=%v", posted, err)
}
if store.kv["last_linkedin_job_id"] != "52" {
t.Fatalf("expected cursor updated to 52, got %s", store.kv["last_linkedin_job_id"])
}
if len(payloads) != 2 || payloads[0].Author != "urn:li:organization:555111" {
t.Fatalf("unexpected payloads: %+v", payloads)
}
if !strings.Contains(payloads[0].SpecificContent.ShareContent.ShareCommentary.Text, "Go Systems Engineer with Alpha") {
t.Fatalf("unexpected commentary text: %s", payloads[0].SpecificContent.ShareContent.ShareCommentary.Text)
}
}
