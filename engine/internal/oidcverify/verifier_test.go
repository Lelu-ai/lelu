package oidcverify_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify/oidctest"
)

const aud = "https://lelu.test"

func newVerifier(t *testing.T, ic oidcverify.IssuerConfig, opts ...oidcverify.Option) *oidcverify.Verifier {
	t.Helper()
	if len(ic.Audiences) == 0 {
		ic.Audiences = []string{aud}
	}
	v, err := oidcverify.New(oidcverify.Config{Issuers: []oidcverify.IssuerConfig{ic}}, opts...)
	require.NoError(t, err)
	return v
}

func TestVerify_ValidTokenViaDiscovery(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Name: "ci", Issuer: ti.URL()})

	id, err := v.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "agent-1", "aud": aud}), oidcverify.UseAgent)
	require.NoError(t, err)
	require.Equal(t, "agent-1", id.ID)
	require.Equal(t, "agent-1", id.Subject)
	require.Equal(t, "ci", id.IssuerName)
	require.Equal(t, ti.URL(), id.Issuer)
	require.Equal(t, "default", id.Tenant)
	require.False(t, id.ExpiresAt.IsZero())
}

func TestVerify_AlgorithmsAndKeyTypes(t *testing.T) {
	for _, alg := range []string{"RS256", "PS256", "ES256", "EdDSA"} {
		t.Run(alg, func(t *testing.T) {
			ti := oidctest.NewTestIssuer()
			defer ti.Close()
			k := oidctest.NewTestKey("k-"+alg, alg)
			ti.SetKeys(k)
			v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
			_, err := v.Verify(context.Background(), ti.Sign(k, map[string]any{"sub": "a", "aud": aud}), oidcverify.UseAgent)
			require.NoError(t, err)
		})
	}
}

func TestVerify_Rejections(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	other := oidctest.NewTestIssuer()
	defer other.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(), Algorithms: []string{"RS256"}})
	k := ti.Key()
	now := time.Now()

	cases := map[string]struct {
		tok  string
		want string
	}{
		"wrong audience": {ti.Sign(k, map[string]any{"sub": "a", "aud": "https://other.example"}), "aud"},
		"no audience":    {ti.Sign(k, map[string]any{"sub": "a"}), "aud"},
		"expired": {ti.Sign(k, map[string]any{"sub": "a", "aud": aud,
			"iat": now.Add(-2 * time.Hour).Unix(), "exp": now.Add(-time.Hour).Unix()}), "expired"},
		"no exp":           {ti.Sign(k, map[string]any{"sub": "a", "aud": aud, "exp": nil}), "exp"},
		"not yet valid":    {ti.Sign(k, map[string]any{"sub": "a", "aud": aud, "nbf": now.Add(time.Hour).Unix()}), "not valid yet"},
		"issued in future": {ti.Sign(k, map[string]any{"sub": "a", "aud": aud, "iat": now.Add(time.Hour).Unix()}), "before issued"},
		"untrusted issuer": {other.Sign(other.Key(), map[string]any{"sub": "a", "aud": aud}), "not a trusted issuer"},
		// A token claiming the trusted iss but signed by a key the issuer
		// doesn't publish.
		"foreign key, same kid": {ti.Sign(oidctest.NewTestKey("k1", "RS256"), map[string]any{"sub": "a", "aud": aud}), "verification error"},
		"unknown kid":           {ti.Sign(oidctest.NewTestKey("nope", "RS256"), map[string]any{"sub": "a", "aud": aud}), "kid"},
		"alg not allowed":       {ti.Sign(oidctest.TestKey{Kid: "k1", Alg: "PS256", Signer: k.Signer}, map[string]any{"sub": "a", "aud": aud}), "signing method"},
		"garbage":               {"not.a.jwt", "malformed"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := v.Verify(context.Background(), c.tok, oidcverify.UseAgent)
			require.Error(t, err)
			require.Contains(t, err.Error(), c.want)
		})
	}
}

