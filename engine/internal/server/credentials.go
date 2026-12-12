package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const minCredentialSecretLen = 16

const (
	// ScryptDigestPrefix identifies a salted, slow scrypt digest in
	// LELU_REVIEWER_KEY_HASHES:
	//   name:scrypt$<N>$<r>$<p>$<salt>$<hash>
	// where <salt> and <hash> are unpadded base64url (RFC 4648 §5,
	// base64.RawURLEncoding).
	ScryptDigestPrefix = "scrypt$"

	// Default scrypt parameters for HashReviewerKeyScrypt.
	// N=32768, r=8, p=1 uses 32 MiB RAM per derivation.
	DefaultScryptN       = 32768
	DefaultScryptR       = 8
	DefaultScryptP       = 1
	DefaultScryptSaltLen = 16
	DefaultScryptKeyLen  = 32

	// Parameter bounds enforced BEFORE invoking scrypt.Key to reject weak
	// parameters and prevent memory/CPU DoS from malformed or excessive values.
	minScryptN           = 16384   // 2^14
	maxScryptN           = 1 << 20 // 2^20
	minScryptR           = 1
	maxScryptR           = 64
	minScryptP           = 1
	maxScryptP           = 16
	maxScryptMemoryBytes = 128 << 20 // 128 MiB cap on 128 * N * r
	maxScryptWorkFactor  = 1 << 22   // cap on N * r * p
	minScryptSaltLen     = 16
	maxScryptSaltLen     = 64
	minScryptKeyLen      = 32
	maxScryptKeyLen      = 64
)

// ScryptDigest holds parsed, validated scrypt parameters, salt, and derived
// hash for a hashed reviewer credential.
type ScryptDigest struct {
	N    int
	R    int
	P    int
	Salt []byte
	Hash []byte
}

// ValidateScryptParams checks scrypt cost parameters and salt/hash lengths
// before any expensive key derivation runs.
func ValidateScryptParams(n, r, p, saltLen, keyLen int) error {
	if n < minScryptN || n > maxScryptN || (n&(n-1)) != 0 {
		return fmt.Errorf("scrypt N must be a power of 2 between %d and %d", minScryptN, maxScryptN)
	}
	if r < minScryptR || r > maxScryptR {
		return fmt.Errorf("scrypt r must be between %d and %d", minScryptR, maxScryptR)
	}
	if p < minScryptP || p > maxScryptP {
		return fmt.Errorf("scrypt p must be between %d and %d", minScryptP, maxScryptP)
	}
	if uint64(128)*uint64(n)*uint64(r) > maxScryptMemoryBytes {
		return fmt.Errorf("scrypt memory cost (128*N*r) exceeds maximum of %d bytes", maxScryptMemoryBytes)
	}
	if uint64(n)*uint64(r)*uint64(p) > maxScryptWorkFactor {
		return fmt.Errorf("scrypt work factor (N*r*p) exceeds maximum of %d", maxScryptWorkFactor)
	}
	if saltLen < minScryptSaltLen || saltLen > maxScryptSaltLen {
		return fmt.Errorf("scrypt salt length must be between %d and %d bytes", minScryptSaltLen, maxScryptSaltLen)
	}
	if keyLen < minScryptKeyLen || keyLen > maxScryptKeyLen {
		return fmt.Errorf("scrypt hash length must be between %d and %d bytes", minScryptKeyLen, maxScryptKeyLen)
	}
	return nil
}

