package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

func testTwitterConfig() config.Config {
	return config.Config{
		TwitterClientKey:         "consumer-key",
		TwitterClientSecret:      "consumer-secret",
		TwitterAccessToken:       "access-token",
		TwitterAccessTokenSecret: "access-token-secret",
		SiteJobCategory:          "Golang",
		URLProtocol:              "https://",
		SiteHost:                 "golang.cafe",
	}
}

func TestOAuthPercentEncode(t *testing.T) {
	cases := map[string]string{
		"abcXYZ019-._~": "abcXYZ019-._~",
		" ":             "%20",
		"+":             "%2B",
		"Hello Ladies + Gentlemen, a signed OAuth request!": "Hello%20Ladies%20%2B%20Gentlemen%2C%20a%20signed%20OAuth%20request%21",
		"é": "%C3%A9",
	}
	for in, want := range cases {
		if got := oauthPercentEncode(in); got != want {
			t.Errorf("oauthPercentEncode(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestOAuthSignatureDocumentedExample checks the signature implementation
// against the worked example published in the twitter developer docs
// ("Creating a signature"), which signs a POST with both query and
// form-encoded body parameters. The expected value is the HMAC-SHA1 of the
// signature base string and signing key published in that walkthrough (the
// docs' separate "authorizing a request" page shows a different signature
// for this example; the value below is the one the documented base string
// and signing key actually produce, as specified by RFC 5849).
func TestOAuthSignatureDocumentedExample(t *testing.T) {
	params, baseURL, err := oauthParams(
		"https://api.twitter.com/1.1/statuses/update.json?include_entities=true",
		map[string]string{"status": "Hello Ladies + Gentlemen, a signed OAuth request!"},
		"xvz1evFS4wEEPTGEFPHBog",
		"370773112-GmHxMAgYyLbNEtIKZeRNFsMKPR9EyMZeS9weJAEb",
		"kYjzVBB8Y0ZFabxSWbWovY3uYSQ2pTgmZeNu2VS4cg",
		time.Unix(1318622958, 0),
	)
	if err != nil {
		t.Fatalf("oauthParams: %v", err)
	}
	got := oauthSignature(http.MethodPost, baseURL, params,
		"kAcSOqF21Fu85e7zjz7ZN2U4ZRhfV3WpwPAoE3Z7kBw",
		"LswwdoUaIvS8ltyTt5jkRh4J50vUPVVHtR2YPi5kE")
	want := "hCtSmYh+iHYCEqBWrE7C7hYmtUk="
	if got != want {
		t.Errorf("oauthSignature = %q, want %q", got, want)
	}
}

func TestFormatTweetText(t *testing.T) {
	cfg := testTwitterConfig()
	j := &job.JobPost{
		JobTitle:    "Senior Go Developer",
		Company:     "Acme",
		Location:    "Remote",
		SalaryRange: "$100k - $150k",
		Slug:        "senior-go-developer-at-acme",
	}
	want := "Senior Go Developer with Acme - Remote | $100k - $150k\n\n#Golang #Golangjobs\n\nhttps://golang.cafe/job/senior-go-developer-at-acme"
	if got := formatTweetText(j, cfg); got != want {
		t.Errorf("formatTweetText = %q, want %q", got, want)
	}
}

func TestFormatTweetTextTruncatesLongTitles(t *testing.T) {
	cfg := testTwitterConfig()
	j := &job.JobPost{
		JobTitle:    strings.Repeat("Very Long Job Title ", 30),
		Company:     "Acme",
		Location:    "Remote",
		SalaryRange: "$100k",
		Slug:        "very-long-job-title-at-acme",
	}
	got := formatTweetText(j, cfg)
	if n := utf8.RuneCountInString(got); n > maxTweetLength {
		t.Errorf("truncated tweet has %d runes, want <= %d", n, maxTweetLength)
	}
	if !strings.HasSuffix(got, "https://golang.cafe/job/very-long-job-title-at-acme") {
		t.Errorf("truncated tweet must keep the job URL at the end, got %q", got)
	}
	if !strings.Contains(got, "…") {
		t.Errorf("truncated tweet must contain an ellipsis, got %q", got)
	}
}

func TestIsWeekday(t *testing.T) {
	// 2026-12-07 is a Monday, 2026-12-12 a Saturday, 2026-12-13 a Sunday.
	cases := []struct {
		day  int
		want bool
	}{
		{7, true}, {8, true}, {9, true}, {10, true}, {11, true},
		{12, false}, {13, false},
	}
	for _, c := range cases {
		at := time.Date(2026, 12, c.day, 12, 0, 0, 0, time.UTC)
		if got := isWeekday(at); got != c.want {
			t.Errorf("isWeekday(2026-12-%02d %s) = %v, want %v", c.day, at.Weekday(), got, c.want)
		}
	}
	// Sunday 23:30 in a UTC-5 zone is already Monday in UTC: the check
	// must use UTC, not the local zone.
	est := time.FixedZone("EST", -5*3600)
	sundayNightEST := time.Date(2026, 12, 13, 23, 30, 0, 0, est)
	if !isWeekday(sundayNightEST) {
		t.Errorf("isWeekday(%s) = false, want true (already Monday in UTC)", sundayNightEST)
	}
}

func TestTwitterDailyLimit(t *testing.T) {
	cases := map[int]int{-1: 2, 0: 2, 1: 1, 2: 2, 3: 2, 10: 2}
	for configured, want := range cases {
		if got := twitterDailyLimit(configured); got != want {
			t.Errorf("twitterDailyLimit(%d) = %d, want %d", configured, got, want)
		}
	}
}

func TestTwitterSchedulerSkipReason(t *testing.T) {
	thursday := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	if reason := twitterSchedulerSkipReason(thursday, ""); reason != "" {
		t.Errorf("weekday with no previous share: got skip reason %q, want none", reason)
	}
	if reason := twitterSchedulerSkipReason(thursday, "2026-12-02"); reason != "" {
		t.Errorf("weekday after sharing yesterday: got skip reason %q, want none", reason)
	}
	if reason := twitterSchedulerSkipReason(thursday, "2026-12-03"); reason == "" {
		t.Error("weekday after sharing today: got no skip reason, want one")
	}
	saturday := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	if reason := twitterSchedulerSkipReason(saturday, ""); reason == "" {
		t.Error("saturday: got no skip reason, want one")
	}
	sunday := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	if reason := twitterSchedulerSkipReason(sunday, ""); reason == "" {
		t.Error("sunday: got no skip reason, want one")
	}
}

// verifyOAuthSignature recomputes the signature of a received request the
// way the X API would, from the oauth_* parameters of its Authorization
// header, and compares it with the signature the client sent.
func verifyOAuthSignature(t *testing.T, r *http.Request, consumerSecret, tokenSecret string) {
	t.Helper()
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "OAuth ") {
		t.Fatalf("Authorization header = %q, want OAuth scheme", auth)
	}
	params := map[string]string{}
	var sentSignature string
	for _, part := range strings.Split(strings.TrimPrefix(auth, "OAuth "), ", ") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			t.Fatalf("malformed oauth header part %q", part)
		}
		key, err := url.QueryUnescape(kv[0])
		if err != nil {
			t.Fatalf("unescape key: %v", err)
		}
		val, err := url.QueryUnescape(strings.Trim(kv[1], `"`))
		if err != nil {
			t.Fatalf("unescape value: %v", err)
		}
		if key == "oauth_signature" {
			sentSignature = val
			continue
		}
		params[key] = val
	}
	if sentSignature == "" {
		t.Fatal("no oauth_signature in Authorization header")
	}
	for _, required := range []string{"oauth_consumer_key", "oauth_nonce", "oauth_signature_method", "oauth_timestamp", "oauth_token", "oauth_version"} {
		if params[required] == "" {
			t.Errorf("missing %s in Authorization header", required)
		}
	}
	if _, err := strconv.ParseInt(params["oauth_timestamp"], 10, 64); err != nil {
		t.Errorf("oauth_timestamp %q is not a unix timestamp", params["oauth_timestamp"])
	}
	baseURL := "http://" + r.Host + r.URL.Path
	want := oauthSignature(r.Method, baseURL, params, consumerSecret, tokenSecret)
	if sentSignature != want {
		t.Errorf("oauth_signature = %q, recomputed %q", sentSignature, want)
	}
}

func TestPostTweetSignsAndPostsJSON(t *testing.T) {
	cfg := testTwitterConfig()
	var gotBody []byte
	var gotContentType string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/2/tweets" {
			t.Errorf("path = %s, want /2/tweets", r.URL.Path)
		}
		gotContentType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		verifyOAuthSignature(t, r, cfg.TwitterClientSecret, cfg.TwitterAccessTokenSecret)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"123","text":"hello"}}`))
	}))
	defer stub.Close()

	client := newTwitterClient(cfg)
	client.apiURL = stub.URL + "/2/tweets"
	client.httpClient = stub.Client()
	client.nonce = func() string { return "fixednonce" }
	client.now = func() time.Time { return time.Unix(1700000000, 0) }

	if err := client.postTweet("hello world"); err != nil {
		t.Fatalf("postTweet: %v", err)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	var payload createTweetRequest
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("request body is not JSON: %v", err)
	}
	if payload.Text != "hello world" {
		t.Errorf("tweet text = %q, want %q", payload.Text, "hello world")
	}
}

func TestPostTweetReturnsErrorOnNon2xx(t *testing.T) {
	cfg := testTwitterConfig()
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":"Forbidden"}`))
	}))
	defer stub.Close()

	client := newTwitterClient(cfg)
	client.apiURL = stub.URL + "/2/tweets"
	client.httpClient = stub.Client()
	err := client.postTweet("hello")
	if err == nil {
		t.Fatal("postTweet succeeded against a 403 stub, want error")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("error = %q, want it to mention status 403", err)
	}
}

func TestPostTweetRequiresCredentials(t *testing.T) {
	client := newTwitterClient(config.Config{})
	if err := client.postTweet("hello"); err == nil {
		t.Fatal("postTweet succeeded without credentials, want error")
	}
}