// hs256WithPublicKey forges the classic confusion token: HS256 with the
// issuer's RSA public key (as served in the JWKS) as the HMAC secret.
func TestVerify_RefusesAlgConfusionAndNone(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
	jwks, _ := json.Marshal(oidctest.JWKSOf(ti.Key()))

	claims := jwt.MapClaims{"iss": ti.URL(), "sub": "a", "aud": aud, "exp": time.Now().Add(time.Hour).Unix()}
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	hs.Header["kid"] = "k1"
	forged, err := hs.SignedString(jwks)
	require.NoError(t, err)
	_, err = v.Verify(context.Background(), forged, oidcverify.UseAgent)
	require.ErrorContains(t, err, "signing method")

	none := jwt.NewWithClaims(jwt.SigningMethodNone, claims)
	unsigned, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	_, err = v.Verify(context.Background(), unsigned, oidcverify.UseAgent)
	require.ErrorContains(t, err, "signing method")

	// An RS256 header over an EC key's signature: the key type must fit.
	ec := oidctest.NewTestKey("k-ec", "ES256")
	ti.SetKeys(ti.Key(), ec)
	mixed := oidctest.SignWith(oidctest.TestKey{Kid: "k-ec", Alg: "RS256", Signer: oidctest.NewTestKey("x", "RS256").Signer}, claims)
	_, err = v.Verify(context.Background(), mixed, oidcverify.UseAgent)
	require.Error(t, err)
}

func TestConfig_RefusesSymmetricAndNone(t *testing.T) {
	for _, alg := range []string{"HS256", "none", "RS1"} {
		_, err := oidcverify.Parse([]byte("issuers:\n  - issuer: https://a.example\n    audiences: [x]\n    algorithms: [" + alg + "]\n"))
		require.ErrorContains(t, err, "not allowed", alg)
	}
}

func TestVerify_KeyRotationAndUnknownKidRateLimit(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	now := time.Now()
	clock := func() time.Time { return now }
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()}, oidcverify.WithClock(clock), oidcverify.WithMinKeyRefetch(30*time.Second))

	old := ti.Key()
	sign := func(k oidctest.TestKey) string {
		return oidctest.SignWith(k, jwt.MapClaims{"iss": ti.URL(), "sub": "a", "aud": aud, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	}
	_, err := v.Verify(context.Background(), sign(old), oidcverify.UseAgent)
	require.NoError(t, err)
	require.EqualValues(t, 1, ti.JWKSFetches.Load())

	// Cached: no new fetch.
	_, err = v.Verify(context.Background(), sign(old), oidcverify.UseAgent)
	require.NoError(t, err)
	require.EqualValues(t, 1, ti.JWKSFetches.Load())

	// The issuer rotates to k2. A token with the new kid fetches again —
	// but only once the minimum refetch interval has passed.
	k2 := oidctest.NewTestKey("k2", "RS256")
	ti.SetKeys(k2)
	_, err = v.Verify(context.Background(), sign(k2), oidcverify.UseAgent)
	require.ErrorContains(t, err, "kid")
	require.EqualValues(t, 1, ti.JWKSFetches.Load(), "an unknown kid right after a fetch must not fetch again")

	now = now.Add(31 * time.Second)
	_, err = v.Verify(context.Background(), sign(k2), oidcverify.UseAgent)
	require.NoError(t, err)
	require.EqualValues(t, 2, ti.JWKSFetches.Load())

	// Made-up kids cannot hammer the issuer.
	for i := 0; i < 20; i++ {
		_, err = v.Verify(context.Background(), sign(oidctest.NewTestKey("junk", "RS256")), oidcverify.UseAgent)
		require.Error(t, err)
	}
	require.EqualValues(t, 2, ti.JWKSFetches.Load())

	// The old key is gone after rotation.
	_, err = v.Verify(context.Background(), sign(old), oidcverify.UseAgent)
	require.Error(t, err)
}

func TestVerify_RefreshIntervalAndStaleKeysOnOutage(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	now := time.Now()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(), RefreshInterval: time.Hour},
		oidcverify.WithClock(func() time.Time { return now }))
	tok := func() string {
		return oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": ti.URL(), "sub": "a", "aud": aud, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	}
	_, err := v.Verify(context.Background(), tok(), oidcverify.UseAgent)
	require.NoError(t, err)
	now = now.Add(2 * time.Hour)
	_, err = v.Verify(context.Background(), tok(), oidcverify.UseAgent)
	require.NoError(t, err)
	require.EqualValues(t, 2, ti.JWKSFetches.Load(), "keys older than refresh_interval are fetched again")

	// The issuer goes down: the cached keys keep working.
	t2 := oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": ti.URL(), "sub": "a", "aud": aud, "iat": now.Unix(), "exp": now.Add(5 * time.Hour).Unix()})
	ti.Close()
	now = now.Add(2 * time.Hour)
	_, err = v.Verify(context.Background(), t2, oidcverify.UseAgent)
	require.NoError(t, err)
}

