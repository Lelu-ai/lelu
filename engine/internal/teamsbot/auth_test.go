package teamsbot

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testAppID      = "11111111-2222-3333-4444-555555555555"
	testServiceURL = "https://smba.trafficmanager.net/emea/"
)

// fakeBotFramework serves OpenID metadata and a JWKS like
// login.botframework.com, and signs tokens with its keys.
type fakeBotFramework struct {
	srv       *httptest.Server
	keys      map[string]*rsa.PrivateKey
	endorse   map[string][]string
	keyFetch  atomic.Int32
	failFetch atomic.Bool
}

func newFakeBotFramework(t *testing.T) *fakeBotFramework {
	t.Helper()
	f := &fakeBotFramework{keys: map[string]*rsa.PrivateKey{}, endorse: map[string][]string{}}
	f.addKey(t, "key-1", []string{"msteams", "webchat"})
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/.well-known/openidconfiguration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": Issuer, "jwks_uri": f.srv.URL + "/v1/.well-known/keys"})
	})
	mux.HandleFunc("/v1/.well-known/keys", func(w http.ResponseWriter, r *http.Request) {
		f.keyFetch.Add(1)
		if f.failFetch.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		var keys []map[string]any
		for kid, k := range f.keys {
			keys = append(keys, map[string]any{
				"kty": "RSA", "use": "sig", "kid": kid,
				"n":            base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
				"e":            base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
				"endorsements": f.endorse[kid],
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBotFramework) addKey(t *testing.T, kid string, endorsements []string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.keys[kid] = k
	f.endorse[kid] = endorsements
}

func (f *fakeBotFramework) validator() *Validator {
	v := NewValidator(testAppID)
	v.MetadataURL = f.srv.URL + "/v1/.well-known/openidconfiguration"
	v.Client = f.srv.Client()
	return v
}

func validClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":        Issuer,
		"aud":        testAppID,
		"exp":        now.Add(time.Hour).Unix(),
		"nbf":        now.Add(-time.Minute).Unix(),
		"serviceurl": testServiceURL,
	}
}

func (f *fakeBotFramework) sign(t *testing.T, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(f.keys[kid])
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + s
}

func TestValidate_AcceptsAGenuineToken(t *testing.T) {
	f := newFakeBotFramework(t)
	v := f.validator()
	if err := v.Validate(context.Background(), f.sign(t, "key-1", validClaims()), testServiceURL, ChannelTeams); err != nil {
		t.Fatalf("genuine token refused: %v", err)
	}
	// Keys are cached: a second call fetches nothing.
	if err := v.Validate(context.Background(), f.sign(t, "key-1", validClaims()), testServiceURL, ChannelTeams); err != nil {
		t.Fatal(err)
	}
	if n := f.keyFetch.Load(); n != 1 {
		t.Fatalf("key set fetched %d times, want 1", n)
	}
}

func TestValidate_Rejects(t *testing.T) {
	f := newFakeBotFramework(t)
	forger, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, validClaims())
		tok.Header["kid"] = "key-1" // claims a real key ID
		s, _ := tok.SignedString(forger)
		return "Bearer " + s
	}()
	hmacToken := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims())
		tok.Header["kid"] = "key-1"
		s, _ := tok.SignedString([]byte("secret"))
		return "Bearer " + s
	}()
	noneToken := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodNone, validClaims())
		tok.Header["kid"] = "key-1"
		s, _ := tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
		return "Bearer " + s
	}()
	with := func(k string, val any) jwt.MapClaims {
		c := validClaims()
		if val == nil {
			delete(c, k)
		} else {
			c[k] = val
		}
		return c
	}
	cases := map[string]struct {
		auth, serviceURL, channel string
	}{
		"no header":           {"", testServiceURL, ChannelTeams},
		"not bearer":          {"Basic abc", testServiceURL, ChannelTeams},
		"garbage":             {"Bearer not.a.jwt", testServiceURL, ChannelTeams},
		"forged signature":    {forged, testServiceURL, ChannelTeams},
		"HS256":               {hmacToken, testServiceURL, ChannelTeams},
		"alg none":            {noneToken, testServiceURL, ChannelTeams},
		"expired":             {f.sign(t, "key-1", with("exp", time.Now().Add(-10*time.Minute).Unix())), testServiceURL, ChannelTeams},
		"no exp":              {f.sign(t, "key-1", with("exp", nil)), testServiceURL, ChannelTeams},
		"not yet valid":       {f.sign(t, "key-1", with("nbf", time.Now().Add(10*time.Minute).Unix())), testServiceURL, ChannelTeams},
		"wrong audience":      {f.sign(t, "key-1", with("aud", "another-bot")), testServiceURL, ChannelTeams},
		"wrong issuer":        {f.sign(t, "key-1", with("iss", "https://evil.example")), testServiceURL, ChannelTeams},
		"no serviceurl claim": {f.sign(t, "key-1", with("serviceurl", nil)), testServiceURL, ChannelTeams},
		"serviceurl mismatch": {f.sign(t, "key-1", validClaims()), "https://attacker.example/", ChannelTeams},
		"activity has no URL": {f.sign(t, "key-1", validClaims()), "", ChannelTeams},
		"key not endorsed":    {f.sign(t, "key-1", validClaims()), testServiceURL, "slack"},
		"unknown key": {func() string {
			f.addKey(t, "key-x", nil)
			s := f.sign(t, "key-x", validClaims())
			delete(f.keys, "key-x")
			return s
		}(), testServiceURL, ChannelTeams},
		"activity has no chan": {f.sign(t, "key-1", validClaims()), testServiceURL, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := f.validator().Validate(context.Background(), c.auth, c.serviceURL, c.channel)
			if err == nil {
				t.Fatal("accepted")
			}
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("error %v does not wrap ErrUnauthorized", err)
			}
		})
	}
}