// ParseScryptDigest parses and validates a versioned scrypt digest of the form:
//
//	scrypt$<N>$<r>$<p>$<base64url-salt>$<base64url-hash>
//
// Salt and hash use unpadded base64url (base64.RawURLEncoding). Errors never
// echo the raw digest.
func ParseScryptDigest(raw string) (*ScryptDigest, error) {
	parts := strings.Split(raw, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return nil, fmt.Errorf("malformed scrypt digest (expected scrypt$N$r$p$salt$hash)")
	}
	n, err := parseStrictPositiveInt(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid scrypt N parameter")
	}
	r, err := parseStrictPositiveInt(parts[2])
	if err != nil {
		return nil, fmt.Errorf("invalid scrypt r parameter")
	}
	p, err := parseStrictPositiveInt(parts[3])
	if err != nil {
		return nil, fmt.Errorf("invalid scrypt p parameter")
	}
	salt, err := base64.RawURLEncoding.Strict().DecodeString(parts[4])
	if err != nil {
		return nil, fmt.Errorf("invalid base64url scrypt salt")
	}
	hash, err := base64.RawURLEncoding.Strict().DecodeString(parts[5])
	if err != nil {
		return nil, fmt.Errorf("invalid base64url scrypt hash")
	}
	if err := ValidateScryptParams(n, r, p, len(salt), len(hash)); err != nil {
		return nil, err
	}
	return &ScryptDigest{
		N:    n,
		R:    r,
		P:    p,
		Salt: salt,
		Hash: hash,
	}, nil
}

func parseStrictPositiveInt(s string) (int, error) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, fmt.Errorf("not a canonical positive integer")
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 || strconv.Itoa(v) != s {
		return 0, fmt.Errorf("not a canonical positive integer")
	}
	return v, nil
}

// String encodes the digest as scrypt$N$r$p$<base64url-salt>$<base64url-hash>.
func (d *ScryptDigest) String() string {
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s",
		d.N, d.R, d.P,
		base64.RawURLEncoding.EncodeToString(d.Salt),
		base64.RawURLEncoding.EncodeToString(d.Hash),
	)
}

// Matches reports whether presented matches this scrypt digest using
// constant-time comparison. Parameters are re-validated before derivation.
func (d *ScryptDigest) Matches(presented string) bool {
	if d == nil {
		return false
	}
	if err := ValidateScryptParams(d.N, d.R, d.P, len(d.Salt), len(d.Hash)); err != nil {
		return false
	}
	derived, err := scrypt.Key([]byte(presented), d.Salt, d.N, d.R, d.P, len(d.Hash))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, d.Hash) == 1
}

// HashReviewerKeyScrypt generates a random 16-byte salt and derives a versioned
// scrypt digest (scrypt$N$r$p$<base64url-salt>$<base64url-hash>) for use in
// LELU_REVIEWER_KEY_HASHES.
func HashReviewerKeyScrypt(secret string) (string, error) {
	if len(secret) < minCredentialSecretLen {
		return "", fmt.Errorf("reviewer secret must be at least %d characters", minCredentialSecretLen)
	}
	salt := make([]byte, DefaultScryptSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate scrypt salt: %w", err)
	}
	hash, err := scrypt.Key([]byte(secret), salt, DefaultScryptN, DefaultScryptR, DefaultScryptP, DefaultScryptKeyLen)
	if err != nil {
		return "", fmt.Errorf("derive scrypt digest: %w", err)
	}
	return (&ScryptDigest{
		N:    DefaultScryptN,
		R:    DefaultScryptR,
		P:    DefaultScryptP,
		Salt: salt,
		Hash: hash,
	}).String(), nil
}

// CredentialEntry is a named static credential for agent or reviewer classes.
//
// A reviewer entry from LELU_REVIEWER_KEY_HASHES has no Secret, only
// SecretScrypt or SecretSHA256: the engine then never holds the reviewer secret
// itself, so whoever can read its environment or files (on a laptop, the agent
// it guards) learns a digest that approves nothing.
type CredentialEntry struct {
	Name         string        `json:"name"`
	Secret       string        `json:"secret"`
	SecretSHA256 []byte        `json:"-"`
	SecretScrypt *ScryptDigest `json:"-"`
}

// matches reports whether presented is this entry's secret, in constant time
// for a given entry.
func (e CredentialEntry) matches(presented string) bool {
	if e.SecretScrypt != nil {
		return e.SecretScrypt.Matches(presented)
	}
	if e.SecretSHA256 != nil {
		sum := sha256.Sum256([]byte(presented))
		return subtle.ConstantTimeCompare(sum[:], e.SecretSHA256) == 1
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(e.Secret)) == 1
}