func TestVerify_TokenWithoutKid(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	k := ti.Key()
	noKid := oidctest.TestKey{Alg: "RS256", Signer: k.Signer}
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
	_, err := v.Verify(context.Background(), ti.Sign(noKid, map[string]any{"sub": "a", "aud": aud}), oidcverify.UseAgent)
	require.NoError(t, err, "one RSA key: a token without kid uses it")

	ti.SetKeys(k, oidctest.NewTestKey("k2", "RS256"))
	v2 := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
	_, err = v2.Verify(context.Background(), ti.Sign(noKid, map[string]any{"sub": "a", "aud": aud}), oidcverify.UseAgent)
	require.ErrorContains(t, err, "no kid")
}

func TestVerify_StaticJWKSURIAndFile(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	// An issuer string that isn't a URL (as SPIRE may use) with keys from
	// an explicit jwks_uri.
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: "spiffe-issuer", JWKSURI: ti.URL() + "/jwks"})
	tok := oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": "spiffe-issuer", "sub": "spiffe://example.org/agent", "aud": aud, "exp": time.Now().Add(time.Minute).Unix()})
	id, err := v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.NoError(t, err)
	require.Equal(t, "spiffe://example.org/agent", id.ID)

	dir := t.TempDir()
	path := filepath.Join(dir, "jwks.json")
	b, _ := json.Marshal(oidctest.JWKSOf(ti.Key()))
	require.NoError(t, os.WriteFile(path, b, 0o600))
	v = newVerifier(t, oidcverify.IssuerConfig{Issuer: "spiffe-issuer", JWKSFile: path})
	_, err = v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.NoError(t, err)
}

func TestVerify_DiscoveryIssuerMismatch(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	// Configured with a trailing path: discovery returns a different issuer.
	iss := ti.URL() + "/"
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: iss})
	tok := oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": iss, "sub": "a", "aud": aud, "exp": time.Now().Add(time.Minute).Unix()})
	_, err := v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.ErrorContains(t, err, "discovery: document names issuer")
}

func TestVerify_ClaimMappingAndRequire(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	gh := oidcverify.IssuerConfig{
		Issuer:      ti.URL(),
		Actor:       "github:{repository}:{workflow}",
		PolicyScope: "ci_deployer",
		Tenant:      "{repository_owner}",
		Require: map[string]oidcverify.StringList{
			"repository_owner": {"acme"},
			"ref":              {"refs/heads/main", "refs/tags/v*"},
		},
	}
	v := newVerifier(t, gh)
	claims := map[string]any{"sub": "repo:acme/deploy:ref:refs/heads/main", "aud": aud,
		"repository": "acme/deploy", "repository_owner": "acme", "workflow": "release", "ref": "refs/heads/main",
		"repository_id": 123456789.0}
	id, err := v.Verify(context.Background(), ti.Sign(ti.Key(), claims), oidcverify.UseAgent)
	require.NoError(t, err)
	require.Equal(t, "github:acme/deploy:release", id.ID)
	require.Equal(t, "ci_deployer", id.PolicyScope)
	require.Equal(t, "acme", id.Tenant)
	require.Equal(t, "acme/deploy", id.Claims["repository"])

	claims["ref"] = "refs/tags/v1.2.0"
	_, err = v.Verify(context.Background(), ti.Sign(ti.Key(), claims), oidcverify.UseAgent)
	require.NoError(t, err, "wildcard require")

	claims["ref"] = "refs/heads/feature"
	_, err = v.Verify(context.Background(), ti.Sign(ti.Key(), claims), oidcverify.UseAgent)
	require.ErrorContains(t, err, `claim "ref"`)

	claims["ref"] = "refs/heads/main"
	claims["repository_owner"] = "evil"
	_, err = v.Verify(context.Background(), ti.Sign(ti.Key(), claims), oidcverify.UseAgent)
	require.ErrorContains(t, err, "repository_owner")

	claims["repository_owner"] = "acme"
	delete(claims, "workflow")
	_, err = v.Verify(context.Background(), ti.Sign(ti.Key(), claims), oidcverify.UseAgent)
	require.ErrorContains(t, err, `claim "workflow" is missing`)

	// A numeric claim renders as an integer, and nested claims work, also
	// under a claim whose name has dots in it (Kubernetes).
	v = newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(), Actor: "{repository_id}/{kubernetes.io.namespace}/{kubernetes.io.serviceaccount.name}"})
	id, err = v.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "x", "aud": aud, "repository_id": 123456789.0,
		"kubernetes.io": map[string]any{"namespace": "agents", "serviceaccount": map[string]any{"name": "billing"}}}), oidcverify.UseAgent)
	require.NoError(t, err)
	require.Equal(t, "123456789/agents/billing", id.ID)
}

