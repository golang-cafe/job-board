package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

const (
	linkedInAPIURLDefault = "https://api.linkedin.com"
	linkedInCursorKey     = "last_linkedin_job_id"
)

// linkedInClient is a minimal client for the LinkedIn consumer self-serve
// "share on linkedin" API
// (https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin).
// It shares jobs as posts (ugcPosts with an ARTICLE media item) using a
// long-lived consumer access token.
type linkedInClient struct {
	apiURL      string
	accessToken string
	httpClient  *http.Client
}

func newLinkedInClient(cfg config.Config) *linkedInClient {
	apiURL := cfg.LinkedInAPIURL
	if apiURL == "" {
		apiURL = linkedInAPIURLDefault
	}
	return &linkedInClient{
		apiURL:      strings.TrimRight(apiURL, "/"),
		accessToken: cfg.LinkedInAccessToken,
		httpClient:  &http.Client{Timeout: 30 * time.Second},
	}
}

// linkedInLocalizedString is the RESTLI shape of the
// com.linkedin.v2.common.LocalizedString type, with the only locale we
// publish (en_US).
type linkedInLocalizedString struct {
	ENUS string `json:"en_US"`
}

// resolveAuthorURN converts the configured LinkedIn page (company page or
// member profile) into the author URN expected by the UGC Posts API. Raw
// URNs (urn:li:organization:<id>, urn:li:person:<vanity>) are accepted as-is.
func (c *linkedInClient) resolveAuthorURN(ctx context.Context, pageURL string) (string, error) {
	trimmed := strings.TrimSpace(pageURL)
	if strings.HasPrefix(trimmed, "urn:li:organization:") || strings.HasPrefix(trimmed, "urn:li:person:") {
		return trimmed, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid linkedin page url %q: %v", pageURL, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid linkedin page url %q: expected an absolute url, a company page (/company/<vanity>) or a profile (/in/<vanity>)", pageURL)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case len(parts) == 2 && strings.EqualFold(parts[0], "company"):
		vanity := parts[1]
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiURL+"/v2/organizations/vanities/"+url.PathEscape(vanity)+"?projection=(id)", nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
		res, err := c.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		body, err := ioutil.ReadAll(res.Body)
		if err != nil {
			return "", err
		}
		if res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("unable to resolve linkedin organization vanity %q: http status %d", vanity, res.StatusCode)
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return "", fmt.Errorf("unable to decode linkedin organization vanity response: %v", err)
		}
		if payload.ID == "" {
			return "", fmt.Errorf("linkedin organization vanity %q resolved to an empty id", vanity)
		}
		return "urn:li:organization:" + payload.ID, nil
	case len(parts) == 2 && strings.EqualFold(parts[0], "in"):
		return "urn:li:person:" + parts[1], nil
	default:
		return "", fmt.Errorf("unsupported linkedin page url %q: expected a company page (/company/<vanity>) or a profile (/in/<vanity>)", pageURL)
	}
}

// linkedInShareMedia is the media item of an article share.
type linkedInShareMedia struct {
	Status      string                   `json:"status"`
	OriginalURL string                   `json:"originalUrl"`
	Title       *linkedInLocalizedString `json:"title,omitempty"`
}

// linkedInShareContent is the com.linkedin.v2.ugc.ShareContent specific content.
type linkedInShareContent struct {
	ShareMediaCategory string                   `json:"shareMediaCategory"`
	ShareCommentary    *linkedInLocalizedString `json:"shareCommentary"`
	Media              *linkedInShareMedia      `json:"media,omitempty"`
}

// linkedInShareRequest is the RESTLI body for POST /v2/ugcPosts.
type linkedInShareRequest struct {
	Author          string                           `json:"author"`
	LifecycleState  string                           `json:"lifecycleState"`
	SpecificContent map[string]*linkedInShareContent `json:"specificContent"`
	Visibility      map[string]string                `json:"visibility"`
}