// digest is the entry's secret as a SHA-256 digest, for fast collision checks
// across plaintext and legacy SHA-256 entries. Returns nil for scrypt entries.
func (e CredentialEntry) digest() []byte {
	if e.SecretScrypt != nil {
		return nil
	}
	if e.SecretSHA256 != nil {
		return e.SecretSHA256
	}
	sum := sha256.Sum256([]byte(e.Secret))
	return sum[:]
}

// CredentialConfig holds parsed, validated role-separated credentials.
type CredentialConfig struct {
	Agents       []CredentialEntry `json:"agents"`
	Reviewers    []CredentialEntry `json:"reviewers"`
	ProxyKeys    []CredentialEntry `json:"proxy_keys,omitempty"`
	AdminKey     string            `json:"admin_key"`
	LegacyAPIKey string            `json:"-"`
	StrictAuth   bool              `json:"-"`
	PlatformURL  string            `json:"-"`
	DevInsecure  bool              `json:"-"`
}

// HasRoleKeys reports whether any of the role-separated credentials are set.
func (c *CredentialConfig) HasRoleKeys() bool {
	return len(c.Agents) > 0 || len(c.Reviewers) > 0 || len(c.ProxyKeys) > 0 || c.AdminKey != ""
}

// HasAnyAuth reports whether any authentication mechanism is configured.
func (c *CredentialConfig) HasAnyAuth() bool {
	return c.HasRoleKeys() || c.LegacyAPIKey != "" || c.PlatformURL != ""
}

// CredentialStore performs constant-time credential resolution across roles.
type CredentialStore struct {
	agents    []CredentialEntry
	reviewers []CredentialEntry
	proxyKeys []CredentialEntry
	adminKey  string
}

// NewCredentialStore builds a CredentialStore from a validated CredentialConfig.
func NewCredentialStore(cfg *CredentialConfig) *CredentialStore {
	if cfg == nil {
		return nil
	}
	agents := make([]CredentialEntry, len(cfg.Agents))
	copy(agents, cfg.Agents)
	sort.Slice(agents, func(i, j int) bool { return agents[i].Name < agents[j].Name })

	reviewers := make([]CredentialEntry, len(cfg.Reviewers))
	copy(reviewers, cfg.Reviewers)
	sort.Slice(reviewers, func(i, j int) bool { return reviewers[i].Name < reviewers[j].Name })

	proxyKeys := make([]CredentialEntry, len(cfg.ProxyKeys))
	copy(proxyKeys, cfg.ProxyKeys)
	sort.Slice(proxyKeys, func(i, j int) bool { return proxyKeys[i].Name < proxyKeys[j].Name })

	return &CredentialStore{
		agents:    agents,
		reviewers: reviewers,
		proxyKeys: proxyKeys,
		adminKey:  cfg.AdminKey,
	}
}

// Resolve matches presented against all configured role-separated credentials
// using constant-time comparison across every entry. Fast credentials (agents,
// proxy keys, admin key, plaintext and legacy SHA-256 reviewers) are evaluated
// first with no early return; scrypt reviewers are only evaluated when no fast
// credential matched, also with no early return across scrypt entries.
func (s *CredentialStore) Resolve(presented string) (Principal, bool) {
	if s == nil || presented == "" {
		return Principal{}, false
	}
	var out Principal
	var found bool

	for _, a := range s.agents {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(a.Secret)) == 1 {
			out = Principal{
				Class:          ClassAgent,
				CredentialName: a.Name,
				CredentialID:   credentialID("agent", a.Secret),
			}
			found = true
		}
	}
	for _, r := range s.reviewers {
		if r.SecretScrypt != nil {
			continue
		}
		if r.matches(presented) {
			out = Principal{
				Class:          ClassReviewer,
				CredentialName: r.Name,
				// presented equals the secret here; a hashed entry has no
				// Secret to derive the ID from.
				CredentialID: credentialID("reviewer", presented),
			}
			found = true
		}
	}
	for _, pk := range s.proxyKeys {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(pk.Secret)) == 1 {
			out = Principal{
				Class:          ClassProxy,
				CredentialName: pk.Name,
				CredentialID:   credentialID("proxy", pk.Secret),
			}
			found = true
		}
	}
	if s.adminKey != "" {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(s.adminKey)) == 1 {
			out = Principal{
				Class:            ClassAdmin,
				CredentialName:   "admin",
				IsStaticAdminKey: true,
				CredentialID:     credentialID("admin", s.adminKey),
			}
			found = true
		}
	}
	if found {
		return out, true
	}
	for _, r := range s.reviewers {
		if r.SecretScrypt == nil {
			continue
		}
		if r.SecretScrypt.Matches(presented) {
			out = Principal{
				Class:          ClassReviewer,
				CredentialName: r.Name,
				CredentialID:   credentialID("reviewer", presented),
			}
			found = true
		}
	}
	return out, found
}

