package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
)

func linkedinTestConfig() config.Config {
	return config.Config{
		LinkedinAccessToken: "test-linkedin-token",
		LinkedinAPIURL:      "https://api.linkedin.com/v2/ugcPosts",
		SiteJobCategory:     "golang",
		URLProtocol:         "https://",
		SiteHost:            "golang.cafe",
	}
}

func linkedinTestJob() *job.JobPost {
	return &job.JobPost{
		ID:          42,
		JobTitle:    "Senior Go Developer",
		Company:     "Acme",
		Location:    "Remote",
		SalaryRange: "$100k - $150k",
		Slug:        "senior-go-developer-acme",
	}
}

const linkedinTestJobText = "Senior Go Developer with Acme - Remote | $100k - $150k\n\n#golang #golangjobs\n\nhttps://golang.cafe/job/senior-go-developer-acme"

const (
	linkedinTestOrgURN     = "urn:li:organization:12345"
	linkedinTestAuthHeader = "Bearer test-linkedin-token"
)

func TestFormatLinkedinPostText(t *testing.T) {
	if got := formatLinkedinPostText(linkedinTestJob(), linkedinTestConfig()); got != linkedinTestJobText {
		t.Fatalf("formatLinkedinPostText() = %q, want %q", got, linkedinTestJobText)
	}
}

func TestBuildLinkedinUGCPost(t *testing.T) {
	post := buildLinkedinUGCPost(linkedinTestOrgURN, linkedinTestJob(), linkedinTestConfig())
	if post.Author != linkedinTestOrgURN {
		t.Errorf("author = %q, want urn:li:organization:12345", post.Author)
	}
	if post.LifecycleState != linkedinLifecycleState {
		t.Errorf("lifecycleState = %q, want PUBLISHED", post.LifecycleState)
	}
	share := post.SpecificContent.ShareContent
	if share.ShareCommentary.Text != linkedinTestJobText {
		t.Errorf("shareCommentary.text = %q, want %q", share.ShareCommentary.Text, linkedinTestJobText)
	}
	if share.ShareMediaCategory != "ARTICLE" {
		t.Errorf("shareMediaCategory = %q, want ARTICLE", share.ShareMediaCategory)
	}
	if len(share.Media) != 1 {
		t.Fatalf("expected exactly 1 media entry, got %d", len(share.Media))
	}
	media := share.Media[0]
	if media.Status != "READY" {
		t.Errorf("media.status = %q, want READY", media.Status)
	}
	if media.OriginalURL != "https://golang.cafe/job/senior-go-developer-acme" {
		t.Errorf("media.originalUrl = %q, want the job url", media.OriginalURL)
	}
	if media.Title.Text != "Senior Go Developer at Acme" {
		t.Errorf("media.title = %q, want %q", media.Title.Text, "Senior Go Developer at Acme")
	}
	if media.Description.Text != "Acme - Remote | $100k - $150k" {
		t.Errorf("media.description = %q, want %q", media.Description.Text, "Acme - Remote | $100k - $150k")
	}
	if post.Visibility.MemberNetworkVisibility != "PUBLIC" {
		t.Errorf("visibility = %q, want PUBLIC", post.Visibility.MemberNetworkVisibility)
	}
}

