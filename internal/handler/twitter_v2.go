package handler

import (
	"context"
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

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

const (
	twitterV2DateKey   = "last_twitter_v2_shared_date"
	twitterV2CursorKey = "last_twitter_v2_job_id"
	// Twitter limits tweet text to 280 characters (code points).
	twitterV2TweetLimit = 280
)

// twitterV2Client is a minimal client for the Twitter API v2 "Create Tweet"
// endpoint (POST /2/tweets), see
// https://developer.twitter.com/en/docs/twitter-api/tweets/manage-tweets/api-reference/post-tweets
//
// It supports the two authentication modes the v2 API accepts for that
// endpoint:
//   - app-only auth via a Bearer token (TWITTER_BEARER_TOKEN), and
//   - user-context OAuth 1.0a (RFC 5849, HMAC-SHA1) using the existing
//     TWITTER_* env credentials.
type twitterV2Client struct {
	apiURL            string
	consumerKey       string
	consumerSecret    string
	accessToken       string
	accessTokenSecret string
	bearerToken       string
	httpClient        *http.Client
	now               func() time.Time
}

func newTwitterV2Client(cfg config.Config, httpClient *http.Client) *twitterV2Client {
	apiURL := cfg.TwitterAPIURL
	if apiURL == "" {
		apiURL = "https://api.twitter.com"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &twitterV2Client{
		apiURL:            strings.TrimRight(apiURL, "/"),
		consumerKey:       cfg.TwitterClientKey,
		consumerSecret:    cfg.TwitterClientSecret,
		accessToken:       cfg.TwitterAccessToken,
		accessTokenSecret: cfg.TwitterAccessTokenSecret,
		bearerToken:       cfg.TwitterBearerToken,
		httpClient:        httpClient,
		now:               time.Now,
	}
}

// postTweet posts text as a new tweet and returns the created tweet id.
func (c *twitterV2Client) postTweet(ctx context.Context, text string) (string, error) {
	form := url.Values{}
	form.Set("text", text)
	body := form.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL+"/2/tweets", strings.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("twitter: building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := c.authorize(req, body); err != nil {
		return "", err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("twitter: posting tweet: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("twitter: reading response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("twitter: unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("twitter: decoding response: %w", err)
	}
	if out.Data.ID == "" {
		return "", fmt.Errorf("twitter: response did not contain a tweet id: %s", strings.TrimSpace(string(raw)))
	}
	return out.Data.ID, nil
}

// authorize sets the Authorization header on req. When a Bearer token is
// configured it is used (app-only auth). Otherwise the request is signed with
// OAuth 1.0a (RFC 5849): for application/x-www-form-urlencoded POST bodies the
// body parameters are part of the signature base string.
func (c *twitterV2Client) authorize(req *http.Request, formBody string) error {
	if c.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearerToken)
		return nil
	}
	if c.consumerKey == "" || c.accessToken == "" {
		return fmt.Errorf("twitter: no credentials configured; set TWITTER_BEARER_TOKEN or the TWITTER_ACCESS_TOKEN/TWITTER_ACCESS_TOKEN_SECRET/TWITTER_CLIENT_KEY/TWITTER_CLIENT_SECRET pair")
	}

	params := url.Values{}
	params.Set("oauth_consumer_key", c.consumerKey)
	params.Set("oauth_nonce", newOAuth10aNonce())
	params.Set("oauth_signature_method", "HMAC-SHA1")
	params.Set("oauth_timestamp", strconv.FormatInt(c.now().Unix(), 10))
	params.Set("oauth_token", c.accessToken)
	params.Set("oauth_version", "1.0")

	base := oauth10aSignatureBaseString(req.Method, req.URL.String(), params, formBody)
	key := oauth10aEscape(c.consumerSecret) + "&" + oauth10aEscape(c.accessTokenSecret)
	signature := oauth10aHMACSHA1(base, key)

	// OAuth header parameters are percent-encoded (RFC 5849 section 3.2.2) and
	// oauth_signature must be the last parameter (section 3.2.1).
	parts := []string{
		"oauth_consumer_key=\"" + oauth10aEscape(c.consumerKey) + "\"",
		"oauth_nonce=\"" + params.Get("oauth_nonce") + "\"",
		"oauth_signature_method=\"HMAC-SHA1\"",
		"oauth_timestamp=\"" + params.Get("oauth_timestamp") + "\"",
		"oauth_token=\"" + oauth10aEscape(c.accessToken) + "\"",
		"oauth_version=\"1.0\"",
		"oauth_signature=\"" + oauth10aEscape(signature) + "\"",
	}
	req.Header.Set("Authorization", "OAuth "+strings.Join(parts, ", "))
	return nil
}

// newOAuth10aNonce returns a random 16-byte hex nonce.
func newOAuth10aNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// oauth10aEscape percent-encodes s per RFC 5849 section 3.6 (RFC 3986
// percent-encoding restricted to the unreserved character set).
func oauth10aEscape(s string) string {
	e := url.QueryEscape(s)
	e = strings.ReplaceAll(e, "+", "%20")
	e = strings.ReplaceAll(e, "*", "%2A")
	e = strings.ReplaceAll(e, "%7E", "~")
	return e
}

// oauth10aSignatureBaseString builds the signature base string per RFC 5849
// section 3.4.1. It merges the OAuth protocol parameters, the query component
// of requestURL and, when formBody is non-empty, the
// application/x-www-form-urlencoded body parameters; the merged set is
// percent-encoded and sorted by encoded name then encoded value, as shown in
// the worked example of section 3.4.1.1.
func oauth10aSignatureBaseString(method, requestURL string, params url.Values, formBody string) string {
	u, err := url.Parse(requestURL)
	if err != nil {
		return ""
	}
	var pairs [][2]string
	add := func(k, v string) { pairs = append(pairs, [2]string{k, v}) }
	for k, vs := range u.Query() {
		for _, v := range vs {
			add(k, v)
		}
	}
	for k, vs := range params {
		for _, v := range vs {
			add(k, v)
		}
	}
	if formBody != "" {
		if body, err := url.ParseQuery(formBody); err == nil {
			for k, vs := range body {
				for _, v := range vs {
					add(k, v)
				}
			}
		}
	}
	enc := make([][2]string, 0, len(pairs))
	for _, p := range pairs {
		enc = append(enc, [2]string{oauth10aEscape(p[0]), oauth10aEscape(p[1])})
	}
	sort.Slice(enc, func(i, j int) bool {
		if enc[i][0] != enc[j][0] {
			return enc[i][0] < enc[j][0]
		}
		return enc[i][1] < enc[j][1]
	})
	parts := make([]string, 0, len(enc))
	for _, p := range enc {
		parts = append(parts, p[0]+"="+p[1])
	}
	// Base string URI: lowercase scheme and host, default ports excluded, no
	// query or fragment (RFC 5849 section 3.4.1.2).
	baseURI := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.Path
	return strings.ToUpper(method) + "&" + oauth10aEscape(baseURI) + "&" + oauth10aEscape(strings.Join(parts, "&"))
}

// oauth10aHMACSHA1 computes the base64 HMAC-SHA1 signature of base with key.
func oauth10aHMACSHA1(base, key string) string {
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write([]byte(base))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// isWeekday reports whether t falls on a weekday (Monday to Friday).
func isWeekday(t time.Time) bool {
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
}

// buildTwitterV2TweetText renders a job in the same format the legacy
// scheduler used, truncated to Twitter's 280 code point limit.
func buildTwitterV2TweetText(j *job.JobPost, cfg config.Config) string {
	text := fmt.Sprintf("%s with %s - %s | %s\n\n#%s #%sjobs\n\n%s%s/job/%s",
		j.JobTitle, j.Company, j.Location, j.SalaryRange,
		cfg.SiteJobCategory, cfg.SiteJobCategory,
		cfg.URLProtocol, cfg.SiteHost, j.Slug)
	runes := []rune(text)
	if len(runes) <= twitterV2TweetLimit {
		return text
	}
	return string(runes[:twitterV2TweetLimit-1]) + "\u2026"
}

// TriggerTwitterJobsScheduler shares recently approved jobs on Twitter using
// the Twitter API v2, re-implementing the /x/task/twitter-scheduler logic for
// the new API (issue #97): tweets are shared once a day, up to
// TwitterJobsToPost jobs, and on weekdays only. The legacy handler is left
// untouched.
func TriggerTwitterJobsScheduler(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			now := time.Now().UTC()
			if !isWeekday(now) {
				svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "skipped", "reason": "weekend"})
				return
			}
			go func() {
				cfg := svr.GetConfig()
				today := now.Format("2006-01-02")

				if lastSharedDate, err := jobRepo.GetValue(twitterV2DateKey); err == nil && lastSharedDate == today {
					log.Printf("twitter v2: already shared on %s, skipping\n", today)
					return
				}

				cursorStr, err := jobRepo.GetValue(twitterV2CursorKey)
				if err != nil {
					if err == sql.ErrNoRows {
						// First run: start after the newest job so the
						// historical back-catalog is not re-tweeted.
						maxID, merr := jobRepo.MaxJobID()
						if merr != nil {
							svr.Log(merr, "twitter v2: unable to initialize cursor to max job id")
							return
						}
						cursorStr = strconv.Itoa(maxID)
					} else {
						svr.Log(err, "twitter v2: unable to retrieve last shared job id")
						return
					}
				}
				cursor, err := strconv.Atoi(cursorStr)
				if err != nil {
					svr.Log(err, "twitter v2: unable to convert cursor to int")
					return
				}

				jobPosts, err := jobRepo.GetLastNJobsFromID(cfg.TwitterJobsToPost, cursor)
				if err != nil {
					svr.Log(err, "twitter v2: unable to load jobs")
					return
				}
				log.Printf("twitter v2: found %d/%d jobs to post on twitter\n", len(jobPosts), cfg.TwitterJobsToPost)
				if len(jobPosts) == 0 {
					return
				}

				client := newTwitterV2Client(cfg, nil)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()

				posted := 0
				for _, j := range jobPosts {
					tweetID, err := client.postTweet(ctx, buildTwitterV2TweetText(j, cfg))
					if err != nil {
						svr.Log(err, fmt.Sprintf("twitter v2: unable to post tweet for job %d", j.ID))
						continue
					}
					log.Printf("twitter v2: posted tweet %s for job %d\n", tweetID, j.ID)
					cursor = j.ID
					posted++
				}
				if posted == 0 {
					return
				}
				if err := jobRepo.UpsertValue(twitterV2CursorKey, strconv.Itoa(cursor)); err != nil {
					svr.Log(err, "twitter v2: unable to save last shared job id")
					return
				}
				if err := jobRepo.UpsertValue(twitterV2DateKey, today); err != nil {
					svr.Log(err, "twitter v2: unable to save last shared date")
					return
				}
				log.Printf("twitter v2: posted %d jobs, cursor now %d\n", posted, cursor)
			}()
			svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		},
	)
}
