package twitter

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// APIBaseURL is the X/Twitter API v2 base URL.
const APIBaseURL = "https://api.twitter.com"

// MaxTweetRunes is the maximum number of characters accepted by the
// standard X/Twitter tweet endpoint. It is deliberately a simple rune count;
// X applies its own weighted counting rules before accepting a request.
const MaxTweetRunes = 280

// Credentials are the OAuth 1.0a user-context credentials used by the
// existing job board configuration.
type Credentials struct {
	ConsumerKey       string
	ConsumerSecret    string
	AccessToken       string
	AccessTokenSecret string
}

// Client is a minimal X/Twitter API v2 client that only supports creating a
// tweet. Keeping the client small makes the scheduler testable without any
// live credentials.
type Client struct {
	httpClient *http.Client
	baseURL    string
	creds      Credentials
	now        func() time.Time
	nonce      func() string
}

// NewClient returns a client for the public X/Twitter API.
func NewClient(httpClient *http.Client, creds Credentials) *Client {
	return NewClientWithBaseURL(httpClient, APIBaseURL, creds)
}

// NewClientWithBaseURL is the same as NewClient but allows tests to point the
// client at a local HTTP server.
func NewClientWithBaseURL(httpClient *http.Client, baseURL string, creds Credentials) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		httpClient: httpClient,
		baseURL:    strings.TrimRight(baseURL, "/"),
		creds:      creds,
		now:        time.Now,
		nonce:      randomNonce,
	}
}

// Tweet is the successfully created tweet returned by X.
type Tweet struct {
	ID   string
	Text string
}

// ValidationError describes a request that should not be sent to X.
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// APIError describes a non-2xx response from X. The response body is included
// because X returns useful details in JSON error payloads.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("twitter API returned HTTP %d: %s", e.StatusCode, e.Body)
}

// Post publishes one tweet using the X API v2 create-post endpoint.
func (c *Client) Post(ctx context.Context, text string) (Tweet, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Tweet{}, &ValidationError{Message: "tweet text cannot be empty"}
	}
	if utf8.RuneCountInString(text) > MaxTweetRunes {
		return Tweet{}, &ValidationError{Message: fmt.Sprintf("tweet text is longer than %d characters", MaxTweetRunes)}
	}
	if c.creds.ConsumerKey == "" || c.creds.ConsumerSecret == "" || c.creds.AccessToken == "" || c.creds.AccessTokenSecret == "" {
		return Tweet{}, &ValidationError{Message: "twitter OAuth credentials are incomplete"}
	}

	payload, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		return Tweet{}, fmt.Errorf("marshal tweet: %w", err)
	}

	endpoint := c.baseURL + "/2/tweets"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Tweet{}, fmt.Errorf("create tweet request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.authorizationHeader(http.MethodPost, endpoint))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Tweet{}, fmt.Errorf("post tweet: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Tweet{}, fmt.Errorf("read tweet response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Tweet{}, &APIError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}

	var out struct {
		Data struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Tweet{}, fmt.Errorf("decode tweet response: %w", err)
	}
	if out.Data.ID == "" {
		return Tweet{}, fmt.Errorf("twitter response did not contain a tweet id")
	}
	return Tweet{ID: out.Data.ID, Text: out.Data.Text}, nil
}

// authorizationHeader builds an OAuth 1.0a Authorization header for a JSON
// request. X accepts OAuth 1.0a user context for POST /2/tweets.
func (c *Client) authorizationHeader(method, rawURL string) string {
	params := map[string]string{
		"oauth_consumer_key":     c.creds.ConsumerKey,
		"oauth_nonce":            c.nonce(),
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        strconv.FormatInt(c.now().Unix(), 10),
		"oauth_token":            c.creds.AccessToken,
		"oauth_version":          "1.0",
	}
	params["oauth_signature"] = c.sign(method, rawURL, params)

	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=\"%s\"", percentEncode(k), percentEncode(params[k])))
	}
	return "OAuth " + strings.Join(parts, ", ")
}

func (c *Client) sign(method, rawURL string, params map[string]string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}

	all := make(map[string]string, len(params))
	for k, v := range params {
		all[k] = v
	}
	for k, values := range u.Query() {
		if len(values) > 0 {
			all[k] = values[0]
		}
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []string
	for _, k := range keys {
		pairs = append(pairs, percentEncode(k)+"="+percentEncode(all[k]))
	}
	signatureBase := strings.ToUpper(method) + "&" + percentEncode(baseStringURL(u)) + "&" + percentEncode(strings.Join(pairs, "&"))
	signingKey := percentEncode(c.creds.ConsumerSecret) + "&" + percentEncode(c.creds.AccessTokenSecret)
	mac := hmac.New(sha1.New, []byte(signingKey))
	_, _ = mac.Write([]byte(signatureBase))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func baseStringURL(u *url.URL) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.EscapedPath()
}

func percentEncode(v string) string {
	encoded := url.QueryEscape(v)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	encoded = strings.ReplaceAll(encoded, "%7E", "~")
	return encoded
}

func randomNonce() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

// IsWeekday reports whether t is Monday-Friday. The scheduler only shares
// jobs on weekdays, matching the existing cron schedule.
func IsWeekday(t time.Time) bool {
	switch t.Weekday() {
	case time.Saturday, time.Sunday:
		return false
	default:
		return true
	}
}
