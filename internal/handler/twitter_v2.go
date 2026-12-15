// Author: Justyn Aaron Fraley
package handler

import (
"bytes"
"context"
"crypto/hmac"
"crypto/rand"
"crypto/sha1"
"encoding/base64"
"encoding/hex"
"encoding/json"
	"errors"
"fmt"
"io"
"net/http"
"net/url"
"sort"
"strconv"
"strings"
"time"

"github.com/golang-cafe/job-board/internal/config"
"github.com/golang-cafe/job-board/internal/job"
"github.com/golang-cafe/job-board/internal/middleware"
"github.com/golang-cafe/job-board/internal/server"
)

const (
defaultTwitterV2Endpoint = "https://" + "https://twitter.com"
defaultDailyJobsCap      = 2
)

type twitterJobStore interface {
GetValue(key string) (string, error)
SetValue(key, val string) error
GetLastNJobsFromID(max, jobID int) ([]*job.JobPost, error)
}

type TwitterV2Client struct {
Endpoint          string
ConsumerKey       string
ConsumerSecret    string
AccessToken       string
AccessTokenSecret string
HTTPClient        *http.Client
NowFunc           func() time.Time
NonceFunc         func() (string, error)
}

type tweetV2Request struct {
Text string `json:"text"`
}

func NewTwitterV2Client(cfg config.Config) *TwitterV2Client {
return &TwitterV2Client{
Endpoint:          defaultTwitterV2Endpoint,
ConsumerKey:       cfg.TwitterClientKey,
ConsumerSecret:    cfg.TwitterClientSecret,
AccessToken:       cfg.TwitterAccessToken,
AccessTokenSecret: cfg.TwitterAccessTokenSecret,
HTTPClient:        &http.Client{Timeout: 15 * time.Second},
NowFunc:           time.Now,
NonceFunc:         generateOAuthNonce,
}
}

func generateOAuthNonce() (string, error) {
buf := make([]byte, 16)
if _, err := rand.Read(buf); err != nil {
return "", err
}
return hex.EncodeToString(buf), nil
}

func oauthPercentEncode(s string) string {
var buf strings.Builder
for i := 0; i < len(s); i++ {
c := s[i]
if (c >= 'A' && c <= 'Z') ||
(c >= 'a' && c <= 'z') ||
(c >= '0' && c <= '9') ||
c == '-' || c == '.' || c == '_' || c == '~' {
buf.WriteByte(c)
} else {
fmt.Fprintf(&buf, "%%%02X", c)
}
}
return buf.String()
}

func (c *TwitterV2Client) buildOAuthHeader(method, rawURL string, timestamp, nonce string) (string, error) {
parsed, err := url.Parse(rawURL)
if err != nil {
return "", fmt.Errorf("invalid twitter endpoint url: %w", err)
}

oauthParams := map[string]string{
"oauth_consumer_key":     c.ConsumerKey,
"oauth_nonce":            nonce,
"oauth_signature_method": "HMAC-SHA1",
"oauth_timestamp":        timestamp,
"oauth_token":            c.AccessToken,
"oauth_version":          "1.0",
}

allParams := make(map[string][]string)
for k, v := range oauthParams {
allParams[oauthPercentEncode(k)] = []string{oauthPercentEncode(v)}
}
for k, vals := range parsed.Query() {
ek := oauthPercentEncode(k)
for _, v := range vals {
allParams[ek] = append(allParams[ek], oauthPercentEncode(v))
}
}

keys := make([]string, 0, len(allParams))
for k := range allParams {
keys = append(keys, k)
}
sort.Strings(keys)

var paramPairs []string
for _, k := range keys {
vals := allParams[k]
sort.Strings(vals)
for _, v := range vals {
paramPairs = append(paramPairs, k+"="+v)
}
}

baseURL := fmt.Sprintf("%s://%s%s", parsed.Scheme, parsed.Host, parsed.EscapedPath())
paramString := strings.Join(paramPairs, "&")
signatureBase := strings.ToUpper(method) + "&" + oauthPercentEncode(baseURL) + "&" + oauthPercentEncode(paramString)

signingKey := oauthPercentEncode(c.ConsumerSecret) + "&" + oauthPercentEncode(c.AccessTokenSecret)
mac := hmac.New(sha1.New, []byte(signingKey))
mac.Write([]byte(signatureBase))
signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))

oauthParams["oauth_signature"] = signature

headerKeys := make([]string, 0, len(oauthParams))
for k := range oauthParams {
headerKeys = append(headerKeys, k)
}
sort.Strings(headerKeys)

var headerParts []string
for _, k := range headerKeys {
headerParts = append(headerParts, fmt.Sprintf(`%s="%s"`, oauthPercentEncode(k), oauthPercentEncode(oauthParams[k])))
}

