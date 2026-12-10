package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

// TestOAuth10aSignatureBaseStringRFC5849Example reproduces the worked
// example of RFC 5849 section 3.4.1.1: a POST request whose query and
// form-encoded body both contribute parameters (including a duplicate
// parameter name and an escaped key).
func TestOAuth10aSignatureBaseStringRFC5849Example(t *testing.T) {
	params := url.Values{}
	params.Set("oauth_consumer_key", "9djdj82h48djs9d2")
	params.Set("oauth_token", "kkk9d7dh3k39sjv7")
	params.Set("oauth_signature_method", "HMAC-SHA1")
	params.Set("oauth_timestamp", "137131201")
	params.Set("oauth_nonce", "7d8f3e4a")

	got := oauth10aSignatureBaseString("POST", "http://example.com/request?b5=%3D%253D&a3=a&c%40=&a2=r%20b", params, "c2&a3=2+q")
	want := "POST&http%3A%2F%2Fexample.com%2Frequest&a2%3Dr%2520b%26a3%3D2%2520q%26a3%3Da%26b5%3D%253D%25253D%26c%2540%3D%26c2%3D%26oauth_consumer_key%3D9djdj82h48djs9d2%26oauth_nonce%3D7d8f3e4a%26oauth_signature_method%3DHMAC-SHA1%26oauth_timestamp%3D137131201%26oauth_token%3Dkkk9d7dh3k39sjv7"
	if got != want {
		t.Fatalf("base string mismatch\ngot:  %s\nwant: %s", got, want)
	}
}

func TestOAuth10aEscape(t *testing.T) {
	cases := map[string]string{
		"abc":         "abc",
		"a b":         "a%20b",
		"a*b":         "a%2Ab",
		"a~b":         "a~b",
		"a+b":         "a%2Bb",
		"http://x.y/": "http%3A%2F%2Fx.y%2F",
	}
	for in, want := range cases {
		if got := oauth10aEscape(in); got != want {
			t.Errorf("oauth10aEscape(%q) = %q, want %q", in, got, want)
		}
	}
}

var oauthParamRe = regexp.MustCompile("(\\w+)=\"([^\"]*)\"")

func parseOAuthHeader(h string) (url.Values, error) {
	if !strings.HasPrefix(h, "OAuth ") {
		return nil, fmt.Errorf("missing OAuth prefix: %s", h)
	}
	m := oauthParamRe.FindAllStringSubmatch(h, -1)
	if len(m) == 0 {
		return nil, fmt.Errorf("no parameters in %s", h)
	}
	v := url.Values{}
	for _, p := range m {
		v.Set(p[1], p[2])
	}
	return v, nil
}

func TestTwitterV2PostTweetOAuth10a(t *testing.T) {
	var gotAuth, gotBody, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":{"id":"1234567890"}}`)
	}))
	defer srv.Close()

	client := newTwitterV2Client(config.Config{
		TwitterClientKey:         "ck",
		TwitterClientSecret:      "cs",
		TwitterAccessToken:       "tk",
		TwitterAccessTokenSecret: "ts",
		TwitterAPIURL:            srv.URL,
	}, srv.Client())
	client.now = func() time.Time { return time.Unix(137131201, 0).UTC() }

	id, err := client.postTweet(context.Background(), "Hello world")
	if err != nil {
		t.Fatalf("postTweet: %v", err)
	}
	if id != "1234567890" {
		t.Fatalf("tweet id = %q, want 1234567890", id)
	}
	if gotPath != "/2/tweets" {
		t.Fatalf("path = %q, want /2/tweets", gotPath)
	}
	if gotBody != "text=Hello+world" {
		t.Fatalf("body = %q, want text=Hello+world", gotBody)
	}

	params, err := parseOAuthHeader(gotAuth)
	if err != nil {
		t.Fatalf("Authorization header: %v (%s)", err, gotAuth)
	}
	for k, want := range map[string]string{
		"oauth_consumer_key":     "ck",
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        "137131201",
		"oauth_token":            "tk",
		"oauth_version":          "1.0",
	} {
		if params.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, params.Get(k), want)
		}
	}
	if nonce := params.Get("oauth_nonce"); nonce == "" || len(nonce) != 32 {
		t.Errorf("oauth_nonce = %q, want 32-char hex", nonce)
	}

	// Recompute the expected signature from the parsed header and verify the
	// full pipeline (parameter collection, base string, signing key, HMAC).
	check := url.Values{}
	for _, k := range []string{"oauth_consumer_key", "oauth_nonce", "oauth_signature_method", "oauth_timestamp", "oauth_token", "oauth_version"} {
		check.Set(k, params.Get(k))
	}
	base := oauth10aSignatureBaseString("POST", srv.URL+"/2/tweets", check, gotBody)
	wantSig := oauth10aHMACSHA1(base, "cs&ts")
	// Header parameter values are percent-encoded (RFC 5849 section 3.2.2).
	if params.Get("oauth_signature") != oauth10aEscape(wantSig) {
		t.Fatalf("oauth_signature = %q, want %q (base string: %s)", params.Get("oauth_signature"), oauth10aEscape(wantSig), base)
	}
	if !strings.HasSuffix(gotAuth, ", oauth_signature=\""+oauth10aEscape(wantSig)+"\"") {
		t.Fatalf("oauth_signature must be the last header parameter: %s", gotAuth)
	}
}

