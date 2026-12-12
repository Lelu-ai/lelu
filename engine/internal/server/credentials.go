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
	"strings"
)

const minCredentialSecretLen = 16

// CredentialEntry is a named static credential for agent or reviewer classes.
//
// A reviewer entry from LELU_REVIEWER_KEY_HASHES has no Secret, only
// SecretSHA256 or SecretScrypt: the engine then never holds the reviewer
// secret itself, so whoever can read its environment or files (on a laptop,
// the agent it guards) learns a digest that approves nothing.
type CredentialEntry struct {
	Name         string        `json:"name"`
	Secret       string        `json:"secret"`
	SecretSHA256 []byte        `json:"-"`
	SecretScrypt *scryptDigest `json:"-"`
}

// matches reports whether presented is this entry's secret, in constant time
// for a given entry.
func (e CredentialEntry) matches(presented string) bool {
	if e.SecretScrypt != nil {
		return e.SecretScrypt.matches(presented)
	}
	if e.SecretSHA256 != nil {
		sum := sha256.Sum256([]byte(presented))
		return subtle.ConstantTimeCompare(sum[:], e.SecretSHA256) == 1
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(e.Secret)) == 1
}

// digest is the entry's secret as a SHA-256 digest, for collision checks. Not
// for scrypt entries, whose SHA-256 is unknown.
func (e CredentialEntry) digest() []byte {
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
// using constant-time comparison across every entry (no early return).
//
// Reviewers with a scrypt digest are skipped: Resolve runs on every Bearer
// request, agents' included, and a slow hash there would cost each of them
// (and any bogus token) a scrypt per entry. Those reviewers authenticate with
// X-Lelu-Reviewer-Key, through ResolveReviewer.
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
	return out, found
}

// ResolveReviewer matches presented only against configured reviewer secrets.
//
// Plaintext and SHA-256 entries are all compared first. Only if none matches
// are scrypt entries tried, one at a time (see scryptSlots), stopping at the
// first match: the request does not say which reviewer it is, and there are
// at most maxScryptEntries of them.
func (s *CredentialStore) ResolveReviewer(presented string) (string, bool) {
	if s == nil || presented == "" {
		return "", false
	}
	name := ""
	found := false
	for _, r := range s.reviewers {
		if r.SecretScrypt == nil && r.matches(presented) {
			name = r.Name
			found = true
		}
	}
	if found {
		return name, true
	}
	for _, r := range s.reviewers {
		if r.SecretScrypt != nil && r.matches(presented) {
			return r.Name, true
		}
	}
	return "", false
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
// name:<digest> pairs. The digest is either the 64-hex SHA-256 of the reviewer
// secret's UTF-8 bytes (printf %s "$SECRET" | sha256sum), or a salted
// scrypt$N$r$p$<salt>$<key> digest (see credentials_scrypt.go), which a
// secret that isn't random needs. The reviewer still presents the secret
// itself; the engine only keeps its digest.
func parseReviewerKeyHashes(raw string) ([]CredentialEntry, error) {
	const envName = "LELU_REVIEWER_KEY_HASHES"
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]CredentialEntry, 0, len(parts))
	seenNames := make(map[string]bool, len(parts))
	scryptEntries := 0
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("%s contains an empty entry", envName)
		}
		name, digestHex, ok := strings.Cut(part, ":")
		name = strings.TrimSpace(name)
		digestHex = strings.TrimSpace(digestHex)
		if !ok || name == "" || digestHex == "" {
			return nil, fmt.Errorf("%s contains a malformed entry (expected name:sha256hex or name:scrypt$N$r$p$salt$key)", envName)
		}
		if seenNames[name] {
			return nil, fmt.Errorf("%s contains duplicate credential name %q", envName, name)
		}
		if strings.HasPrefix(digestHex, scryptPrefix) {
			d, err := parseScryptDigest(digestHex)
			if err != nil {
				return nil, fmt.Errorf("%s credential %q: %v", envName, name, err)
			}
			scryptEntries++
			if scryptEntries > maxScryptEntries {
				return nil, fmt.Errorf("%s holds more than %d scrypt entries", envName, maxScryptEntries)
			}
			seenNames[name] = true
			out = append(out, CredentialEntry{Name: name, SecretScrypt: d})
			continue
		}
		digest, err := hex.DecodeString(digestHex)
		if err != nil || len(digest) != sha256.Size {
			return nil, fmt.Errorf("%s credential %q must be a 64-character hex SHA-256 digest", envName, name)
		}
		seenNames[name] = true
		out = append(out, CredentialEntry{Name: name, SecretSHA256: digest})
	}
	return out, nil
}

func validateNoSecretCollisions(cfg *CredentialConfig) error {
	// Secrets are compared as SHA-256 digests, so a hashed reviewer entry is
	// checked against the plaintext secrets too.
	type labeledSecret struct {
		label  string
		digest []byte
	}
	var all []labeledSecret
	add := func(label string, e CredentialEntry) {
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

	// A scrypt reviewer entry is salted, so it can only be checked against
	// secrets the engine holds in plaintext: one scrypt per pair, at start.
	type labeledPlain struct{ label, secret string }
	var plain []labeledPlain
	for _, a := range cfg.Agents {
		plain = append(plain, labeledPlain{"agent:" + a.Name, a.Secret})
	}
	for _, r := range cfg.Reviewers {
		if r.Secret != "" {
			plain = append(plain, labeledPlain{"reviewer:" + r.Name, r.Secret})
		}
	}
	for _, pk := range cfg.ProxyKeys {
		plain = append(plain, labeledPlain{"proxy:" + pk.Name, pk.Secret})
	}
	if cfg.AdminKey != "" {
		plain = append(plain, labeledPlain{"admin", cfg.AdminKey})
	}
	if cfg.HasRoleKeys() && cfg.LegacyAPIKey != "" {
		plain = append(plain, labeledPlain{"legacy:API_KEY", cfg.LegacyAPIKey})
	}
	for _, r := range cfg.Reviewers {
		if r.SecretScrypt == nil {
			continue
		}
		for _, p := range plain {
			if r.SecretScrypt.matches(p.secret) {
				return fmt.Errorf("duplicate credential secret detected between reviewer:%s and %s — secrets must be unique across and within classes", r.Name, p.label)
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
