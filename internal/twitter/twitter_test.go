package twitter

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

func testCreds() Credentials {
	return Credentials{
		ConsumerKey:       "test-consumer-key",
		ConsumerSecret:    "test-consumer-secret",
		AccessToken:       "test-access-token",
		AccessTokenSecret: "test-access-secret",
	}
}

func TestCreateTweetSuccessAndOAuth1Signature(t *testing.T) {
	fixedTime := time.Unix(1700000000, 0).UTC()
	fixedNonce := "fixednonce123456"

	var gotMethod, gotContentType, gotAuth string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentType = r.Header.Get("Content-Type")
		gotAuth = r.Header.Get("Authorization")
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"1899999999999999999","text":"hello world"}}`))
	}))
	defer srv.Close()

	client := NewClient(testCreds(), srv.Client())
	client.Endpoint = srv.URL + "/2/tweets"
	client.now = func() time.Time { return fixedTime }
	client.nonce = func() (string, error) { return fixedNonce, nil }

	res, err := client.CreateTweet(context.Background(), "hello world")
	if err != nil {
		t.Fatalf("CreateTweet returned unexpected error: %v", err)
	}
	if res.ID != "1899999999999999999" || res.Text != "hello world" {
		t.Fatalf("unexpected response: %+v", res)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("expected POST, got %s", gotMethod)
	}
	if gotContentType != "application/json" {
		t.Fatalf("expected application/json, got %q", gotContentType)
	}

	var reqPayload map[string]string
	if err := json.Unmarshal(gotBody, &reqPayload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if reqPayload["text"] != "hello world" {
		t.Fatalf("expected text 'hello world', got %q", reqPayload["text"])
	}

	// Independently verify RFC 5849 HMAC-SHA1 signature.
	paramStr := "oauth_consumer_key=test-consumer-key&oauth_nonce=fixednonce123456&oauth_signature_method=HMAC-SHA1&oauth_timestamp=1700000000&oauth_token=test-access-token&oauth_version=1.0"
	baseStr := "POST&" + percentEncode(client.Endpoint) + "&" + percentEncode(paramStr)
	mac := hmac.New(sha1.New, []byte("test-consumer-secret&test-access-secret"))
	_, _ = mac.Write([]byte(baseStr))
	expectedSig := percentEncode(base64.StdEncoding.EncodeToString(mac.Sum(nil)))

	if !strings.HasPrefix(gotAuth, "OAuth ") {
		t.Fatalf("expected OAuth header prefix, got %q", gotAuth)
	}
	wantSigPart := `oauth_signature="` + expectedSig + `"`
	if !strings.Contains(gotAuth, wantSigPart) {
		t.Fatalf("expected auth header to contain %s, got %s", wantSigPart, gotAuth)
	}
}

func TestCreateTweetAPIErrors(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		body       string
		wantSubstr string
	}{
		{
			name:       "structured json error",
			statusCode: http.StatusTooManyRequests,
			body:       `{"title":"Too Many Requests","detail":"Rate limit exceeded"}`,
			wantSubstr: "429 (Too Many Requests: Rate limit exceeded)",
		},
		{
			name:       "plain text error",
			statusCode: http.StatusInternalServerError,
			body:       "upstream unavailable",
			wantSubstr: "500: upstream unavailable",
		},
		{
			name:       "missing tweet id",
			statusCode: http.StatusCreated,
			body:       `{"data":{}}`,
			wantSubstr: "missing tweet id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			client := NewClient(testCreds(), srv.Client())
			client.Endpoint = srv.URL

			_, err := client.CreateTweet(context.Background(), "test tweet")
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantSubstr, err.Error())
			}
		})
	}
}

func TestCreateTweetValidation(t *testing.T) {
	c := NewClient(testCreds(), nil)
	if _, err := c.CreateTweet(context.Background(), "   "); err == nil {
		t.Fatalf("expected error for empty tweet text")
	}

	cEmpty := NewClient(Credentials{}, nil)
	if _, err := cEmpty.CreateTweet(context.Background(), "valid"); err == nil {
		t.Fatalf("expected error for missing credentials")
	}
}

func TestFormatJobTweet(t *testing.T) {
	cfg := config.Config{
		SiteJobCategory: "golang",
		URLProtocol:     "https://",
		SiteHost:        "golang.cafe",
	}

	t.Run("standard job with salary", func(t *testing.T) {
		j := &job.JobPost{
			ID:          42,
			JobTitle:    "Senior Go Engineer",
			Company:     "Acme Corp",
			Location:    "Remote",
			SalaryRange: "$140k - $180k",
			Slug:        "senior-go-engineer-acme-corp",
		}
		got := FormatJobTweet(j, cfg)
		want := "Senior Go Engineer with Acme Corp - Remote | $140k - $180k\n\n#golang #golangjobs\n\nhttps://golang.cafe/job/senior-go-engineer-acme-corp"
		if got != want {
			t.Fatalf("FormatJobTweet mismatch:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("job without salary", func(t *testing.T) {
		j := &job.JobPost{
			JobTitle: "Backend Engineer",
			Company:  "Beta LLC",
			Location: "Berlin",
			Slug:     "backend-engineer-beta",
		}
		got := FormatJobTweet(j, cfg)
		if strings.Contains(got, " | ") {
			t.Fatalf("did not expect salary separator when SalaryRange is empty: %q", got)
		}
		if !strings.HasSuffix(got, "https://golang.cafe/job/backend-engineer-beta") {
			t.Fatalf("expected job URL suffix, got %q", got)
		}
	})

	t.Run("long header truncated to fit 280 weighted chars", func(t *testing.T) {
		j := &job.JobPost{
			JobTitle:    strings.Repeat("Very Long Senior Principal Distributed Systems Go Engineer ", 6),
			Company:     "MegaCorp International Holdings",
			Location:    "Remote Worldwide",
			SalaryRange: "$200k - $250k",
			Slug:        "very-long-slug-example-1234567890",
		}
		got := FormatJobTweet(j, cfg)
		jobURL := "https://golang.cafe/job/very-long-slug-example-1234567890"
		if !strings.HasSuffix(got, jobURL) {
			t.Fatalf("expected full URL preserved, got %q", got)
		}
		weightedLen := utf8.RuneCountInString(got) - utf8.RuneCountInString(jobURL) + tcoURLLength
		if weightedLen > MaxTweetLength {
			t.Fatalf("weighted tweet length %d exceeds %d: %q", weightedLen, MaxTweetLength, got)
		}
	})
}
