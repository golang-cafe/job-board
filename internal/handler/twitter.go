package handler

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

const (
	// lastTwittedJobIDMetaKey is the meta table key holding the id of the
	// last job posted on twitter, the same cursor the legacy twitter
	// scheduler used (and telegram uses with last_telegram_job_id) to avoid
	// posting the same job twice.
	lastTwittedJobIDMetaKey = "last_twitted_job_id"
	// lastTwitterSharedDateMetaKey is the meta table key holding the last
	// day (YYYY-MM-DD, UTC) jobs were shared on twitter. It enforces the
	// "once a day" rule of #97 even when the task endpoint is triggered
	// more than once on the same day.
	lastTwitterSharedDateMetaKey = "last_twitter_shared_date"
	// maxTwitterJobsPerDay is the maximum number of jobs shared on twitter
	// per day, as requested in #97 ("2 jobs per day").
	maxTwitterJobsPerDay = 2
	// maxTweetLength is the maximum length of a tweet. X weights characters
	// when counting, counting runes is a close enough approximation to keep
	// long job titles from being rejected by the API.
	maxTweetLength = 280
)

// createTweetRequest is the request body of the X API v2 create tweet
// endpoint (POST /2/tweets), see
// https://developer.twitter.com/en/docs/twitter-api/tweets/manage-tweets/quick-start
type createTweetRequest struct {
	Text string `json:"text"`
}

// twitterClient posts tweets through the X API v2 create tweet endpoint,
// authenticating with OAuth 1.0a user context (the four credentials the site
// already configures for twitter). The API endpoint comes from the site
// config (TWITTER_API_URL) so the client can be pointed at a local stub when
// testing without a twitter account.
type twitterClient struct {
	httpClient        *http.Client
	apiURL            string
	consumerKey       string
	consumerSecret    string
	accessToken       string
	accessTokenSecret string
	// nonce and now are replaceable in tests to get deterministic signatures.
	nonce func() string
	now   func() time.Time
}

func newTwitterClient(cfg config.Config) *twitterClient {
	apiURL := cfg.TwitterAPIURL
	if apiURL == "" {
		apiURL = "https://api.twitter.com/2/tweets"
	}
	return &twitterClient{
		httpClient:        &http.Client{Timeout: 15 * time.Second},
		apiURL:            apiURL,
		consumerKey:       cfg.TwitterClientKey,
		consumerSecret:    cfg.TwitterClientSecret,
		accessToken:       cfg.TwitterAccessToken,
		accessTokenSecret: cfg.TwitterAccessTokenSecret,
		nonce:             generateOAuthNonce,
		now:               time.Now,
	}
}

func generateOAuthNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(b)
}

// oauthPercentEncode percent encodes a string as required by RFC 5849
// section 3.6: every byte outside the unreserved set
// (A-Z a-z 0-9 - . _ ~) is encoded.
func oauthPercentEncode(s string) string {
	var buf bytes.Buffer
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			buf.WriteByte(c)
		} else {
			fmt.Fprintf(&buf, "%%%02X", c)
		}
	}
	return buf.String()
}

// oauthSignature computes the HMAC-SHA1 signature of a request following
// RFC 5849 section 3.4.2. params must contain every parameter taking part in
// the signature (the oauth_* protocol parameters plus any query and
// form-encoded body parameters); baseURL is the request URL without query
// string or fragment.
func oauthSignature(method, baseURL string, params map[string]string, consumerSecret, tokenSecret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, oauthPercentEncode(k)+"="+oauthPercentEncode(params[k]))
	}
	baseString := strings.ToUpper(method) + "&" +
		oauthPercentEncode(baseURL) + "&" +
		oauthPercentEncode(strings.Join(pairs, "&"))
	signingKey := oauthPercentEncode(consumerSecret) + "&" + oauthPercentEncode(tokenSecret)
	mac := hmac.New(sha1.New, []byte(signingKey))
	mac.Write([]byte(baseString))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// oauthParams returns the OAuth 1.0a protocol parameters for a request to