// ResolveReviewer matches presented only against configured reviewer secrets.
func (s *CredentialStore) ResolveReviewer(presented string) (string, bool) {
	if s == nil || presented == "" {
		return "", false
	}
	name := ""
	found := false
	for _, r := range s.reviewers {
		if r.SecretScrypt != nil {
			continue
		}
		if r.matches(presented) {
			name = r.Name
			found = true
		}
	}
	if found {
		return name, true
	}
	for _, r := range s.reviewers {
		if r.SecretScrypt == nil {
			continue
		}
		if r.SecretScrypt.Matches(presented) {
			name = r.Name
			found = true
		}
	}
	return name, found
}

// AgentNames returns the configured agent credential names (never secrets).
func (s *CredentialStore) AgentNames() []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s.agents))
	for i, a := range s.agents {
		out[i] = a.Name
	}
	return out
}

// ReviewerNames returns the configured reviewer credential names (never secrets).
func (s *CredentialStore) ReviewerNames() []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s.reviewers))
	for i, r := range s.reviewers {
		out[i] = r.Name
	}
	return out
}

// HasAdmin reports whether a role-separated admin key is configured.
func (s *CredentialStore) HasAdmin() bool {
	return s != nil && s.adminKey != ""
}

// CredentialFingerprint returns a non-secret 8-hex-char SHA-256 prefix for
// safe logging and diagnostics.
func CredentialFingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:4])
}