// TestNewShareRequest checks the constructed HTTP request (endpoint, method,
// headers and JSON payload shape) against a table of jobs and authors.
func TestNewShareRequest(t *testing.T) {
	cfg := linkedinTestConfig()
	cases := []struct {
		name      string
		authorURN string
		job       *job.JobPost
		wantText  string
		wantURL   string
	}{
		{
			name:      "organization author",
			authorURN: linkedinTestOrgURN,
			job:       linkedinTestJob(),
			wantText:  linkedinTestJobText,
			wantURL:   "https://golang.cafe/job/senior-go-developer-acme",
		},
		{
			name:      "person author",
			authorURN: "urn:li:person:abc123",
			job: &job.JobPost{
				JobTitle:    "Go Engineer",
				Company:     "Beta",
				Location:    "Berlin",
				SalaryRange: "€80k",
				Slug:        "go-engineer-beta",
			},
			wantText: "Go Engineer with Beta - Berlin | €80k\n\n#golang #golangjobs\n\nhttps://golang.cafe/job/go-engineer-beta",
			wantURL:  "https://golang.cafe/job/go-engineer-beta",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newLinkedinClient(cfg)
			req, err := client.newShareRequest(tc.authorURN, tc.job, cfg)
			if err != nil {
				t.Fatalf("newShareRequest returned error: %v", err)
			}
			if req.Method != http.MethodPost {
				t.Errorf("method = %q, want POST", req.Method)
			}
			if req.URL.String() != "https://api.linkedin.com/v2/ugcPosts" {
				t.Errorf("url = %q, want the UGC posts endpoint", req.URL.String())
			}
			if got := req.Header.Get("Authorization"); got != linkedinTestAuthHeader {
				t.Errorf("Authorization header = %q, want Bearer test-linkedin-token", got)
			}
			if got := req.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type header = %q, want application/json", got)
			}
			if got := req.Header.Get(linkedinRestliHeader); got != linkedinRestliVersion {
				t.Errorf("%s header = %q, want %s", linkedinRestliHeader, got, linkedinRestliVersion)
			}
			assertLinkedinSharePayload(t, req, tc.authorURN, tc.wantText, tc.wantURL)
		})
	}
}

// assertLinkedinSharePayload decodes the JSON body of a share request and
// checks its author, lifecycle state, commentary text and media link.
func assertLinkedinSharePayload(t *testing.T, req *http.Request, authorURN, wantText, wantURL string) {
	t.Helper()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("unable to read request body: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("request body is not valid JSON: %v", err)
	}
	if payload["author"] != authorURN {
		t.Errorf("payload author = %v, want %v", payload["author"], authorURN)
	}
	if payload["lifecycleState"] != linkedinLifecycleState {
		t.Errorf("payload lifecycleState = %v, want PUBLISHED", payload["lifecycleState"])
	}
	specificContent, ok := payload["specificContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("payload specificContent missing or wrong type: %T", payload["specificContent"])
	}
	shareContent, ok := specificContent["com.linkedin.ugc.ShareContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("payload ShareContent missing or wrong type")
	}
	commentary, ok := shareContent["shareCommentary"].(map[string]interface{})
	if !ok {
		t.Fatalf("payload shareCommentary missing or wrong type")
	}
	if commentary["text"] != wantText {
		t.Errorf("shareCommentary.text = %v, want %v", commentary["text"], wantText)
	}
	media, ok := shareContent["media"].([]interface{})
	if !ok || len(media) != 1 {
		t.Fatalf("payload media = %v, want exactly 1 entry", shareContent["media"])
	}
	mediaEntry, ok := media[0].(map[string]interface{})
	if !ok {
		t.Fatalf("payload media entry has wrong type")
	}
	if mediaEntry["originalUrl"] != wantURL {
		t.Errorf("media.originalUrl = %v, want %v", mediaEntry["originalUrl"], wantURL)
	}
}

// TestShareJobAgainstStub runs shareJob against a fake LinkedIn endpoint and
// verifies the request it receives, plus the error behaviour.
func TestShareJobAgainstStub(t *testing.T) {
	var (
		hits    int32
		gotAuth string
		gotBody []byte
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "fail") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid token"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"urn:li:share:123"}`))
	}))
	defer stub.Close()

	cfg := linkedinTestConfig()
	cfg.LinkedinAPIURL = stub.URL + "/ugcPosts"
	client := newLinkedinClient(cfg)

	if err := client.shareJob(linkedinTestOrgURN, linkedinTestJob(), cfg); err != nil {
		t.Fatalf("shareJob returned error: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("stub received %d requests, want 1", hits)
	}
	if gotAuth != linkedinTestAuthHeader {
		t.Errorf("stub saw Authorization = %q, want Bearer test-linkedin-token", gotAuth)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("stub received invalid JSON body: %v", err)
	}
	if payload["author"] != linkedinTestOrgURN {
		t.Errorf("stub received author = %v, want urn:li:organization:12345", payload["author"])
	}

	cfg.LinkedinAPIURL = stub.URL + "/fail/ugcPosts"
	client = newLinkedinClient(cfg)
	err := client.shareJob(linkedinTestOrgURN, linkedinTestJob(), cfg)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("shareJob against failing stub = %v, want an error mentioning status 401", err)
	}

	hitsBefore := atomic.LoadInt32(&hits)
	emptyTokenClient := newLinkedinClient(config.Config{LinkedinAPIURL: stub.URL + "/ugcPosts"})
	if err := emptyTokenClient.shareJob(linkedinTestOrgURN, linkedinTestJob(), config.Config{}); err == nil {
		t.Fatalf("shareJob with no access token should fail")
	}
	if atomic.LoadInt32(&hits) != hitsBefore {
		t.Fatalf("shareJob with no access token must not call the API")
	}
}

