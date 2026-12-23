package linkedin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultBaseURL        = "https://api.linkedin.com"
	ugcPostsPath          = "/v2/ugcPosts"
	restliProtocolVersion = "2.0.0"
	defaultRequestTimeout = 15 * time.Second
	maxErrorBodyLogBytes  = 512
)

// Client posts shares to the LinkedIn User Generated Content (UGC) API.
// Reference: https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin
type Client struct {
	AccessToken string
	AuthorURN   string
	BaseURL     string
	HTTPClient  *http.Client
}

// NewClient constructs a LinkedIn UGC API client after validating the token and author URN / page URL.
func NewClient(accessToken, authorOrPageURL string) (*Client, error) {
	token := strings.TrimSpace(accessToken)
	if token == "" {
		return nil, fmt.Errorf("linkedin access token cannot be empty")
	}
	authorURN, err := ResolveAuthorURN(authorOrPageURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		AccessToken: token,
		AuthorURN:   authorURN,
		BaseURL:     DefaultBaseURL,
		HTTPClient:  &http.Client{Timeout: defaultRequestTimeout},
	}, nil
}

// ResolveAuthorURN accepts a LinkedIn person/organization URN (e.g. "urn:li:person:abc" or
// "urn:li:organization:123456"), a numeric organization ID, or a LinkedIn company page URL
// containing the numeric organization ID (e.g. "https://www.linkedin.com/company/123456/").
func ResolveAuthorURN(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("linkedin author URN or page URL cannot be empty")
	}
	if strings.HasPrefix(s, "urn:li:person:") && len(s) > len("urn:li:person:") {
		return s, nil
	}
	if strings.HasPrefix(s, "urn:li:organization:") && len(s) > len("urn:li:organization:") {
		return s, nil
	}
	if isAllDigits(s) {
		return "urn:li:organization:" + s, nil
	}
	if parsed, err := url.Parse(s); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		for i := 0; i < len(segments)-1; i++ {
			if strings.EqualFold(segments[i], "company") && isAllDigits(segments[i+1]) {
				return "urn:li:organization:" + segments[i+1], nil
			}
		}
		return "", fmt.Errorf("linkedin company page URL %q must contain a numeric organization ID (e.g. https://www.linkedin.com/company/123456/) or pass urn:li:person:<id> / urn:li:organization:<id>", s)
	}
	return "", fmt.Errorf("invalid linkedin author URN %q: expected urn:li:person:<id>, urn:li:organization:<id>, numeric org ID, or company URL with numeric ID", s)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type ugcPostRequest struct {
	Author          string                     `json:"author"`
	LifecycleState  string                     `json:"lifecycleState"`
	SpecificContent map[string]ugcShareContent `json:"specificContent"`
	Visibility      map[string]string          `json:"visibility"`
}

type ugcShareContent struct {
	ShareCommentary    ugcText    `json:"shareCommentary"`
	ShareMediaCategory string     `json:"shareMediaCategory"`
	Media              []ugcMedia `json:"media,omitempty"`
}

type ugcMedia struct {
	Status      string   `json:"status"`
	Description *ugcText `json:"description,omitempty"`
	OriginalURL string   `json:"originalUrl"`
	Title       *ugcText `json:"title,omitempty"`
}

type ugcText struct {
	Text string `json:"text"`
}

// ShareArticle publishes a PUBLIC LinkedIn UGC post with an attached ARTICLE link.
// Returns the created post ID from the X-RestLi-Id response header (or JSON body id).
func (c *Client) ShareArticle(ctx context.Context, commentary, title, description, articleURL string) (string, error) {
	if strings.TrimSpace(c.AccessToken) == "" {
		return "", fmt.Errorf("linkedin access token cannot be empty")
	}
	if strings.TrimSpace(c.AuthorURN) == "" {
		return "", fmt.Errorf("linkedin author URN cannot be empty")
	}
	if strings.TrimSpace(commentary) == "" {
		return "", fmt.Errorf("linkedin share commentary cannot be empty")
	}
	if strings.TrimSpace(articleURL) == "" {
		return "", fmt.Errorf("linkedin article URL cannot be empty")
	}

	media := ugcMedia{
		Status:      "READY",
		OriginalURL: articleURL,
	}
	if strings.TrimSpace(title) != "" {
		media.Title = &ugcText{Text: title}
	}
	if strings.TrimSpace(description) != "" {
		media.Description = &ugcText{Text: description}
	}

	payload := ugcPostRequest{
		Author:         c.AuthorURN,
		LifecycleState: "PUBLISHED",
		SpecificContent: map[string]ugcShareContent{
			"com.linkedin.ugc.ShareContent": {
				ShareCommentary:    ugcText{Text: commentary},
				ShareMediaCategory: "ARTICLE",
				Media:              []ugcMedia{media},
			},
		},
		Visibility: map[string]string{
			"com.linkedin.ugc.MemberNetworkVisibility": "PUBLIC",
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal linkedin ugc post payload: %w", err)
	}

	baseURL := strings.TrimRight(c.BaseURL, "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+ugcPostsPath, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("create linkedin ugc post request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Restli-Protocol-Version", restliProtocolVersion)

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultRequestTimeout}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("send linkedin ugc post request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyLogBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("linkedin ugcPosts API returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	if postID := strings.TrimSpace(resp.Header.Get("X-RestLi-Id")); postID != "" {
		return postID, nil
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &parsed); err == nil && parsed.ID != "" {
		return parsed.ID, nil
	}
	return "", nil
}