// postArticleShare creates a public post (ARTICLE media category) with the
// given commentary linking to originalURL, and returns the created post's
// ugcId.
func (c *linkedInClient) postArticleShare(ctx context.Context, authorURN, commentary, title, originalURL string) (string, error) {
	shareContent := &linkedInShareContent{
		ShareMediaCategory: "ARTICLE",
		ShareCommentary:    &linkedInLocalizedString{ENUS: commentary},
	}
	if originalURL != "" {
		shareContent.Media = &linkedInShareMedia{
			Status:      "READY",
			OriginalURL: originalURL,
		}
		if title != "" {
			shareContent.Media.Title = &linkedInLocalizedString{ENUS: title}
		}
	}
	reqBody := linkedInShareRequest{
		Author:         authorURN,
		LifecycleState: "PUBLISHED",
		SpecificContent: map[string]*linkedInShareContent{
			"com.linkedin.v2.ugc.ShareContent": shareContent,
		},
		Visibility: map[string]string{
			"com.linkedin.v2.ugc.ShareVisibility": "PUBLIC",
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL+"/v2/ugcPosts", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	res, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := ioutil.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("linkedin ugc post creation failed with http status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var resPayload struct {
		UGCID string `json:"ugcId"`
	}
	if err := json.Unmarshal(body, &resPayload); err != nil {
		return "", fmt.Errorf("unable to decode linkedin ugc post response: %v", err)
	}
	if resPayload.UGCID == "" {
		return "", errors.New("linkedin ugc post response is missing the ugcId field")
	}
	return resPayload.UGCID, nil
}

// TriggerLinkedInShareJobs is the machine-authenticated async task that shares
// recently approved jobs on LinkedIn as posts, using the consumer self-serve
// "share on linkedin" API (issue #91). It mirrors TriggerTelegramScheduler: a
// cursor (last_linkedin_job_id) stored in the meta table ensures that each job
// is shared at most once. The task is skipped unless both
// LINKEDIN_ACCESS_TOKEN and LINKEDIN_PAGE_URL are set.
func TriggerLinkedInShareJobs(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			go func() {
				cfg := svr.GetConfig()
				if cfg.LinkedInAccessToken == "" || cfg.LinkedInPageURL == "" {
					log.Println("linkedin share task is not configured (LINKEDIN_ACCESS_TOKEN and LINKEDIN_PAGE_URL must be set), skipping")
					return
				}
				ctx := context.Background()
				client := newLinkedInClient(cfg)
				lastLinkedInJobIDStr, err := jobRepo.GetValue(linkedInCursorKey)
				if err != nil {
					if !errors.Is(err, sql.ErrNoRows) {
						svr.Log(err, "unable to retrieve last linkedin job id")
						return
					}
					lastLinkedInJobIDStr = "0"
				}
				lastLinkedInJobID, err := strconv.Atoi(lastLinkedInJobIDStr)
				if err != nil {
					svr.Log(err, "unable to convert linkedin job str to id")
					return
				}
				jobPosts, err := jobRepo.GetLastNJobsFromID(cfg.LinkedInJobsToPost, lastLinkedInJobID)
				if err != nil {
					svr.Log(err, "unable to retrieve jobs to post on linkedin")
					return
				}
				log.Printf("found %d/%d jobs to post on linkedin\n", len(jobPosts), cfg.LinkedInJobsToPost)
				if len(jobPosts) == 0 {
					return
				}
				authorURN, err := client.resolveAuthorURN(ctx, cfg.LinkedInPageURL)
				if err != nil {
					svr.Log(err, "unable to resolve linkedin author urn")
					return
				}
				lastJobID := lastLinkedInJobID
				for _, j := range jobPosts {
					jobURL := cfg.URLProtocol + cfg.SiteHost + "/job/" + j.Slug
					commentary := fmt.Sprintf("%s with %s - %s | %s\n\n#%s #%sjobs", j.JobTitle, j.Company, j.Location, j.SalaryRange, cfg.SiteJobCategory, cfg.SiteJobCategory)
					ugcID, err := client.postArticleShare(ctx, authorURN, commentary, j.JobTitle, jobURL)
					if err != nil {
						svr.Log(err, "unable to post on linkedin")
						continue
					}
					log.Printf("shared job %d (%s) on linkedin as %s\n", j.ID, j.JobTitle, ugcID)
					lastJobID = j.ID
				}
				lastJobIDStr := strconv.Itoa(lastJobID)
				err = jobRepo.UpsertValue(linkedInCursorKey, lastJobIDStr)
				if err != nil {
					svr.Log(err, fmt.Sprintf("unable to save last linkedin job id to db as %s", lastJobIDStr))
					return
				}
				log.Printf("updated last linkedin job id to %s\n", lastJobIDStr)
				log.Printf("posted last %d jobs to linkedin", len(jobPosts))
			}()
			svr.JSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		},
	)
}