func TestVerify_KubernetesAndSPIFFEShapes(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	k8s := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(),
		Require: map[string]oidcverify.StringList{"sub": {"system:serviceaccount:agents:*"}}})
	id, err := k8s.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "system:serviceaccount:agents:billing", "aud": []string{aud, "https://kubernetes.default.svc"}}), oidcverify.UseAgent)
	require.NoError(t, err)
	require.Equal(t, "system:serviceaccount:agents:billing", id.ID)
	_, err = k8s.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "system:serviceaccount:kube-system:default", "aud": aud}), oidcverify.UseAgent)
	require.Error(t, err)

	spiffe := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(),
		Require: map[string]oidcverify.StringList{"sub": {"spiffe://example.org/*"}}})
	_, err = spiffe.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "spiffe://example.org/ns/agents/sa/billing", "aud": aud}), oidcverify.UseAgent)
	require.NoError(t, err)
	_, err = spiffe.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "spiffe://evil.org/x", "aud": aud}), oidcverify.UseAgent)
	require.Error(t, err)
}

func TestVerify_UseRestriction(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()}) // default use: agent
	tok := ti.Sign(ti.Key(), map[string]any{"sub": "a", "aud": aud})
	_, err := v.Verify(context.Background(), tok, oidcverify.UseUser)
	require.ErrorContains(t, err, "not trusted for user tokens")

	v = newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(), Use: []string{"user"}, User: "{email}"})
	_, err = v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.ErrorContains(t, err, "not trusted for agent tokens")
	id, err := v.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "u1", "email": "ann@acme.test", "aud": aud}), oidcverify.UseUser)
	require.NoError(t, err)
	require.Equal(t, "ann@acme.test", id.ID)
}

func TestVerify_ActChain(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL(), Use: []string{"user"}})
	id, err := v.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "ann", "aud": aud,
		"act": map[string]any{"sub": "sub-agent", "act": map[string]any{"sub": "planner", "iss": "https://agents.example"}}}), oidcverify.UseUser)
	require.NoError(t, err)
	require.Equal(t, []oidcverify.Actor{{Subject: "planner", Issuer: "https://agents.example"}, {Subject: "sub-agent"}}, id.Act)

	_, err = v.Verify(context.Background(), ti.Sign(ti.Key(), map[string]any{"sub": "ann", "aud": aud, "act": "planner"}), oidcverify.UseUser)
	require.ErrorContains(t, err, "act claim")
}

func TestVerify_RejectsCritAndOversize(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": ti.URL(), "sub": "a", "aud": aud, "exp": time.Now().Add(time.Minute).Unix()})
	tok.Header["kid"] = "k1"
	tok.Header["crit"] = []string{"exp"}
	s, err := tok.SignedString(ti.Key().Signer)
	require.NoError(t, err)
	_, err = v.Verify(context.Background(), s, oidcverify.UseAgent)
	require.ErrorContains(t, err, "crit")

	big := ti.Sign(ti.Key(), map[string]any{"sub": "a", "aud": aud, "pad": strings.Repeat("x", oidcverify.MaxTokenBytes)})
	_, err = v.Verify(context.Background(), big, oidcverify.UseAgent)
	require.ErrorContains(t, err, "larger than")
	require.False(t, v.Handles(big))
}

func TestHandles(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: ti.URL()})
	require.True(t, v.Handles(ti.Sign(ti.Key(), map[string]any{"sub": "a"})))
	other := oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": "https://lelu.engine", "sub": "a"})
	require.False(t, v.Handles(other))
	require.False(t, v.Handles("junk"))
}