return "OAuth " + strings.Join(headerParts, ", "), nil
}

func (c *TwitterV2Client) PostTweet(ctx context.Context, text string) error {
if strings.TrimSpace(text) == "" {
return errors.New("tweet text cannot be empty")
}

payload, err := json.Marshal(tweetV2Request{Text: text})
if err != nil {
return fmt.Errorf("failed to marshal tweet payload: %w", err)
}

nowFn := c.NowFunc
if nowFn == nil {
nowFn = time.Now
}
nonceFn := c.NonceFunc
if nonceFn == nil {
nonceFn = generateOAuthNonce
}

nonce, err := nonceFn()
if err != nil {
return fmt.Errorf("failed to generate oauth nonce: %w", err)
}
timestamp := strconv.FormatInt(nowFn().UTC().Unix(), 10)

authHeader, err := c.buildOAuthHeader(http.MethodPost, c.Endpoint, timestamp, nonce)
if err != nil {
return err
}

req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(payload))
if err != nil {
return fmt.Errorf("failed to build twitter v2 request: %w", err)
}
req.Header.Set("Authorization", authHeader)
req.Header.Set("Content-Type", "application/json")

httpClient := c.HTTPClient
if httpClient == nil {
httpClient = &http.Client{Timeout: 15 * time.Second}
}

resp, err := httpClient.Do(req)
if err != nil {
return fmt.Errorf("twitter v2 request failed: %w", err)
}
defer resp.Body.Close()

if resp.StatusCode < 200 || resp.StatusCode >= 300 {
respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
return fmt.Errorf("twitter v2 api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
}

return nil
}

func isWeekdayUTC(t time.Time) bool {
wd := t.UTC().Weekday()
return wd >= time.Monday && wd <= time.Friday
}

func formatJobTweet(cfg config.Config, j *job.JobPost) string {
return fmt.Sprintf(
"%s with %s - %s | %s\n\n#%s #jobs\n\n%s://%s/job/%s",
j.JobTitle,
j.Company,
j.Location,
j.SalaryRange,
cfg.SiteJobCategory,
cfg.URLProtocol,
cfg.SiteHost,
j.Slug,
)
}

func runTwitterV2JobShare(ctx context.Context, cfg config.Config, store twitterJobStore, client *TwitterV2Client, now time.Time, logFn func(error, string)) (int, bool, error) {
if !isWeekdayUTC(now) {
return 0, true, nil
}

lastTwittedJobIDStr, err := store.GetValue("last_twitted_job_id")
if err != nil {
if logFn != nil {
logFn(err, "unable to retrieve last twitter job id")
}
return 0, false, err
}

lastTwittedJobID, err := strconv.Atoi(lastTwittedJobIDStr)
if err != nil {
if logFn != nil {
logFn(err, "unable to convert job str to id")
}
return 0, false, err
}

limit := cfg.TwitterJobsToPost
if limit <= 0 || limit > defaultDailyJobsCap {
limit = defaultDailyJobsCap
}

jobPosts, err := store.GetLastNJobsFromID(limit, lastTwittedJobID)
if err != nil {
if logFn != nil {
logFn(err, "unable to fetch jobs for twitter v2 scheduler")
}
return 0, false, err
}

if len(jobPosts) == 0 {
return 0, false, nil
}

postedCount := 0
lastJobID := lastTwittedJobID

for _, j := range jobPosts {
tweetText := formatJobTweet(cfg, j)
if err := client.PostTweet(ctx, tweetText); err != nil {
if logFn != nil {
logFn(err, "unable to post tweet via twitter v2 api")
}
continue
}
lastJobID = j.ID
postedCount++

lastJobIDStr := strconv.Itoa(lastJobID)
if err := store.SetValue("last_twitted_job_id", lastJobIDStr); err != nil {
if logFn != nil {
logFn(err, fmt.Sprintf("unable to save last twitter job id to db as %s", lastJobIDStr))
}
return postedCount, false, err
}
}

return postedCount, false, nil
}

func TriggerTwitterV2Scheduler(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
return middleware.MachineAuthenticatedMiddleware(
svr.GetConfig().MachineToken,
func(w http.ResponseWriter, r *http.Request) {
now := time.Now().UTC()
if !isWeekdayUTC(now) {
svr.JSON(w, http.StatusOK, map[string]interface{}{
"status": "skipped_weekend",
})
return
}

go func() {
cfg := svr.GetConfig()
client := NewTwitterV2Client(cfg)
posted, _, err := runTwitterV2JobShare(context.Background(), cfg, jobRepo, client, now, svr.Log)
if err != nil {
return
}
svr.Log(nil, fmt.Sprintf("posted %d jobs to twitter v2", posted))
}()

svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
},
)
}
