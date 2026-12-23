package linkedin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveAuthorURN(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name:  "person URN",
			input: "urn:li:person:8675309",
			want:  "urn:li:person:8675309",
		},
		{
			name:  "organization URN",
			input: "urn:li:organization:12345678",
			want:  "urn:li:organization:12345678",
		},
		{
			name:  "numeric org ID",
			input: "12345678",
			want:  "urn:li:organization:12345678",
		},
		{
			name:  "company page URL with trailing slash",
			input: "https://www.linkedin.com/company/12345678/",
			want:  "urn:li:organization:12345678",
		},
		{
			name:  "company page URL with query string",
			input: "https://www.linkedin.com/company/987654?trk=public_profile",
			want:  "urn:li:organization:987654",
		},
		{
			name:    "empty string",
			input:   "   ",
			wantErr: true,
		},
		{
			name:    "vanity company URL without numeric ID",
			input:   "https://www.linkedin.com/company/golang-cafe/",
			wantErr: true,
		},
		{
			name:    "malformed URN",
			input:   "urn:li:person:",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveAuthorURN(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveAuthorURN(%q) = %q, want error", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveAuthorURN(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("ResolveAuthorURN(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestShareArticleSuccess(t *testing.T) {
	var gotAuth, gotProtocol, gotContentType, gotPath string
	var gotPayload map[string]interface{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotProtocol = r.Header.Get("X-Restli-Protocol-Version")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("X-RestLi-Id", "urn:li:share:999999")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"urn:li:share:999999"}`))
	}))
	defer srv.Close()

	client, err := NewClient("secret-token", "https://www.linkedin.com/company/123456/")
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client.BaseURL = srv.URL

	postID, err := client.ShareArticle(
		context.Background(),
		"Senior Go Engineer with Acme - Remote | $150k-$180k",
		"Senior Go Engineer at Acme",
		"Remote | $150k-$180k",
		"https://golang.cafe/job/senior-go-engineer-acme",
	)
	if err != nil {
		t.Fatalf("ShareArticle() unexpected error: %v", err)
	}
	if postID != "urn:li:share:999999" {
		t.Fatalf("postID = %q, want %q", postID, "urn:li:share:999999")
	}
	if gotPath != "/v2/ugcPosts" {
		t.Fatalf("path = %q, want /v2/ugcPosts", gotPath)
	}
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("Authorization = %q, want Bearer secret-token", gotAuth)
	}
	if gotProtocol != "2.0.0" {
		t.Fatalf("X-Restli-Protocol-Version = %q, want 2.0.0", gotProtocol)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotPayload["author"] != "urn:li:organization:123456" {
		t.Fatalf("author = %v, want urn:li:organization:123456", gotPayload["author"])
	}
	if gotPayload["lifecycleState"] != "PUBLISHED" {
		t.Fatalf("lifecycleState = %v, want PUBLISHED", gotPayload["lifecycleState"])
	}
	vis := gotPayload["visibility"].(map[string]interface{})
	if vis["com.linkedin.ugc.MemberNetworkVisibility"] != "PUBLIC" {
		t.Fatalf("visibility = %v, want PUBLIC", vis)
	}
	sc := gotPayload["specificContent"].(map[string]interface{})["com.linkedin.ugc.ShareContent"].(map[string]interface{})
	if sc["shareMediaCategory"] != "ARTICLE" {
		t.Fatalf("shareMediaCategory = %v, want ARTICLE", sc["shareMediaCategory"])
	}
	media := sc["media"].([]interface{})[0].(map[string]interface{})
	if media["originalUrl"] != "https://golang.cafe/job/senior-go-engineer-acme" {
		t.Fatalf("originalUrl = %v", media["originalUrl"])
	}
}

func TestShareArticleAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"serviceErrorCode":65600,"message":"Invalid access token"}`))
	}))
	defer srv.Close()

	client, err := NewClient("bad-token", "urn:li:person:abc123")
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client.BaseURL = srv.URL

	_, err = client.ShareArticle(context.Background(), "hello", "title", "desc", "https://golang.cafe/job/1")
	if err == nil {
		t.Fatal("expected error for 401 response, got nil")
	}
	if !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid access token") {
		t.Fatalf("unexpected error message: %v", err)
	}
}
