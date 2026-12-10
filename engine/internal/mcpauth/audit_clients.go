package mcpauth

import (
	"context"
	"encoding/json"
	"fmt"
)

// UnsafeRedirect is one stored redirect URI that validateRedirectURI refuses.
type UnsafeRedirect struct {
	URI    string
	Reason string
}

// UnsafeClient is a live client holding at least one stored redirect URI that
// client registration would refuse today.
type UnsafeClient struct {
	ClientID  string
	Redirects []UnsafeRedirect
}

// maxLoggedURILen bounds how much of a stored redirect URI is written to the
// log. A stored value can be arbitrarily long; the prefix is enough to find it.
const maxLoggedURILen = 120

// FindUnsafeClients returns every non-revoked client whose stored
// redirect_uris include one that validateRedirectURI refuses.
//
// Registration has validated redirect URIs only since that check was added;
// a client registered earlier keeps whatever it stored. /oauth/authorize
// refuses such a URI, but the operator still needs to know which clients hold
// one. A row whose redirect_uris column is not a JSON array is reported too,
// since nothing about where its codes would go can be trusted.
func (s *Server) FindUnsafeClients(ctx context.Context) ([]UnsafeClient, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT client_id, redirect_uris FROM oauth_clients WHERE revoked_at IS NULL ORDER BY client_id`)
	if err != nil {
		return nil, fmt.Errorf("mcpauth: scan oauth_clients: %w", err)
	}
	defer rows.Close()

	var unsafe []UnsafeClient
	for rows.Next() {
		var clientID, redirectsJSON string
		if err := rows.Scan(&clientID, &redirectsJSON); err != nil {
			return nil, fmt.Errorf("mcpauth: scan oauth_clients: %w", err)
		}
		var uris []string
		if err := json.Unmarshal([]byte(redirectsJSON), &uris); err != nil {
			unsafe = append(unsafe, UnsafeClient{
				ClientID:  clientID,
				Redirects: []UnsafeRedirect{{URI: redirectsJSON, Reason: "redirect_uris is not a JSON array of strings"}},
			})
			continue
		}
		var bad []UnsafeRedirect
		for _, uri := range uris {
			if problem := redirectURIProblem(uri); problem != "" {
				bad = append(bad, UnsafeRedirect{URI: uri, Reason: problem})
			}
		}
		if len(bad) > 0 {
			unsafe = append(unsafe, UnsafeClient{ClientID: clientID, Redirects: bad})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("mcpauth: scan oauth_clients: %w", err)
	}
	return unsafe, nil
}

// PurgeClient deletes a client, its outstanding authorization codes, and
// revokes every token it holds. Revoking rather than deleting the tokens keeps
// their rows, so introspection answers inactive instead of unknown.
func (s *Server) PurgeClient(ctx context.Context, clientID string) error {
	s.revokeClientTokens(ctx, clientID)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM oauth_clients WHERE client_id = ?`, clientID); err != nil {
		return fmt.Errorf("mcpauth: delete client %s: %w", clientID, err)
	}
	return nil
}

// AuditStoredRedirectURIs logs a warning for every client found by
// FindUnsafeClients and, when purge is true, deletes each one with
// PurgeClient. It is meant to run once at engine start and never fails the
// start: a database error is logged and the audit is skipped. Client secrets
// are never logged; each line names the client_id, a truncated URI and the
// reason. It returns the clients it found.
func (s *Server) AuditStoredRedirectURIs(ctx context.Context, purge bool, logf func(format string, args ...any)) []UnsafeClient {
	unsafe, err := s.FindUnsafeClients(ctx)
	if err != nil {
		logf("warning: OAuth client redirect URI audit skipped: %v", err)
		return nil
	}
	for _, c := range unsafe {
		for _, r := range c.Redirects {
			logf("warning: OAuth client %s has a stored redirect_uri that is no longer allowed: %q %s; /oauth/authorize will refuse it",
				c.ClientID, truncateForLog(r.URI), r.Reason)
		}
		if !purge {
			continue
		}
		if err := s.PurgeClient(ctx, c.ClientID); err != nil {
			logf("warning: could not purge OAuth client %s: %v", c.ClientID, err)
			continue
		}
		logf("OAuth client %s purged (LELU_OAUTH_PURGE_INVALID_CLIENTS=true)", c.ClientID)
	}
	if len(unsafe) > 0 && !purge {
		logf("warning: %d OAuth client(s) hold redirect URIs that registration now refuses; revoke them with DELETE /oauth/clients/{id}, or set LELU_OAUTH_PURGE_INVALID_CLIENTS=true to delete them at start", len(unsafe))
	}
	return unsafe
}

func truncateForLog(s string) string {
	r := []rune(s)
	if len(r) <= maxLoggedURILen {
		return s
	}
	return string(r[:maxLoggedURILen]) + "...(truncated)"
}
