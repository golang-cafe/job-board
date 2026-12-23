package twitter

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
	"unicode"
	"unicode/utf8"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

const (
	// DefaultTweetsEndpoint is the Twitter/X API v2 Manage Tweets endpoint.
	DefaultTweetsEndpoint = "https://api.twitter.com/2/tweets"

	// MaxTweetLength is the standard Twitter/X character limit for a post.
	MaxTweetLength = 280

	// tcoURLLength is the fixed character count Twitter/X assigns to any https:// URL via t.co.
	tcoURLLength = 23

	maxErrorBodyBytes = 4096
)

// Credentials holds OAuth 1.0a user-context credentials for the Twitter/X API v2.
type Credentials struct {
	ConsumerKey       string
	ConsumerSecret    string
	AccessToken       string
	AccessTokenSecret string
}

// Client posts tweets using the Twitter/X API v2 (POST /2/tweets).
type Client struct {
	Endpoint   string
	HTTPClient *http.Client
	Creds      Credentials

	now   func() time.Time
	nonce func() (string, error)
}

// NewClient constructs a Twitter/X API v2 client using OAuth 1.0a user-context credentials.
func NewClient(creds Credentials, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		Endpoint:   DefaultTweetsEndpoint,
		HTTPClient: httpClient,
		Creds:      creds,
		now:        time.Now,
		nonce:      generateNonce,
	}
}

type createTweetRequest struct {
	Text string `json:"text"`
}

// TweetResponse represents the data object returned by POST /2/tweets.
type TweetResponse struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type createTweetEnvelope struct {
	Data   *TweetResponse `json:"data,omitempty"`
	Title  string         `json:"title,omitempty"`
	Detail string         `json:"detail,omitempty"`
}