func TestValidate_NewKeyIsFetchedButNotTooOften(t *testing.T) {
	f := newFakeBotFramework(t)
	v := f.validator()
	now := time.Now()
	v.Now = func() time.Time { return now }
	if err := v.Validate(context.Background(), f.sign(t, "key-1", validClaims()), testServiceURL, ChannelTeams); err != nil {
		t.Fatal(err)
	}
	// Microsoft rotates in key-2.
	f.addKey(t, "key-2", []string{"msteams"})
	tok := f.sign(t, "key-2", validClaims())
	// Within minutes of the last fetch, an unknown kid doesn't refetch: a
	// forger can't make the engine hammer the metadata endpoint.
	if err := v.Validate(context.Background(), tok, testServiceURL, ChannelTeams); err == nil {
		t.Fatal("unknown key accepted without a fetch")
	}
	if n := f.keyFetch.Load(); n != 1 {
		t.Fatalf("fetched %d times", n)
	}
	now = now.Add(6 * time.Minute)
	if err := v.Validate(context.Background(), tok, testServiceURL, ChannelTeams); err != nil {
		t.Fatalf("rotated key refused: %v", err)
	}
	if n := f.keyFetch.Load(); n != 2 {
		t.Fatalf("fetched %d times, want 2", n)
	}
}

func TestValidate_FailedRefreshKeepsCachedKeys(t *testing.T) {
	f := newFakeBotFramework(t)
	v := f.validator()
	now := time.Now()
	v.Now = func() time.Time { return now }
	claims := func() jwt.MapClaims {
		c := validClaims()
		c["exp"] = now.Add(time.Hour).Unix()
		c["nbf"] = now.Add(-time.Minute).Unix()
		return c
	}
	if err := v.Validate(context.Background(), f.sign(t, "key-1", claims()), testServiceURL, ChannelTeams); err != nil {
		t.Fatal(err)
	}
	f.failFetch.Store(true)
	now = now.Add(25 * time.Hour)
	if err := v.Validate(context.Background(), f.sign(t, "key-1", claims()), testServiceURL, ChannelTeams); err != nil {
		t.Fatalf("cached key not used after a failed refresh: %v", err)
	}
}

func TestValidate_MetadataDownAndNothingCached(t *testing.T) {
	f := newFakeBotFramework(t)
	f.failFetch.Store(true)
	if err := f.validator().Validate(context.Background(), f.sign(t, "key-1", validClaims()), testServiceURL, ChannelTeams); err == nil {
		t.Fatal("accepted with no keys")
	}
}