func TestConfig_Validation(t *testing.T) {
	bad := map[string]string{
		"no audiences":     "issuers:\n  - issuer: https://a.example\n",
		"http issuer":      "issuers:\n  - issuer: http://a.example\n    audiences: [x]\n",
		"http jwks":        "issuers:\n  - issuer: a\n    jwks_uri: http://a.example/jwks\n    audiences: [x]\n",
		"both key sources": "issuers:\n  - issuer: a\n    jwks_uri: https://a.example/jwks\n    jwks_file: /x\n    audiences: [x]\n",
		"bad use":          "issuers:\n  - issuer: https://a.example\n    audiences: [x]\n    use: [admin]\n",
		"bad template":     "issuers:\n  - issuer: https://a.example\n    audiences: [x]\n    actor: \"{sub\"\n",
		"unknown field":    "issuers:\n  - issuer: https://a.example\n    audience: x\n",
		"duplicate":        "issuers:\n  - issuer: https://a.example\n    audiences: [x]\n  - issuer: https://a.example\n    audiences: [y]\n",
		"skew too big":     "issuers:\n  - issuer: https://a.example\n    audiences: [x]\n    clock_skew: 1h\n",
		"empty":            "issuers: []\n",
	}
	for name, doc := range bad {
		_, err := oidcverify.Parse([]byte(doc))
		require.Error(t, err, name)
	}
	cfg, err := oidcverify.Parse([]byte(`{"issuers":[{"issuer":"http://127.0.0.1:9999","audiences":["x"],"require":{"sub":"a*"},"clock_skew":"10s"}]}`))
	require.NoError(t, err, "JSON, loopback http, scalar require")
	require.Equal(t, 10*time.Second, cfg.Issuers[0].ClockSkew)
	require.Equal(t, []string{"agent"}, cfg.Issuers[0].Use)
}

func TestFromEnv(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	cfg, err := oidcverify.FromEnv(get)
	require.NoError(t, err)
	require.Nil(t, cfg)

	path := filepath.Join(t.TempDir(), "issuers.yaml")
	require.NoError(t, os.WriteFile(path, []byte("issuers:\n  - issuer: https://a.example\n    audiences: [x]\n"), 0o600))
	env[oidcverify.EnvIssuersFile] = path
	env[oidcverify.EnvIssuers] = "issuers:\n  - issuer: https://b.example\n    audiences: [y]\n    use: [user]\n"
	cfg, err = oidcverify.FromEnv(get)
	require.NoError(t, err)
	require.Len(t, cfg.Issuers, 2)

	env[oidcverify.EnvIssuers] = "issuers:\n  - issuer: https://a.example\n    audiences: [y]\n"
	_, err = oidcverify.FromEnv(get)
	require.ErrorContains(t, err, "listed twice")
}

func TestJWKS_RejectsWeakAndPrivateKeys(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	defer ti.Close()
	jwks := oidctest.JWKSOf(ti.Key())
	keys := jwks["keys"].([]map[string]any)
	keys[0]["d"] = base64.RawURLEncoding.EncodeToString([]byte("secret"))
	path := filepath.Join(t.TempDir(), "jwks.json")
	b, _ := json.Marshal(jwks)
	require.NoError(t, os.WriteFile(path, b, 0o600))
	v := newVerifier(t, oidcverify.IssuerConfig{Issuer: "x", JWKSFile: path})
	tok := oidctest.SignWith(ti.Key(), jwt.MapClaims{"iss": "x", "sub": "a", "aud": aud, "exp": time.Now().Add(time.Minute).Unix()})
	_, err := v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.ErrorContains(t, err, "private key")

	// An enc key is skipped; with nothing else, the set is unusable.
	delete(keys[0], "d")
	keys[0]["use"] = "enc"
	b, _ = json.Marshal(jwks)
	require.NoError(t, os.WriteFile(path, b, 0o600))
	v = newVerifier(t, oidcverify.IssuerConfig{Issuer: "x", JWKSFile: path})
	_, err = v.Verify(context.Background(), tok, oidcverify.UseAgent)
	require.ErrorContains(t, err, "no usable")
}

func TestWarm(t *testing.T) {
	ti := oidctest.NewTestIssuer()
	v := newVerifier(t, oidcverify.IssuerConfig{Name: "ok", Issuer: ti.URL()})
	require.Empty(t, v.Warm(context.Background()))
	require.EqualValues(t, 1, ti.JWKSFetches.Load())
	ti.Close()
	v = newVerifier(t, oidcverify.IssuerConfig{Name: "down", Issuer: ti.URL()})
	errs := v.Warm(context.Background())
	require.Contains(t, errs, "down")
}
