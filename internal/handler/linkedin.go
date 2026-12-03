package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/job"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

const (
	// lastLinkedinJobIDMetaKey is the meta table key holding the id of the
	// last job posted on LinkedIn, following the same cursor pattern the
	// twitter (last_twitted_job_id) and telegram (last_telegram_job_id)
	// schedulers use to avoid posting the same job twice.
	lastLinkedinJobIDMetaKey = "last_linkedin_job_id"
	linkedinRestliHeader     = "X-Restli-Protocol-Version"
	linkedinRestliVersion    = "2.0.0"
	linkedinLifecycleState   = "PUBLISHED"
)

// linkedinUGCPost is the request body of the LinkedIn UGC Posts API
// (POST /v2/ugcPosts) used to share a job as a post, see
// https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin
type linkedinUGCPost struct {
	Author          string `json:"author"`
	LifecycleState  string `json:"lifecycleState"`
	SpecificContent struct {
		ShareContent linkedinShareContent `json:"com.linkedin.ugc.ShareContent"`
	} `json:"specificContent"`
	Visibility struct {
		MemberNetworkVisibility string `json:"com.linkedin.ugc.MemberNetworkVisibility"`
	} `json:"visibility"`
}

type linkedinShareContent struct {
	ShareCommentary struct {
		Text string `json:"text"`
	} `json:"shareCommentary"`
	ShareMediaCategory string               `json:"shareMediaCategory"`
	Media              []linkedinShareMedia `json:"media"`
}

type linkedinShareMedia struct {
	Status      string `json:"status"`
	OriginalURL string `json:"originalUrl"`
	Title       struct {
		Text string `json:"text"`
	} `json:"title"`
	Description struct {
		Text string `json:"text"`
	} `json:"description"`
}

// linkedinClient posts jobs to LinkedIn through the UGC Posts API. The API
// endpoint comes from the site config (LINKEDIN_API_URL) so the client can
// be pointed at a local stub when testing without a LinkedIn account.
type linkedinClient struct {
	httpClient  *http.Client
	apiURL      string
	meURL       string
	accessToken string
}

func newLinkedinClient(cfg config.Config) *linkedinClient {
	apiURL := cfg.LinkedinAPIURL
	if apiURL == "" {
		apiURL = "https://api.linkedin.com/v2/ugcPosts"
	}
	meURL := "https://api.linkedin.com/v2/me"
	if strings.HasSuffix(apiURL, "/ugcPosts") {
		meURL = strings.TrimSuffix(apiURL, "/ugcPosts") + "/me"
	}
	return &linkedinClient{
		httpClient:  &http.Client{Timeout: 15 * time.Second},
		apiURL:      apiURL,
		meURL:       meURL,
		accessToken: cfg.LinkedinAccessToken,
	}
}

func linkedinJobURL(cfg config.Config, j *job.JobPost) string {
	return fmt.Sprintf("%s%s/job/%s", cfg.URLProtocol, cfg.SiteHost, j.Slug)
}

// formatLinkedinPostText renders a job in the same format the twitter and
// telegram schedulers post.
func formatLinkedinPostText(j *job.JobPost, cfg config.Config) string {
	return fmt.Sprintf("%s with %s - %s | %s\n\n#%s #%sjobs\n\n%s", j.JobTitle, j.Company, j.Location, j.SalaryRange, cfg.SiteJobCategory, cfg.SiteJobCategory, linkedinJobURL(cfg, j))
}

func buildLinkedinUGCPost(authorURN string, j *job.JobPost, cfg config.Config) linkedinUGCPost {
	var post linkedinUGCPost
	post.Author = authorURN
	post.LifecycleState = linkedinLifecycleState
	post.SpecificContent.ShareContent.ShareCommentary.Text = formatLinkedinPostText(j, cfg)
	post.SpecificContent.ShareContent.ShareMediaCategory = "ARTICLE"
	media := linkedinShareMedia{Status: "READY", OriginalURL: linkedinJobURL(cfg, j)}
	media.Title.Text = fmt.Sprintf("%s at %s", j.JobTitle, j.Company)
	media.Description.Text = fmt.Sprintf("%s - %s | %s", j.Company, j.Location, j.SalaryRange)
	post.SpecificContent.ShareContent.Media = []linkedinShareMedia{media}
	post.Visibility.MemberNetworkVisibility = "PUBLIC"
	return post
}

func (c *linkedinClient) newShareRequest(authorURN string, j *job.JobPost, cfg config.Config) (*http.Request, error) {
	body, err := json.Marshal(buildLinkedinUGCPost(authorURN, j, cfg))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, c.apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(linkedinRestliHeader, linkedinRestliVersion)
	return req, nil
}