// ParseCredentialConfig parses and validates role-separated and legacy
// credential environment variables. Never includes secret values in errors.
func ParseCredentialConfig(getenv func(string) string, isProd bool) (*CredentialConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	strictRaw := strings.TrimSpace(getenv("LELU_STRICT_AUTH"))
	var strictAuth bool
	switch strings.ToLower(strictRaw) {
	case "", "false":
		strictAuth = false
	case "true":
		strictAuth = true
	default:
		return nil, fmt.Errorf("invalid LELU_STRICT_AUTH=%q (expected true or false)", strictRaw)
	}

	devInsecure := strings.EqualFold(strings.TrimSpace(getenv("LELU_DEV_INSECURE")), "true")
	if isProd && devInsecure {
		return nil, fmt.Errorf("LELU_DEV_INSECURE=true is forbidden in production")
	}

	agents, err := parseNamedCredentialList("LELU_AGENT_KEYS", getenv("LELU_AGENT_KEYS"))
	if err != nil {
		return nil, err
	}
	proxyKeys, err := parseNamedCredentialList("LELU_PROXY_KEYS", getenv("LELU_PROXY_KEYS"))
	if err != nil {
		return nil, err
	}
	reviewers, err := parseNamedCredentialList("LELU_REVIEWER_KEYS", getenv("LELU_REVIEWER_KEYS"))
	if err != nil {
		return nil, err
	}
	hashedReviewers, err := parseReviewerKeyHashes(getenv("LELU_REVIEWER_KEY_HASHES"))
	if err != nil {
		return nil, err
	}
	for _, h := range hashedReviewers {
		for _, r := range reviewers {
			if r.Name == h.Name {
				return nil, fmt.Errorf("reviewer %q is in both LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES", h.Name)
			}
		}
	}
	reviewers = append(reviewers, hashedReviewers...)

	adminKey := strings.TrimSpace(getenv("LELU_ADMIN_KEY"))
	if adminKey != "" {
		if adminKey == "change-me-in-production" {
			return nil, fmt.Errorf("LELU_ADMIN_KEY must not use placeholder value")
		}
		if len(adminKey) < minCredentialSecretLen {
			return nil, fmt.Errorf("LELU_ADMIN_KEY secret must be at least %d characters", minCredentialSecretLen)
		}
	}

	legacyAPIKey := strings.TrimSpace(getenv("API_KEY"))
	if isProd && legacyAPIKey == "change-me-in-production" {
		return nil, fmt.Errorf("API_KEY must be explicitly set to a strong secret in production")
	}

	platformURL := strings.TrimSpace(getenv("PLATFORM_URL"))

	cfg := &CredentialConfig{
		Agents:       agents,
		Reviewers:    reviewers,
		ProxyKeys:    proxyKeys,
		AdminKey:     adminKey,
		LegacyAPIKey: legacyAPIKey,
		StrictAuth:   strictAuth,
		PlatformURL:  platformURL,
		DevInsecure:  devInsecure,
	}

	if err := validateNoSecretCollisions(cfg); err != nil {
		return nil, err
	}

	if strictAuth {
		if cfg.AdminKey == "" {
			return nil, fmt.Errorf("LELU_ADMIN_KEY is required when LELU_STRICT_AUTH=true")
		}
		if len(cfg.Reviewers) == 0 {
			return nil, fmt.Errorf("LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES is required when LELU_STRICT_AUTH=true")
		}
		if len(cfg.Agents) == 0 && cfg.PlatformURL == "" {
			return nil, fmt.Errorf("LELU_AGENT_KEYS or PLATFORM_URL is required when LELU_STRICT_AUTH=true")
		}
	} else if isProd {
		if !cfg.HasAnyAuth() {
			return nil, fmt.Errorf("API_KEY, PLATFORM_URL, or role-separated credentials must be explicitly set in production")
		}
	}

	return cfg, nil
}

func parseNamedCredentialList(envName, raw string) ([]CredentialEntry, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]CredentialEntry, 0, len(parts))
	seenNames := make(map[string]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("%s contains an empty entry", envName)
		}
		name, secret, ok := strings.Cut(part, ":")
		name = strings.TrimSpace(name)
		secret = strings.TrimSpace(secret)
		if !ok || name == "" || secret == "" {
			return nil, fmt.Errorf("%s contains a malformed entry (expected name:secret)", envName)
		}
		if seenNames[name] {
			return nil, fmt.Errorf("%s contains duplicate credential name %q", envName, name)
		}
		if len(secret) < minCredentialSecretLen {
			return nil, fmt.Errorf("%s credential %q secret must be at least %d characters", envName, name, minCredentialSecretLen)
		}
		seenNames[name] = true
		out = append(out, CredentialEntry{Name: name, Secret: secret})
	}
	return out, nil
}

