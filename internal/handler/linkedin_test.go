package handler

import (
	"context"
	"encoding/json"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveLinkedInAuthorURNRawURNs(t *testing.T) {
	c := &linkedInClient{apiURL: "https://api.linkedin.com", accessToken: "token"}
	for _, in := range []string{
		"urn:li:organization:2890846884",
		"urn:li:person:stevejenkins",
	} {
		out, err := c.resolveAuthorURN(context.Background(), in)
		if err != nil {
			t.Fatalf("unexpected error for raw urn %q: %v", in, err)
		}
		if out != in {
			t.Errorf("raw urn %q should pass through, got %q", in, out)
		}
	}
}

func TestResolveLinkedInAuthorURNPersonProfile(t *testing.T) {
	c := &linkedInClient{apiURL: "https://api.linkedin.com", accessToken: "token"}
	out, err := c.resolveAuthorURN(context.Background(), "https://www.linkedin.com/in/stevejenkins/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "urn:li:person:stevejenkins" {
		t.Errorf("expected urn:li:person:stevejenkins, got %q", out)
	}
}

func TestResolveLinkedInAuthorURNCompanyPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/organizations/vanities/golang-cafe" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("projection"); got != "(id)" {
			t.Errorf("unexpected projection %q", got)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected authorization %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"2890846884"}`))
	}))
	defer srv.Close()

	c := &linkedInClient{apiURL: srv.URL, accessToken: "test-token", httpClient: srv.Client()}
	out, err := c.resolveAuthorURN(context.Background(), "https://www.linkedin.com/company/golang-cafe/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "urn:li:organization:2890846884" {
		t.Errorf("expected urn:li:organization:2890846884, got %q", out)
	}
}

func TestResolveLinkedInAuthorURNCompanyPageAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := &linkedInClient{apiURL: srv.URL, accessToken: "test-token", httpClient: srv.Client()}
	if _, err := c.resolveAuthorURN(context.Background(), "https://www.linkedin.com/company/does-not-exist/"); err == nil {
		t.Fatal("expected an error when the vanity lookup fails")
	}
}

func TestResolveLinkedInAuthorURNInvalid(t *testing.T) {
	c := &linkedInClient{apiURL: "https://api.linkedin.com", accessToken: "token"}
	for _, in := range []string{"", "https://www.linkedin.com/", "https://www.linkedin.com/something/else", "https://www.linkedin.com/company/a/b"} {
		if _, err := c.resolveAuthorURN(context.Background(), in); err == nil {
			t.Errorf("expected error for %q", in)
		}
	}
}

func TestPostLinkedInArticleShare(t *testing.T) {
	var gotReq *http.Request
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = r
		gotBody, _ = ioutil.ReadAll(r.Body)
		if r.URL.Path != "/v2/ugcPosts" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected authorization %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Restli-Protocol-Version") != "2.0.0" {
			t.Errorf("missing X-Restli-Protocol-Version header, got %q", r.Header.Get("X-Restli-Protocol-Version"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ugcId":"7012345678901234567"}`))
	}))
	defer srv.Close()

	c := &linkedInClient{apiURL: srv.URL, accessToken: "test-token", httpClient: srv.Client()}
	ugcID, err := c.postArticleShare(context.Background(), "urn:li:organization:2890846884", "Go job with Company - NYC | 100k\n\n#golang #gojobs", "Go job", "https://jobboard.dev/job/go-job")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ugcID != "7012345678901234567" {
		t.Errorf("unexpected ugc id %q", ugcID)
	}
	if gotReq == nil {
		t.Fatal("request was not received")
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if payload["author"] != "urn:li:organization:2890846884" {
		t.Errorf("unexpected author %v", payload["author"])
	}
	if payload["lifecycleState"] != "PUBLISHED" {
		t.Errorf("unexpected lifecycleState %v", payload["lifecycleState"])
	}
	vis, _ := payload["visibility"].(map[string]interface{})
	if vis == nil || vis["com.linkedin.v2.ugc.ShareVisibility"] != "PUBLIC" {
		t.Errorf("unexpected visibility %v", payload["visibility"])
	}
	sc, _ := payload["specificContent"].(map[string]interface{})
	if sc == nil {
		t.Fatal("missing specificContent")
	}
	shareContent, _ := sc["com.linkedin.v2.ugc.ShareContent"].(map[string]interface{})
	if shareContent == nil {
		t.Fatal("missing com.linkedin.v2.ugc.ShareContent")
	}
	if shareContent["shareMediaCategory"] != "ARTICLE" {
		t.Errorf("unexpected shareMediaCategory %v", shareContent["shareMediaCategory"])
	}
	commentary, _ := shareContent["shareCommentary"].(map[string]interface{})
	if commentary == nil || commentary["en_US"] != "Go job with Company - NYC | 100k\n\n#golang #gojobs" {
		t.Errorf("unexpected shareCommentary %v", shareContent["shareCommentary"])
	}
	media, _ := shareContent["media"].(map[string]interface{})
	if media == nil {
		t.Fatal("missing media")
	}
	if media["status"] != "READY" || media["originalUrl"] != "https://jobboard.dev/job/go-job" {
		t.Errorf("unexpected media %v", media)
	}
	title, _ := media["title"].(map[string]interface{})
	if title == nil || title["en_US"] != "Go job" {
		t.Errorf("unexpected media title %v", media["title"])
	}
}

func TestPostLinkedInArticleShareAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"You have hit the rate limit"}`))
	}))
	defer srv.Close()

	c := &linkedInClient{apiURL: srv.URL, accessToken: "test-token", httpClient: srv.Client()}
	_, err := c.postArticleShare(context.Background(), "urn:li:organization:1", "comment", "title", "https://jobboard.dev/job/x")
	if err == nil {
		t.Fatal("expected an error for a 429 response")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("expected the error to mention the http status, got %v", err)
	}
}

func TestPostLinkedInArticleShareMissingUGCID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &linkedInClient{apiURL: srv.URL, accessToken: "test-token", httpClient: srv.Client()}
	if _, err := c.postArticleShare(context.Background(), "urn:li:organization:1", "c", "t", "u"); err == nil {
		t.Fatal("expected an error when the response lacks ugcId")
	}
}