func TestTwitterV2PostTweetBearer(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":{"id":"1"}}`)
	}))
	defer srv.Close()

	client := newTwitterV2Client(config.Config{
		TwitterBearerToken: "bearer123",
		TwitterAPIURL:      srv.URL,
	}, srv.Client())
	id, err := client.postTweet(context.Background(), "hi")
	if err != nil {
		t.Fatalf("postTweet: %v", err)
	}
	if id != "1" {
		t.Fatalf("tweet id = %q, want 1", id)
	}
	if gotAuth != "Bearer bearer123" {
		t.Fatalf("Authorization = %q, want Bearer bearer123", gotAuth)
	}
}

func TestTwitterV2PostTweetErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"detail":"status text is over the limit"}`)
	}))
	defer srv.Close()

	client := newTwitterV2Client(config.Config{
		TwitterBearerToken: "bearer123",
		TwitterAPIURL:      srv.URL,
	}, srv.Client())
	_, err := client.postTweet(context.Background(), "x")
	if err == nil {
		t.Fatal("expected an error for HTTP 403")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "over the limit") {
		t.Fatalf("error should surface the status and response body: %v", err)
	}
}

func TestIsWeekday(t *testing.T) {
	// 2026-12-11 is a Friday, 2026-12-12 a Saturday, 2026-12-13 a Sunday,
	// 2026-12-14 a Monday.
	fri, _ := time.Parse("2006-01-02", "2026-12-11")
	if !isWeekday(fri) {
		t.Fatal("2026-12-11 (Friday) must be a weekday")
	}
	sat, _ := time.Parse("2006-01-02", "2026-12-12")
	if isWeekday(sat) {
		t.Fatal("2026-12-12 (Saturday) must not be a weekday")
	}
	sun, _ := time.Parse("2006-01-02", "2026-12-13")
	if isWeekday(sun) {
		t.Fatal("2026-12-13 (Sunday) must not be a weekday")
	}
	mon, _ := time.Parse("2006-01-02", "2026-12-14")
	if !isWeekday(mon) {
		t.Fatal("2026-12-14 (Monday) must be a weekday")
	}
}

func TestBuildTwitterV2TweetText(t *testing.T) {
	cfg := config.Config{
		SiteJobCategory: "golang",
		URLProtocol:     "https://",
		SiteHost:        "golangcafe.com",
	}
	short := &job.JobPost{ID: 2, JobTitle: "Dev", Company: "Acme", Location: "Remote", SalaryRange: "100k", Slug: "dev"}
	want := "Dev with Acme - Remote | 100k\n\n#golang #golangjobs\n\nhttps://golangcafe.com/job/dev"
	if got := buildTwitterV2TweetText(short, cfg); got != want {
		t.Fatalf("format mismatch\n got: %q\nwant: %q", got, want)
	}

	long := &job.JobPost{ID: 1, JobTitle: strings.Repeat("x", 300), Company: "Acme", Location: "Remote", SalaryRange: "100k", Slug: "acme-1"}
	text := buildTwitterV2TweetText(long, cfg)
	if n := len([]rune(text)); n != 280 {
		t.Fatalf("truncated text must be 280 code points, got %d", n)
	}
	if !strings.HasSuffix(text, "\u2026") {
		t.Fatal("truncated text must end with an ellipsis")
	}
}