// rawURL, merged with the URL query parameters and any extra (form-encoded
// body) parameters, together with the signature base URL. A JSON request
// body, like the one POST /2/tweets takes, is not part of the signature, so
// no extra parameters are passed when posting a tweet.
func oauthParams(rawURL string, extra map[string]string, consumerKey, accessToken, nonce string, timestamp time.Time) (map[string]string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	params := map[string]string{
		"oauth_consumer_key":     consumerKey,
		"oauth_nonce":            nonce,
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        strconv.FormatInt(timestamp.Unix(), 10),
		"oauth_token":            accessToken,
		"oauth_version":          "1.0",
	}
	for k, vs := range u.Query() {
		for _, v := range vs {
			params[k] = v
		}
	}
	for k, v := range extra {
		params[k] = v
	}
	baseURL := u.Scheme + "://" + u.Host + u.Path
	return params, baseURL, nil
}

// authorizationHeader builds the OAuth 1.0a Authorization header for a
// request, following RFC 5849 section 3.5.1.
func (c *twitterClient) authorizationHeader(method, rawURL string) (string, error) {
	params, baseURL, err := oauthParams(rawURL, nil, c.consumerKey, c.accessToken, c.nonce(), c.now())
	if err != nil {
		return "", err
	}
	params["oauth_signature"] = oauthSignature(method, baseURL, params, c.consumerSecret, c.accessTokenSecret)
	keys := make([]string, 0, len(params))
	for k := range params {
		if strings.HasPrefix(k, "oauth_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, oauthPercentEncode(k)+"=\""+oauthPercentEncode(params[k])+"\"")
	}
	return "OAuth " + strings.Join(parts, ", "), nil
}

// formatTweetText renders a job in the same format the legacy twitter and
// the telegram schedulers post. When the result would exceed the maximum
// tweet length the job title part is truncated (keeping the hashtags and the
// job URL intact) instead of letting the API reject the tweet.
func formatTweetText(j *job.JobPost, cfg config.Config) string {
	head := fmt.Sprintf("%s with %s - %s | %s", j.JobTitle, j.Company, j.Location, j.SalaryRange)
	tail := fmt.Sprintf("\n\n#%s #%sjobs\n\n%s%s/job/%s", cfg.SiteJobCategory, cfg.SiteJobCategory, cfg.URLProtocol, cfg.SiteHost, j.Slug)
	full := head + tail
	if utf8.RuneCountInString(full) <= maxTweetLength {
		return full
	}
	allowedHeadRunes := maxTweetLength - utf8.RuneCountInString(tail) - 1 // 1 for the ellipsis
	if allowedHeadRunes <= 0 {
		runes := []rune(full)
		return string(runes[:maxTweetLength])
	}
	headRunes := []rune(head)
	if len(headRunes) > allowedHeadRunes {
		head = string(headRunes[:allowedHeadRunes])
	}
	return head + "…" + tail
}

