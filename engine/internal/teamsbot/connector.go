package teamsbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// connectorScope is the scope of a token for the Bot Connector API.
	connectorScope = "https://api.botframework.com/.default"
	// MultiTenantAuthority is the token authority of a multi-tenant bot
	// registration. A single-tenant bot uses its own tenant ID.
	MultiTenantAuthority = "botframework.com"
)

// TokenURL is the Microsoft Entra ID token endpoint for a bot registered in
// tenant (a tenant ID, or MultiTenantAuthority).
func TokenURL(tenant string) string {
	if tenant == "" {
		tenant = MultiTenantAuthority
	}
	return "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
}

// Connector sends and updates activities through the Bot Connector API.
type Connector struct {
	AppID       string
	AppPassword string
	// TokenURL is where the client-credentials token comes from; see
	// TokenURL().
	TokenURL string
	Client   *http.Client
	Now      func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (c *Connector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Connector) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

// accessToken returns a cached token, or gets a new one when the cached one
// has less than five minutes left.
func (c *Connector) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.expires.Add(-5*time.Minute)) {
		return c.token, nil
	}
	if c.AppID == "" || c.AppPassword == "" {
		return "", errors.New("teams bot: no app ID or app password to get a token with")
	}
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {c.AppID},
		"client_secret": {c.AppPassword},
		"scope":         {connectorScope},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("teams bot: token request: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		// The error code only; the description can echo the request.
		return "", fmt.Errorf("teams bot: token request: status %d %s", resp.StatusCode, out.Error)
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	c.token = out.AccessToken
	c.expires = c.now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return c.token, nil
}

// activitiesURL is serviceURL/v3/conversations/{conversation}/activities[/{activity}].
func activitiesURL(serviceURL, conversationID, activityID string) (string, error) {
	u, err := url.Parse(serviceURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		// The access token goes to this URL: never over plain HTTP.
		return "", fmt.Errorf("teams bot: service URL must be an https URL")
	}
	s := strings.TrimRight(serviceURL, "/") + "/v3/conversations/" + url.PathEscape(conversationID) + "/activities"
	if activityID != "" {
		s += "/" + url.PathEscape(activityID)
	}
	return s, nil
}

// Send posts activity to the conversation and returns the new activity's ID.
func (c *Connector) Send(ctx context.Context, serviceURL, conversationID string, activity map[string]any) (string, error) {
	return c.do(ctx, http.MethodPost, serviceURL, conversationID, "", activity)
}

// Update replaces the activity activityID in the conversation.
func (c *Connector) Update(ctx context.Context, serviceURL, conversationID, activityID string, activity map[string]any) error {
	if activityID == "" {
		return errors.New("teams bot: no activity to update")
	}
	_, err := c.do(ctx, http.MethodPut, serviceURL, conversationID, activityID, activity)
	return err
}

func (c *Connector) do(ctx context.Context, method, serviceURL, conversationID, activityID string, activity map[string]any) (string, error) {
	if conversationID == "" {
		return "", errors.New("teams bot: no conversation")
	}
	target, err := activitiesURL(serviceURL, conversationID, activityID)
	if err != nil {
		return "", err
	}
	token, err := c.accessToken(ctx)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(activity)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("teams bot: %s activity: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		// Drop the token so the next call gets a fresh one.
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("teams bot: %s activity: status %d", method, resp.StatusCode)
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
	return out.ID, nil
}