// parseReviewerKeyHashes parses LELU_REVIEWER_KEY_HASHES: comma-separated
// name:<digest> pairs. Supported digest formats:
//   - scrypt$<N>$<r>$<p>$<base64url-salt>$<base64url-hash> (recommended, salted & slow)
//   - <64-char hex SHA-256> (legacy format, preserved for backward compatibility)
//
// The reviewer still presents the secret itself; the engine only keeps its digest.
func parseReviewerKeyHashes(raw string) ([]CredentialEntry, error) {
	const envName = "LELU_REVIEWER_KEY_HASHES"
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]CredentialEntry, 0, len(parts))
	seenNames := make(map[string]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("%s contains an empty entry", envName)
		}
		name, digestRaw, ok := strings.Cut(part, ":")
		name = strings.TrimSpace(name)
		digestRaw = strings.TrimSpace(digestRaw)
		if !ok || name == "" || digestRaw == "" {
			return nil, fmt.Errorf("%s contains a malformed entry (expected name:digest)", envName)
		}
		if seenNames[name] {
			return nil, fmt.Errorf("%s contains duplicate credential name %q", envName, name)
		}
		if strings.HasPrefix(digestRaw, ScryptDigestPrefix) {
			sd, err := ParseScryptDigest(digestRaw)
			if err != nil {
				return nil, fmt.Errorf("%s credential %q has invalid scrypt digest: %w", envName, name, err)
			}
			seenNames[name] = true
			out = append(out, CredentialEntry{Name: name, SecretScrypt: sd})
			continue
		}
		digest, err := hex.DecodeString(digestRaw)
		if err != nil || len(digest) != sha256.Size {
			return nil, fmt.Errorf("%s credential %q must be a scrypt$N$r$p$salt$hash digest or a 64-character hex SHA-256 digest", envName, name)
		}
		seenNames[name] = true
		out = append(out, CredentialEntry{Name: name, SecretSHA256: digest})
	}
	return out, nil
}

func validateNoSecretCollisions(cfg *CredentialConfig) error {
	// Plaintext and legacy SHA-256 entries are compared by SHA-256 digest;
	// scrypt entries are checked against every plaintext secret and against
	// identical scrypt digests.
	type labeledSecret struct {
		label  string
		digest []byte
	}
	type labeledPlaintext struct {
		label  string
		secret string
	}
	type labeledScrypt struct {
		label  string
		digest *ScryptDigest
	}
	var all []labeledSecret
	var plaintexts []labeledPlaintext
	var scrypts []labeledScrypt

	add := func(label string, e CredentialEntry) {
		if e.SecretScrypt != nil {
			scrypts = append(scrypts, labeledScrypt{label: label, digest: e.SecretScrypt})
			return
		}
		if e.Secret != "" {
			plaintexts = append(plaintexts, labeledPlaintext{label: label, secret: e.Secret})
		}
		if e.Secret != "" || e.SecretSHA256 != nil {
			all = append(all, labeledSecret{label: label, digest: e.digest()})
		}
	}

	for _, a := range cfg.Agents {
		add("agent:"+a.Name, a)
	}
	for _, r := range cfg.Reviewers {
		add("reviewer:"+r.Name, r)
	}
	for _, pk := range cfg.ProxyKeys {
		add("proxy:"+pk.Name, pk)
	}
	add("admin", CredentialEntry{Secret: cfg.AdminKey})
	if cfg.HasRoleKeys() {
		add("legacy:API_KEY", CredentialEntry{Secret: cfg.LegacyAPIKey})
	}

	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if subtle.ConstantTimeCompare(all[i].digest, all[j].digest) == 1 {
				return fmt.Errorf("duplicate credential secret detected between %s and %s — secrets must be unique across and within classes", all[i].label, all[j].label)
			}
		}
	}
	for i := 0; i < len(scrypts); i++ {
		for j := i + 1; j < len(scrypts); j++ {
			a, b := scrypts[i].digest, scrypts[j].digest
			if a.N == b.N && a.R == b.R && a.P == b.P &&
				subtle.ConstantTimeCompare(a.Salt, b.Salt) == 1 &&
				subtle.ConstantTimeCompare(a.Hash, b.Hash) == 1 {
				return fmt.Errorf("duplicate credential secret detected between %s and %s — secrets must be unique across and within classes", scrypts[i].label, scrypts[j].label)
			}
		}
		for _, pt := range plaintexts {
			if scrypts[i].digest.Matches(pt.secret) {
				return fmt.Errorf("duplicate credential secret detected between %s and %s — secrets must be unique across and within classes", pt.label, scrypts[i].label)
			}
		}
	}
	return nil
}

