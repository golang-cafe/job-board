package twitter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testText = "Senior Go Engineer at Example | Remote | GBP 90k\n\n#golang #golangjobs\n\nhttps://example.test/job/senior-go"

func testCredentials() Credentials {
	return Credentials{
		ConsumerKey:       "consumer-key",
		ConsumerSecret:    "consumer-secret",
		AccessToken:       "access-token",
		AccessTokenSecret: "access-secret",
	}
}

func TestPostTweet(t *testing.T) {
	var gotMethod, gotPath, gotContentType, gotAuth, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"id":"12345","text":"ok"}}`))
	}))
	defer server.Close()

	c := NewClientWithBaseURL(server.Client(), server.URL, testCredentials())
	c.now = func() time.Time { return time.Unix(1700000000, 0) }
	c.nonce = func() string { return "test-nonce" }

	tweet, err := c.Post(context.Background(), testText)
	if err != nil {
		t.Fatalf("Post() error = %v", err)
	}
	if tweet.ID != "12345" {
		t.Fatalf("tweet ID = %q, want 12345", tweet.ID)
	}
	t.Logf("POST %s", gotPath)
	t.Logf("body: %s", gotBody)
	t.Logf("created tweet id: %s", tweet.ID)
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/2/tweets" {
		t.Errorf("path = %q, want /2/tweets", gotPath)
	}
	if gotContentType != "application/json" {
		t.Errorf("content type = %q, want application/json", gotContentType)
	}
	if !strings.HasPrefix(gotAuth, "OAuth ") {
		t.Fatalf("authorization header = %q, want OAuth prefix", gotAuth)
	}
	for _, field := range []string{"oauth_consumer_key", "oauth_nonce", "oauth_signature", "oauth_timestamp", "oauth_token", "oauth_version"} {
		if !strings.Contains(gotAuth, field+"=") {
			t.Errorf("authorization header missing %s: %s", field, gotAuth)
		}
	}
	if gotBody != `{"text":"`+strings.ReplaceAll(testText, "\n", `\n`)+`"}` {
		t.Errorf("body = %q", gotBody)
	}
}

func TestAuthorizationHeaderSignature(t *testing.T) {
	c := NewClientWithBaseURL(nil, APIBaseURL, testCredentials())
	c.now = func() time.Time { return time.Unix(1700000000, 0) }
	c.nonce = func() string { return "test-nonce" }
	got := c.authorizationHeader(http.MethodPost, APIBaseURL+"/2/tweets")
	want := `OAuth oauth_consumer_key="consumer-key", oauth_nonce="test-nonce", oauth_signature="Z1V0VqE%2FnZjMgEZkJPGMFP%2FaANg%3D", oauth_signature_method="HMAC-SHA1", oauth_timestamp="1700000000", oauth_token="access-token", oauth_version="1.0"`
	if got != want {
		t.Fatalf("authorization header = %q, want %q", got, want)
	}
}

func TestPostTweetRejectsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":"not authorized"}`))
	}))
	defer server.Close()

	c := NewClientWithBaseURL(server.Client(), server.URL, testCredentials())
	_, err := c.Post(context.Background(), "hello")
	if err == nil {
		t.Fatal("Post() error = nil, want API error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", apiErr.StatusCode)
	}
	if !strings.Contains(apiErr.Body, "not authorized") {
		t.Errorf("body = %q", apiErr.Body)
	}
}

func TestPostTweetValidation(t *testing.T) {
	c := NewClientWithBaseURL(http.DefaultClient, "https://api.twitter.com", testCredentials())
	tests := []struct {
		name string
		text string
	}{
		{name: "empty", text: "   "},
		{name: "too long", text: strings.Repeat("x", MaxTweetRunes+1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.Post(context.Background(), tc.text)
			if err == nil {
				t.Fatal("Post() error = nil, want validation error")
			}
			var validationErr *ValidationError
			if !errors.As(err, &validationErr) {
				t.Fatalf("error type = %T, want *ValidationError", err)
			}
		})
	}
}

func TestPostTweetRequiresCredentials(t *testing.T) {
	c := NewClientWithBaseURL(http.DefaultClient, "https://api.twitter.com", Credentials{})
	_, err := c.Post(context.Background(), "hello")
	if err == nil {
		t.Fatal("Post() error = nil, want credential validation error")
	}
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error type = %T, want *ValidationError", err)
	}
}

func TestIsWeekday(t *testing.T) {
	if !IsWeekday(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) {
		t.Error("Monday should be a weekday")
	}
	if IsWeekday(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)) {
		t.Error("Saturday should not be a weekday")
	}
	if IsWeekday(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)) {
		t.Error("Sunday should not be a weekday")
	}
}