// CreateTweet publishes a single tweet via Twitter/X API v2 POST /2/tweets.
func (c *Client) CreateTweet(ctx context.Context, text string) (*TweetResponse, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("twitter: tweet text cannot be empty")
	}
	if err := c.validateCredentials(); err != nil {
		return nil, err
	}

	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = DefaultTweetsEndpoint
	}

	payload, err := json.Marshal(createTweetRequest{Text: text})
	if err != nil {
		return nil, fmt.Errorf("twitter: marshal tweet payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("twitter: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	authHeader, err := c.buildOAuth1Header(http.MethodPost, endpoint)
	if err != nil {
		return nil, fmt.Errorf("twitter: sign request: %w", err)
	}
	req.Header.Set("Authorization", authHeader)

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("twitter: execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("twitter: read response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr createTweetEnvelope
		if jsonErr := json.Unmarshal(body, &apiErr); jsonErr == nil && (apiErr.Title != "" || apiErr.Detail != "") {
			return nil, fmt.Errorf("twitter: api returned %d (%s: %s)", resp.StatusCode, apiErr.Title, apiErr.Detail)
		}
		return nil, fmt.Errorf("twitter: api returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var env createTweetEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("twitter: decode response: %w", err)
	}
	if env.Data == nil || env.Data.ID == "" {
		return nil, errors.New("twitter: missing tweet id in response")
	}

	return env.Data, nil
}

func (c *Client) validateCredentials() error {
	switch {
	case strings.TrimSpace(c.Creds.ConsumerKey) == "":
		return errors.New("twitter: consumer key is required")
	case strings.TrimSpace(c.Creds.ConsumerSecret) == "":
		return errors.New("twitter: consumer secret is required")
	case strings.TrimSpace(c.Creds.AccessToken) == "":
		return errors.New("twitter: access token is required")
	case strings.TrimSpace(c.Creds.AccessTokenSecret) == "":
		return errors.New("twitter: access token secret is required")
	default:
		return nil
	}
}

// buildOAuth1Header constructs an RFC 5849 OAuth 1.0a HMAC-SHA1 Authorization header.
func (c *Client) buildOAuth1Header(method, rawURL string) (string, error) {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}

	nowFn := c.now
	if nowFn == nil {
		nowFn = time.Now
	}
	nonceFn := c.nonce
	if nonceFn == nil {
		nonceFn = generateNonce
	}

	nonce, err := nonceFn()
	if err != nil {
		return "", err
	}
	timestamp := strconv.FormatInt(nowFn().UTC().Unix(), 10)

	oauthParams := map[string]string{
		"oauth_consumer_key":     c.Creds.ConsumerKey,
		"oauth_nonce":            nonce,
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        timestamp,
		"oauth_token":            c.Creds.AccessToken,
		"oauth_version":          "1.0",
	}

	// Collect OAuth params and any URL query params (JSON body is excluded per RFC 5849 §3.4.1.3.1).
	type kv struct {
		k string
		v string
	}
	params := make([]kv, 0, len(oauthParams)+len(parsedURL.Query()))
	for k, v := range oauthParams {
		params = append(params, kv{k: percentEncode(k), v: percentEncode(v)})
	}
	for k, vals := range parsedURL.Query() {
		ek := percentEncode(k)
		for _, v := range vals {
			params = append(params, kv{k: ek, v: percentEncode(v)})
		}
	}
	sort.Slice(params, func(i, j int) bool {
		if params[i].k == params[j].k {
			return params[i].v < params[j].v
		}
		return params[i].k < params[j].k
	})

	var paramBuf strings.Builder
	for i, p := range params {
		if i > 0 {
			paramBuf.WriteByte('&')
		}
		paramBuf.WriteString(p.k)
		paramBuf.WriteByte('=')
		paramBuf.WriteString(p.v)
	}

	baseURL := fmt.Sprintf("%s://%s%s", strings.ToLower(parsedURL.Scheme), strings.ToLower(parsedURL.Host), parsedURL.EscapedPath())
	baseString := strings.ToUpper(method) + "&" + percentEncode(baseURL) + "&" + percentEncode(paramBuf.String())
	signingKey := percentEncode(c.Creds.ConsumerSecret) + "&" + percentEncode(c.Creds.AccessTokenSecret)

	mac := hmac.New(sha1.New, []byte(signingKey))
	_, _ = mac.Write([]byte(baseString))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	oauthParams["oauth_signature"] = signature

	keys := make([]string, 0, len(oauthParams))
	for k := range oauthParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var header strings.Builder
	header.WriteString("OAuth ")
	for i, k := range keys {
		if i > 0 {
			header.WriteString(", ")
		}
		header.WriteString(percentEncode(k))
		header.WriteString(`="`)
		header.WriteString(percentEncode(oauthParams[k]))
		header.WriteByte('"')
	}
	return header.String(), nil
}

// percentEncode encodes s per RFC 3986 §2.3 (as required by RFC 5849 §3.6).
func percentEncode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func generateNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// FormatJobTweet formats a job post into a tweet matching the legacy scheduler format
// while keeping the total weighted length within Twitter's 280-character limit.
func FormatJobTweet(j *job.JobPost, cfg config.Config) string {
	header := fmt.Sprintf("%s with %s - %s", j.JobTitle, j.Company, j.Location)
	if strings.TrimSpace(j.SalaryRange) != "" {
		header = fmt.Sprintf("%s | %s", header, j.SalaryRange)
	}

	tag := sanitizeHashtag(cfg.SiteJobCategory)
	hashtags := ""
	if tag != "" {
		hashtags = fmt.Sprintf("#%s #%sjobs", tag, tag)
	}

	jobURL := fmt.Sprintf("%s%s/job/%s", cfg.URLProtocol, cfg.SiteHost, j.Slug)

	suffix := "\n\n" + jobURL
	if hashtags != "" {
		suffix = "\n\n" + hashtags + "\n\n" + jobURL
	}

	// Calculate weighted length: Twitter counts URLs as 23 chars via t.co.
	nonURLLen := utf8.RuneCountInString(suffix) - utf8.RuneCountInString(jobURL)
	maxHeaderRunes := MaxTweetLength - nonURLLen - tcoURLLength
	if maxHeaderRunes < 0 {
		maxHeaderRunes = 0
	}
	header = truncateRunes(header, maxHeaderRunes)

	return header + suffix
}

func sanitizeHashtag(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}
