// Package teamsbot talks to Microsoft Teams as a Bot Framework bot (#387):
// it authenticates the calls the Bot Framework makes to the engine, and it
// sends and updates messages through the Bot Connector API.
//
// Inbound: every call to the bot's messaging endpoint carries a JWT that the
// Bot Framework signed. Validator checks it the way the Bot Framework SDKs do
// for a channel (https://learn.microsoft.com/azure/bot-service/rest-api/bot-framework-rest-connector-authentication):
//
//   - the signing keys come from the jwks_uri in Microsoft's OpenID metadata
//     (https://login.botframework.com/v1/.well-known/openidconfiguration),
//     cached and refreshed daily, and again (at most every few minutes) when a
//     token names a key the cache doesn't have;
//   - RS256 only, signed by one of those keys;
//   - issuer https://api.botframework.com;
//   - audience = the bot's app ID;
//   - exp present and not past, nbf not in the future (five minutes of clock
//     skew, as the SDKs allow);
//   - the serviceurl claim equals the activity's serviceUrl, so a token for
//     one service URL can't vouch for an activity that names another;
//   - when the signing key carries endorsements, they include the activity's
//     channel ID (msteams).
//
// Outbound: Connector gets an access token from Microsoft Entra ID with the
// client-credentials grant and posts or updates activities in a conversation.
package teamsbot

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// OpenIDMetadataURL is the Bot Framework's metadata document for tokens
	// it sends to bots.
	OpenIDMetadataURL = "https://login.botframework.com/v1/.well-known/openidconfiguration"
	// Issuer is the iss of every token the Bot Framework sends to a bot.
	Issuer = "https://api.botframework.com"
	// ChannelTeams is the channelId of activities from Microsoft Teams.
	ChannelTeams = "msteams"

	clockSkew        = 5 * time.Minute
	keyRefreshEvery  = 24 * time.Hour
	minForcedRefresh = 5 * time.Minute
	maxMetadataBody  = 1 << 20
)

// ErrUnauthorized wraps every reason a request is refused.
var ErrUnauthorized = errors.New("teams bot: unauthorized")

// signingKey is one key from the Bot Framework's JWKS.
type signingKey struct {
	pub          *rsa.PublicKey
	endorsements []string
}

// Validator checks the Bot Framework JWT on calls to the bot.
type Validator struct {
	// AppID is the bot's Microsoft app ID: the token's required audience.
	AppID string
	// MetadataURL is the OpenID metadata document; OpenIDMetadataURL unless
	// a test points it at a fake.
	MetadataURL string
	// Issuer is the required iss; teamsbot.Issuer unless a test changes it.
	Issuer string
	Client *http.Client
	Now    func() time.Time

	mu          sync.Mutex
	keys        map[string]signingKey
	fetchedAt   time.Time
	lastAttempt time.Time
}

// NewValidator returns a Validator for the given app ID with Microsoft's
// metadata URL and issuer.
func NewValidator(appID string) *Validator {
	return &Validator{
		AppID:       appID,
		MetadataURL: OpenIDMetadataURL,
		Issuer:      Issuer,
		Client:      &http.Client{Timeout: 10 * time.Second},
		Now:         time.Now,
	}
}

func (v *Validator) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Validate checks the Authorization header of a call whose activity names
// serviceURL and channelID. A nil error means the Bot Framework sent it, for
// this bot, about that service URL.
func (v *Validator) Validate(ctx context.Context, authorization, serviceURL, channelID string) error {
	if v.AppID == "" {
		return fmt.Errorf("%w: no app ID configured", ErrUnauthorized)
	}
	raw, ok := strings.CutPrefix(authorization, "Bearer ")
	raw = strings.TrimSpace(raw)
	if !ok || raw == "" {
		return fmt.Errorf("%w: no bearer token", ErrUnauthorized)
	}
	if serviceURL == "" {
		return fmt.Errorf("%w: activity has no serviceUrl", ErrUnauthorized)
	}
	if channelID == "" {
		return fmt.Errorf("%w: activity has no channelId", ErrUnauthorized)
	}

	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token has no kid")
		}
		key, err := v.key(ctx, kid)
		if err != nil {
			return nil, err
		}
		if len(key.endorsements) > 0 && !slices.Contains(key.endorsements, channelID) {
			return nil, fmt.Errorf("signing key %s is not endorsed for channel %q", kid, channelID)
		}
		return key.pub, nil
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(v.Issuer),
		jwt.WithAudience(v.AppID),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(clockSkew),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}
	claimURL, _ := claims["serviceurl"].(string)
	if claimURL == "" {
		// Older tokens spelled it serviceUrl.
		claimURL, _ = claims["serviceUrl"].(string)
	}
	if claimURL == "" || claimURL != serviceURL {
		return fmt.Errorf("%w: serviceurl claim %q does not match the activity's serviceUrl %q", ErrUnauthorized, claimURL, serviceURL)
	}
	return nil
}

// key returns the signing key kid, fetching the key set when the cache is
// empty, a day old, or (at most every few minutes) missing kid.
func (v *Validator) key(ctx context.Context, kid string) (signingKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	k, ok := v.keys[kid]
	stale := v.keys == nil || now.Sub(v.fetchedAt) > keyRefreshEvery
	if ok && !stale {
		return k, nil
	}
	if stale || now.Sub(v.lastAttempt) >= minForcedRefresh {
		v.lastAttempt = now
		keys, err := v.fetchKeys(ctx)
		if err == nil {
			v.keys, v.fetchedAt = keys, now
		} else if v.keys == nil {
			return signingKey{}, fmt.Errorf("fetching Bot Framework signing keys: %w", err)
		}
		// On a failed refresh the cached keys stay in use.
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return signingKey{}, fmt.Errorf("unknown signing key %q", kid)
}

func (v *Validator) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := v.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxMetadataBody)).Decode(out)
}

func (v *Validator) fetchKeys(ctx context.Context) (map[string]signingKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, v.MetadataURL, &meta); err != nil {
		return nil, err
	}
	if meta.JWKSURI == "" {
		return nil, errors.New("OpenID metadata has no jwks_uri")
	}
	var set struct {
		Keys []struct {
			Kty          string   `json:"kty"`
			Kid          string   `json:"kid"`
			N            string   `json:"n"`
			E            string   `json:"e"`
			Endorsements []string `json:"endorsements"`
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, meta.JWKSURI, &set); err != nil {
		return nil, err
	}
	keys := map[string]signingKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		pub, err := rsaKey(k.N, k.E)
		if err != nil {
			continue
		}
		keys[k.Kid] = signingKey{pub: pub, endorsements: k.Endorsements}
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set has no usable RSA keys")
	}
	return keys, nil
}

func rsaKey(n, e string) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(n, "="))
	if err != nil {
		return nil, err
	}
	eb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(e, "="))
	if err != nil {
		return nil, err
	}
	if len(nb) < 256 || len(eb) == 0 || len(eb) > 4 {
		return nil, errors.New("unsupported RSA key")
	}
	exp := 0
	for _, b := range eb {
		exp = exp<<8 | int(b)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: exp}, nil
}