func TestLinkedinAuthorURNFromPageURL(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"numeric company id", "https://www.linkedin.com/company/12345", linkedinTestOrgURN},
		{"numeric company id trailing slash", "https://www.linkedin.com/company/12345/", linkedinTestOrgURN},
		{"numeric company id extra path", "https://www.linkedin.com/company/12345/about/", linkedinTestOrgURN},
		{"vanity slug cannot be a URN id", "https://www.linkedin.com/company/golang-cafe", ""},
		{"person profile url", "https://www.linkedin.com/in/johndoe", ""},
		{"empty", "", ""},
		{"unrelated url", "https://golang.cafe", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := linkedinAuthorURNFromPageURL(tc.url); got != tc.want {
				t.Errorf("linkedinAuthorURNFromPageURL(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestResolveAuthorURN(t *testing.T) {
	var meHits int32
	meStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&meHits, 1)
		if r.URL.Path != "/me" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != linkedinTestAuthHeader {
			t.Errorf("/me saw Authorization = %q, want Bearer test-linkedin-token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"abc123"}`))
	}))
	defer meStub.Close()

	baseCfg := linkedinTestConfig()
	baseCfg.LinkedinAPIURL = meStub.URL + "/ugcPosts"

	t.Run("explicit URN wins and skips the API", func(t *testing.T) {
		cfg := baseCfg
		cfg.LinkedinAuthorURN = "urn:li:organization:999"
		urn, err := newLinkedinClient(cfg).resolveAuthorURN(cfg)
		if err != nil {
			t.Fatalf("resolveAuthorURN returned error: %v", err)
		}
		if urn != "urn:li:organization:999" {
			t.Errorf("urn = %q, want urn:li:organization:999", urn)
		}
	})

	t.Run("numeric page URL resolves without the API", func(t *testing.T) {
		cfg := baseCfg
		cfg.LinkedinPageURL = "https://www.linkedin.com/company/12345/"
		urn, err := newLinkedinClient(cfg).resolveAuthorURN(cfg)
		if err != nil {
			t.Fatalf("resolveAuthorURN returned error: %v", err)
		}
		if urn != linkedinTestOrgURN {
			t.Errorf("urn = %q, want urn:li:organization:12345", urn)
		}
	})

	if atomic.LoadInt32(&meHits) != 0 {
		t.Fatalf("/me endpoint was called %d times before the fallback case, want 0", meHits)
	}

	t.Run("falls back to the token owner via /v2/me", func(t *testing.T) {
		cfg := baseCfg
		cfg.LinkedinPageURL = "https://www.linkedin.com/company/golang-cafe"
		urn, err := newLinkedinClient(cfg).resolveAuthorURN(cfg)
		if err != nil {
			t.Fatalf("resolveAuthorURN returned error: %v", err)
		}
		if urn != "urn:li:person:abc123" {
			t.Errorf("urn = %q, want urn:li:person:abc123", urn)
		}
		if atomic.LoadInt32(&meHits) != 1 {
			t.Errorf("/me endpoint was called %d times, want 1", meHits)
		}
	})

	t.Run("nothing configured is an error", func(t *testing.T) {
		cfg := config.Config{LinkedinAPIURL: meStub.URL + "/ugcPosts"}
		if _, err := newLinkedinClient(cfg).resolveAuthorURN(cfg); err == nil {
			t.Fatalf("resolveAuthorURN with no URN, page URL or token should fail")
		}
	})
}
