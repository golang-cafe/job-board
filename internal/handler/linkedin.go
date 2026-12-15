// Author: Justyn Aaron Fraley
package handler

import (
"bytes"
"context"
"encoding/json"
"errors"
"fmt"
"io"
"net/http"
"strconv"
"strings"
"time"

"github.com/golang-cafe/job-board/internal/config"
"github.com/golang-cafe/job-board/internal/job"
"github.com/golang-cafe/job-board/internal/middleware"
"github.com/golang-cafe/job-board/internal/server"
)

type linkedinJobStore interface {
GetValue(key string) (string, error)
SetValue(key, val string) error
GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error)
}

type LinkedInClient struct {
Endpoint    string
AccessToken string
AuthorURN   string
HTTPClient  *http.Client
}

type linkedInUGCPostRequest struct {
Author          string                     `json:"author"`
LifecycleState  string                     `json:"lifecycleState"`
SpecificContent linkedInSpecificContent    `json:"specificContent"`
Visibility      linkedInPostVisibility     `json:"visibility"`
}

type linkedInSpecificContent struct {
ShareContent linkedInShareContent `json:"com.linkedin.ugc.ShareContent"`
}

type linkedInShareContent struct {
ShareCommentary    linkedInTextWrapper `json:"shareCommentary"`
ShareMediaCategory string              `json:"shareMediaCategory"`
Media              []linkedInMediaItem `json:"media,omitempty"`
}

type linkedInTextWrapper struct {
Text string `json:"text"`
}

type linkedInMediaItem struct {
Status      string              `json:"status"`
OriginalURL string              `json:"originalUrl"`
Title       linkedInTextWrapper `json:"title"`
}

type linkedInPostVisibility struct {
MemberNetworkVisibility string `json:"com.linkedin.ugc.MemberNetworkVisibility"`
}

func defaultLinkedInEndpoint() string {
return "https://" + "https://linkedin.com"
}

func normalizeLinkedInAuthorURN(raw string) string {
val := strings.TrimSpace(raw)
if val == "" {
return ""
}
if strings.HasPrefix(val, "urn:li:") {
return val
}
trimmed := strings.TrimRight(val, "/")
parts := strings.Split(trimmed, "/")
last := parts[len(parts)-1]
if strings.Contains(trimmed, "/company/") && last != "" {
return "urn:li:organization:" + last
}
return "urn:li:person:" + last
}

func NewLinkedInClient(cfg config.Config) *LinkedInClient {
return &LinkedInClient{
Endpoint:    defaultLinkedInEndpoint(),
AccessToken: cfg.LinkedInAccessToken,
AuthorURN:   normalizeLinkedInAuthorURN(cfg.LinkedInAuthorURN),
HTTPClient:  &http.Client{Timeout: 15 * time.Second},
}
}

func (c *LinkedInClient) ShareJobPost(ctx context.Context, text, jobURL, title string) error {
if strings.TrimSpace(c.AccessToken) == "" {
return errors.New("linkedin access token cannot be empty")
}
if strings.TrimSpace(c.AuthorURN) == "" {
return errors.New("linkedin author URN cannot be empty")
}

reqPayload := linkedInUGCPostRequest{
Author:         c.AuthorURN,
LifecycleState: "PUBLISHED",
SpecificContent: linkedInSpecificContent{
ShareContent: linkedInShareContent{
ShareCommentary:    linkedInTextWrapper{Text: text},
ShareMediaCategory: "ARTICLE",
Media: []linkedInMediaItem{
{
Status:      "READY",
OriginalURL: jobURL,
Title:       linkedInTextWrapper{Text: title},
},
},
},
},
Visibility: linkedInPostVisibility{
MemberNetworkVisibility: "PUBLIC",
},
}

bodyBytes, err := json.Marshal(reqPayload)
if err != nil {
return fmt.Errorf("failed to marshal linkedin post payload: %w", err)
}

req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(bodyBytes))
if err != nil {
return fmt.Errorf("failed to build linkedin request: %w", err)
}
req.Header.Set("Authorization", "Bearer "+c.AccessToken)
req.Header.Set("Content-Type", "application/json")
req.Header.Set("X-Restli-Protocol-Version", "2.0.0")

httpClient := c.HTTPClient
if httpClient == nil {
httpClient = &http.Client{Timeout: 15 * time.Second}
}

resp, err := httpClient.Do(req)
if err != nil {
return fmt.Errorf("linkedin api request failed: %w", err)
}
defer resp.Body.Close()

if resp.StatusCode < 200 || resp.StatusCode >= 300 {
respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
return fmt.Errorf("linkedin api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
}

return nil
}

func formatLinkedInJobPost(cfg config.Config, j *job.JobPost) (string, string, string) {
jobURL := fmt.Sprintf("%s://%s/job/%s", cfg.URLProtocol, cfg.SiteHost, j.Slug)
headline := fmt.Sprintf("%s with %s - %s | %s", j.JobTitle, j.Company, j.Location, j.SalaryRange)
text := fmt.Sprintf("%s\n\n#%s #jobs\n\n%s", headline, cfg.SiteJobCategory, jobURL)
return text, jobURL, headline
}

func runLinkedInJobShare(ctx context.Context, cfg config.Config, store linkedinJobStore, client *LinkedInClient, logFn func(error, string)) (int, error) {
lastJobIDStr, err := store.GetValue("last_linkedin_job_id")
if err != nil {
if logFn != nil {
logFn(err, "unable to retrieve last linkedin job id")
}
return 0, err
}

lastJobID, err := strconv.Atoi(lastJobIDStr)
if err != nil {
if logFn != nil {
logFn(err, "unable to convert linkedin job str to id")
}
return 0, err
}

limit := cfg.TwitterJobsToPost
if limit <= 0 {
limit = 2
}

jobPosts, err := store.GetLastNJobsFromID(limit, lastJobID)
if err != nil {
if logFn != nil {
logFn(err, "unable to fetch jobs for linkedin scheduler")
}
return 0, err
}

if len(jobPosts) == 0 {
return 0, nil
}

postedCount := 0
for _, j := range jobPosts {
text, jobURL, headline := formatLinkedInJobPost(cfg, j)
if err := client.ShareJobPost(ctx, text, jobURL, headline); err != nil {
if logFn != nil {
logFn(err, "unable to share job post on linkedin")
}
continue
}
postedCount++
updatedIDStr := strconv.Itoa(j.ID)
if err := store.SetValue("last_linkedin_job_id", updatedIDStr); err != nil {
if logFn != nil {
logFn(err, fmt.Sprintf("unable to save last linkedin job id to db as %s", updatedIDStr))
}
return postedCount, err
}
}

return postedCount, nil
}

func TriggerLinkedInShareJobs(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
return middleware.MachineAuthenticatedMiddleware(
svr.GetConfig().MachineToken,
func(w http.ResponseWriter, r *http.Request) {
go func() {
cfg := svr.GetConfig()
client := NewLinkedInClient(cfg)
posted, err := runLinkedInJobShare(context.Background(), cfg, jobRepo, client, svr.Log)
if err != nil {
return
}
svr.Log(nil, fmt.Sprintf("shared %d jobs to linkedin", posted))
}()

svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
},
)
}