// shareJob publishes a single job on LinkedIn as a UGC post.
func (c *linkedinClient) shareJob(authorURN string, j *job.JobPost, cfg config.Config) error {
	if strings.TrimSpace(c.accessToken) == "" {
		return fmt.Errorf("linkedin access token is not configured")
	}
	if strings.TrimSpace(authorURN) == "" {
		return fmt.Errorf("linkedin author URN is not configured")
	}
	req, err := c.newShareRequest(authorURN, j, cfg)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("linkedin ugc posts api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// linkedinAuthorURNFromPageURL converts a LinkedIn company page URL into an
// organization URN. Only numeric company ids can be converted: a vanity slug
// such as /company/golang-cafe is not a valid URN id, in that case (and for
// any other URL) it returns "".
func linkedinAuthorURNFromPageURL(pageURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(pageURL), "/")
	idx := strings.Index(strings.ToLower(trimmed), "/company/")
	if idx == -1 {
		return ""
	}
	id := trimmed[idx+len("/company/"):]
	if slash := strings.Index(id, "/"); slash != -1 {
		id = id[:slash]
	}
	if id == "" {
		return ""
	}
	for _, ch := range id {
		if ch < '0' || ch > '9' {
			return ""
		}
	}
	return "urn:li:organization:" + id
}

// resolveAuthorURN determines the author URN jobs are posted as, in order:
//  1. LINKEDIN_AUTHOR_URN when configured;
//  2. the numeric company id of LINKEDIN_PAGE_URL;
//  3. the owner of the access token, resolved through the /v2/me endpoint
//     (this is the setup used when testing locally with a personal
//     LinkedIn account, as suggested in the issue).
func (c *linkedinClient) resolveAuthorURN(cfg config.Config) (string, error) {
	if urn := strings.TrimSpace(cfg.LinkedinAuthorURN); urn != "" {
		return urn, nil
	}
	if urn := linkedinAuthorURNFromPageURL(cfg.LinkedinPageURL); urn != "" {
		return urn, nil
	}
	if strings.TrimSpace(c.accessToken) == "" {
		return "", fmt.Errorf("linkedin author URN and access token are not configured")
	}
	req, err := http.NewRequest(http.MethodGet, c.meURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	req.Header.Set(linkedinRestliHeader, linkedinRestliVersion)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("linkedin /v2/me returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var profile struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &profile); err != nil || strings.TrimSpace(profile.ID) == "" {
		return "", fmt.Errorf("unable to parse linkedin profile id from /v2/me response")
	}
	return "urn:li:person:" + strings.TrimSpace(profile.ID), nil
}

// TriggerLinkedinShareJobs posts the newest approved jobs on LinkedIn,
// following the same pattern as TriggerTelegramScheduler and
// TriggerTwitterScheduler: it is machine authenticated, runs asynchronously,
// picks up the jobs posted after the last_linkedin_job_id cursor stored in
// the meta table and advances the cursor past every successfully shared job
// so no job is ever posted twice.
func TriggerLinkedinShareJobs(svr server.Server, jobRepo *job.Repository) http.HandlerFunc {
	return middleware.MachineAuthenticatedMiddleware(
		svr.GetConfig().MachineToken,
		func(w http.ResponseWriter, r *http.Request) {
			go func() {
				cfg := svr.GetConfig()
				lastLinkedinJobIDStr, err := jobRepo.GetValue(lastLinkedinJobIDMetaKey)
				if err != nil && err != sql.ErrNoRows {
					svr.Log(err, "unable to retrieve last linkedin job id")
					return
				}
				lastLinkedinJobID := 0
				if strings.TrimSpace(lastLinkedinJobIDStr) != "" {
					lastLinkedinJobID, err = strconv.Atoi(lastLinkedinJobIDStr)
					if err != nil {
						svr.Log(err, "unable to convert linkedin job str to id")
						return
					}
				}
				jobPosts, err := jobRepo.GetLastNJobsFromID(cfg.TwitterJobsToPost, lastLinkedinJobID)
				if err != nil {
					svr.Log(err, "unable to retrieve jobs to post on linkedin")
					return
				}
				log.Printf("found %d/%d jobs to post on linkedin\n", len(jobPosts), cfg.TwitterJobsToPost)
				if len(jobPosts) == 0 {
					return
				}
				client := newLinkedinClient(cfg)
				authorURN, err := client.resolveAuthorURN(cfg)
				if err != nil {
					svr.Log(err, "unable to resolve linkedin author urn")
					return
				}
				lastJobID := lastLinkedinJobID
				for _, j := range jobPosts {
					if err := client.shareJob(authorURN, j, cfg); err != nil {
						svr.Log(err, "unable to post on linkedin")
						continue
					}
					lastJobID = j.ID
				}
				if lastJobID == lastLinkedinJobID {
					return
				}
				lastJobIDStr := strconv.Itoa(lastJobID)
				if err := jobRepo.UpsertValue(lastLinkedinJobIDMetaKey, lastJobIDStr); err != nil {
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