// LoadOrGenerateDevCredentialsWithFallback loads or generates dev credentials.
// If explicitStateDir is set, only that directory is used. Otherwise it tries
// filepath.Dir(rsaKeyPath) first, and if that directory is not writable (e.g.
// /var/lib/lelu for a non-root developer), falls back to a user-writable config
// directory (os.UserConfigDir()/lelu, then ~/.lelu).
func LoadOrGenerateDevCredentialsWithFallback(explicitStateDir, rsaKeyPath string) (*CredentialConfig, string, bool, error) {
	if explicitStateDir != "" {
		cfg, gen, err := LoadOrGenerateDevCredentials(explicitStateDir)
		return cfg, explicitStateDir, gen, err
	}

	var candidates []string
	if dir := filepath.Dir(rsaKeyPath); dir != "" && dir != "." {
		candidates = append(candidates, dir)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		candidates = append(candidates, filepath.Join(cfgDir, "lelu"))
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		candidates = append(candidates, filepath.Join(homeDir, ".lelu"))
	}

	var lastErr error
	for _, dir := range candidates {
		cfg, gen, err := LoadOrGenerateDevCredentials(dir)
		if err == nil {
			return cfg, dir, gen, nil
		}
		lastErr = err
	}
	return nil, "", false, lastErr
}

// LoadOrGenerateDevCredentials loads persisted dev credentials from
// <stateDir>/credentials.json, or generates and atomically persists new
// role-separated credentials on first boot (0700 dir, 0600 file).
// Rejects symlinked files and handles concurrent first-boot races safely.
func LoadOrGenerateDevCredentials(stateDir string) (*CredentialConfig, bool, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create credential state dir: %w", err)
	}
	credPath := filepath.Join(stateDir, "credentials.json")

	if info, err := os.Lstat(credPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, false, fmt.Errorf("refusing symlinked credential file %s", credPath)
		}
		return readAndValidateDevCredentials(credPath)
	} else if !os.IsNotExist(err) {
		return nil, false, fmt.Errorf("stat %s: %w", credPath, err)
	}

	agSecret, err := generatePrefixedSecret("lelu_ag_")
	if err != nil {
		return nil, false, err
	}
	rvSecret, err := generatePrefixedSecret("lelu_rv_")
	if err != nil {
		return nil, false, err
	}
	admSecret, err := generatePrefixedSecret("lelu_adm_")
	if err != nil {
		return nil, false, err
	}

	cfg := &CredentialConfig{
		Agents:    []CredentialEntry{{Name: "default", Secret: agSecret}},
		Reviewers: []CredentialEntry{{Name: "default", Secret: rvSecret}},
		AdminKey:  admSecret,
	}

	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, false, fmt.Errorf("marshal dev credentials: %w", err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(stateDir, ".credentials-*.json.tmp")
	if err != nil {
		return nil, false, fmt.Errorf("create temp credential file: %w", err)
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, false, fmt.Errorf("chmod temp credential file: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, false, fmt.Errorf("write temp credential file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, false, fmt.Errorf("sync temp credential file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return nil, false, fmt.Errorf("close temp credential file: %w", err)
	}
	if err := os.Link(tmpName, credPath); err != nil {
		os.Remove(tmpName)
		if os.IsExist(err) {
			loaded, _, rErr := readAndValidateDevCredentials(credPath)
			return loaded, false, rErr
		}
		return nil, false, fmt.Errorf("persist %s: %w", credPath, err)
	}
	os.Remove(tmpName)
	return cfg, true, nil
}

func readAndValidateDevCredentials(credPath string) (*CredentialConfig, bool, error) {
	data, err := os.ReadFile(credPath)
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", credPath, err)
	}
	var cfg CredentialConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", credPath, err)
	}
	if len(cfg.Agents) == 0 || len(cfg.Reviewers) == 0 || cfg.AdminKey == "" {
		return nil, false, fmt.Errorf("%s is incomplete; delete it or set explicit credentials", credPath)
	}
	if err := validateNoSecretCollisions(&cfg); err != nil {
		return nil, false, fmt.Errorf("%s invalid: %w", credPath, err)
	}
	return &cfg, false, nil
}

func generatePrefixedSecret(prefix string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random secret: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}