// postTweet publishes a single tweet through the X API v2 endpoint.
func (c *twitterClient) postTweet(text string) error {
	if strings.TrimSpace(c.consumerKey) == "" || strings.TrimSpace(c.consumerSecret) == "" ||
		strings.TrimSpace(c.accessToken) == "" || strings.TrimSpace(c.accessTokenSecret) == "" {
		return fmt.Errorf("twitter api credentials are not configured")
	}
	body, err := json.Marshal(createTweetRequest{Text: text})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.apiURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	authHeader, err := c.authorizationHeader(http.MethodPost, c.apiURL)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("twitter v2 api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// isWeekday reports whether t falls on a Monday to Friday. The check is
// done in UTC so the result does not depend on the timezone the server
// happens to run in.
func isWeekday(t time.Time) bool {
	wd := t.UTC().Weekday()
	return wd >= time.Monday && wd <= time.Friday
}

// twitterDailyLimit resolves how many jobs may be shared on twitter today:
// the configured TWITTER_JOBS_TO_POST, capped at maxTwitterJobsPerDay as
// requested in #97.
func twitterDailyLimit(configured int) int {
	if configured <= 0 || configured > maxTwitterJobsPerDay {
		return maxTwitterJobsPerDay
	}
	return configured
}

// twitterSchedulerSkipReason returns a non empty reason when the twitter
// jobs scheduler must not run at time now, given the day jobs were last
// shared on (YYYY-MM-DD, UTC, empty when never).
func twitterSchedulerSkipReason(now time.Time, lastSharedDate string) string {
	if !isWeekday(now) {
		return fmt.Sprintf("weekend (%s)", now.UTC().Weekday().String())
	}
	if strings.TrimSpace(lastSharedDate) == now.UTC().Format("2006-01-02") {
		return "jobs already shared today"
	}
	return ""
}

// twitterCursor reads the last_twitted_job_id cursor from the meta table,
// returning 0 when it has not been set yet.
func twitterCursor(jobRepo *job.Repository) (int, error) {
	lastTwittedJobIDStr, err := jobRepo.GetValue(lastTwittedJobIDMetaKey)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if strings.TrimSpace(lastTwittedJobIDStr) == "" {
		return 0, nil
	}
	return strconv.Atoi(lastTwittedJobIDStr)
}

// saveTwitterProgress stores the advanced cursor and marks today as the
// last day jobs were shared on twitter.
func saveTwitterProgress(svr server.Server, jobRepo *job.Repository, lastJobID int, now time.Time) {
	lastJobIDStr := strconv.Itoa(lastJobID)
	if err := jobRepo.UpsertValue(lastTwittedJobIDMetaKey, lastJobIDStr); err != nil {
		svr.Log(err, fmt.Sprintf("unable to save last twitter job id to db as %s", lastJobIDStr))
		return
	}
	today := now.UTC().Format("2006-01-02")
	if err := jobRepo.UpsertValue(lastTwitterSharedDateMetaKey, today); err != nil {
		svr.Log(err, fmt.Sprintf("unable to save last twitter shared date to db as %s", today))
		return
	}
	log.Printf("updated last twitted job id to %s\n", lastJobIDStr)
}

// runTwitterJobsScheduler shares the next batch of jobs on twitter. It is
// the testable core of TriggerTwitterJobsScheduler with the clock and the
// twitter client injected.
func runTwitterJobsScheduler(svr server.Server, jobRepo *job.Repository, client *twitterClient, now time.Time) {
	cfg := svr.GetConfig()
	lastSharedDate, err := jobRepo.GetValue(lastTwitterSharedDateMetaKey)
	if err != nil && err != sql.ErrNoRows {
		svr.Log(err, "unable to retrieve last twitter shared date")
		return
	}
	if reason := twitterSchedulerSkipReason(now, lastSharedDate); reason != "" {
		log.Printf("skipping twitter jobs scheduler: %s\n", reason)
		return
	}
	lastTwittedJobID, err := twitterCursor(jobRepo)
	if err != nil {
		svr.Log(err, "unable to retrieve last twitter job id")
		return
	}
	jobsToPost := twitterDailyLimit(cfg.TwitterJobsToPost)
	jobPosts, err := jobRepo.GetLastNJobsFromID(jobsToPost, lastTwittedJobID)
	if err != nil {
		svr.Log(err, "unable to retrieve jobs to post on twitter")
		return
	}
	log.Printf("found %d/%d jobs to post on twitter\n", len(jobPosts), jobsToPost)
	lastJobID := lastTwittedJobID
	posted := 0
	for _, j := range jobPosts {
		if err := client.postTweet(formatTweetText(j, cfg)); err != nil {
			// Stop at the first failure: the cursor below only advances
			// past jobs that were actually posted, so this job (and the
			// ones after it) are retried on the next run instead of
			// being skipped forever.
			svr.Log(err, "unable to post tweet")
			break
		}
		lastJobID = j.ID
		posted++
	}
	if posted == 0 {
		return
	}
	saveTwitterProgress(svr, jobRepo, lastJobID, now)
	log.Printf("posted last %d jobs to twitter", posted)
}

// TriggerTwitterJobsScheduler re-implements the legacy twitter scheduler of
// #97 on top of the X API v2: it is machine authenticated, runs
// asynchronously, and shares up to 2 new jobs a day (week days only) picking
// up from the last_twitted_job_id cursor stored in the meta table.
func TriggerTwitterJobsScheduler(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			go runTwitterJobsScheduler(svr, jobRepo, newTwitterClient(svr.GetConfig()), time.Now())
			svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		},
	)
}
