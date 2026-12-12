package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/scrypt"
)

func TestParseCredentialConfig_Valid(t *testing.T) {
	env := map[string]string{
		"LELU_AGENT_KEYS":    "bot1:agent-secret-123456,bot2:agent-secret-654321",
		"LELU_REVIEWER_KEYS": "alice:reviewer-secret-12345,bob:reviewer-secret-54321",
		"LELU_ADMIN_KEY":     "admin-secret-1234567890",
		"LELU_STRICT_AUTH":   "true",
	}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.StrictAuth || len(cfg.Agents) != 2 || len(cfg.Reviewers) != 2 || cfg.AdminKey == "" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
}

func TestParseCredentialConfig_RejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name   string
		env    map[string]string
		isProd bool
		errSub string
	}{
		{"short agent secret", map[string]string{"LELU_AGENT_KEYS": "bot:short"}, false, "at least 16 characters"},
		{"short reviewer secret", map[string]string{"LELU_REVIEWER_KEYS": "alice:short"}, false, "at least 16 characters"},
		{"short admin secret", map[string]string{"LELU_ADMIN_KEY": "short"}, false, "at least 16 characters"},
		{"empty agent name", map[string]string{"LELU_AGENT_KEYS": ":agent-secret-123456"}, false, "malformed entry"},
		{"missing colon in reviewer", map[string]string{"LELU_REVIEWER_KEYS": "alicesecret12345678"}, false, "malformed entry"},
		{"duplicate agent name", map[string]string{"LELU_AGENT_KEYS": "bot:agent-secret-123456,bot:agent-secret-654321"}, false, "duplicate credential name"},
		{"duplicate secret across agent and reviewer", map[string]string{"LELU_AGENT_KEYS": "bot:shared-secret-12345678", "LELU_REVIEWER_KEYS": "alice:shared-secret-12345678"}, false, "duplicate credential secret"},
		{"duplicate secret between agent and admin", map[string]string{"LELU_AGENT_KEYS": "bot:shared-secret-12345678", "LELU_ADMIN_KEY": "shared-secret-12345678"}, false, "duplicate credential secret"},
		{"invalid strict auth flag", map[string]string{"LELU_STRICT_AUTH": "maybe"}, false, "invalid LELU_STRICT_AUTH"},
		{"dev insecure forbidden in prod", map[string]string{"LELU_DEV_INSECURE": "true", "API_KEY": "some-long-api-key-1234"}, true, "LELU_DEV_INSECURE=true is forbidden in production"},
		{"strict auth missing reviewer keys", map[string]string{"LELU_STRICT_AUTH": "true", "LELU_ADMIN_KEY": "admin-secret-12345678", "LELU_AGENT_KEYS": "bot:agent-secret-12345678"}, true, "LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES is required"},
		{"prod missing all auth", map[string]string{}, true, "must be explicitly set in production"},
		{"reviewer hash not hex", map[string]string{"LELU_REVIEWER_KEY_HASHES": "alice:" + strings.Repeat("z", 64)}, false, "64-character hex SHA-256 digest"},
		{"reviewer hash too short", map[string]string{"LELU_REVIEWER_KEY_HASHES": "alice:abcd1234"}, false, "64-character hex SHA-256 digest"},
		{"reviewer hash malformed", map[string]string{"LELU_REVIEWER_KEY_HASHES": "alice"}, false, "malformed entry"},
		{"reviewer in both lists", map[string]string{"LELU_REVIEWER_KEYS": "alice:reviewer-secret-12345", "LELU_REVIEWER_KEY_HASHES": "alice:" + sha256HexOf("another-secret-123456")}, false, "in both LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES"},
		{"reviewer hash of the agent secret", map[string]string{"LELU_AGENT_KEYS": "bot:shared-secret-12345678", "LELU_REVIEWER_KEY_HASHES": "alice:" + sha256HexOf("shared-secret-12345678")}, false, "duplicate credential secret"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCredentialConfig(func(k string) string { return tc.env[k] }, tc.isProd)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errSub)
			}
			if !strings.Contains(err.Error(), tc.errSub) {
				t.Fatalf("expected error containing %q, got %q", tc.errSub, err.Error())
			}
			for k, v := range tc.env {
				if len(v) >= 16 && strings.Contains(err.Error(), v) {
					t.Fatalf("error message leaked secret from %s: %q", k, err.Error())
				}
			}
		})
	}
}

func TestLoadOrGenerateDevCredentials_PersistsAcrossRestarts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")

	cfg1, generated1, err := LoadOrGenerateDevCredentials(dir)
	if err != nil {
		t.Fatalf("first boot: %v", err)
	}
	if !generated1 {
		t.Fatal("expected generated=true on first boot")
	}
	info, err := os.Stat(filepath.Join(dir, "credentials.json"))
	if err != nil {
		t.Fatalf("stat credentials.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}

	cfg2, generated2, err := LoadOrGenerateDevCredentials(dir)
	if err != nil {
		t.Fatalf("second boot: %v", err)
	}
	if generated2 {
		t.Fatal("expected generated=false on subsequent boot")
	}
	if cfg1.Agents[0].Secret != cfg2.Agents[0].Secret ||
		cfg1.Reviewers[0].Secret != cfg2.Reviewers[0].Secret ||
		cfg1.AdminKey != cfg2.AdminKey {
		t.Fatal("credentials changed across restart")
	}
}

func TestLoadOrGenerateDevCredentials_ConcurrentFirstBoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "concurrent-state")
	const n = 8
	results := make([]*CredentialConfig, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			cfg, _, err := LoadOrGenerateDevCredentials(dir)
			results[idx] = cfg
			errs[idx] = err
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d failed: %v", i, err)
		}
	}
	base := results[0]
	for i := 1; i < n; i++ {
		if results[i].AdminKey != base.AdminKey ||
			results[i].Agents[0].Secret != base.Agents[0].Secret ||
			results[i].Reviewers[0].Secret != base.Reviewers[0].Secret {
			t.Fatalf("goroutine %d converged on different credentials", i)
		}
	}
}

func TestLoadOrGenerateDevCredentials_RejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "credentials.json")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, _, err := LoadOrGenerateDevCredentials(dir); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}
}

func TestCredentialStore_Resolve(t *testing.T) {
	store := NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "bot-a", Secret: "agent-secret-123456"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-secret-12345"}},
		AdminKey:  "admin-secret-12345678",
	})

	p, ok := store.Resolve("agent-secret-123456")
	if !ok || p.Class != ClassAgent || p.CredentialName != "bot-a" || p.CredentialID == "" {
		t.Fatalf("unexpected agent resolve: %+v, ok=%v", p, ok)
	}
	p, ok = store.Resolve("reviewer-secret-12345")
	if !ok || p.Class != ClassReviewer || p.CredentialName != "alice" || p.CredentialID == "" {
		t.Fatalf("unexpected reviewer resolve: %+v, ok=%v", p, ok)
	}
	p, ok = store.Resolve("admin-secret-12345678")
	if !ok || p.Class != ClassAdmin || !p.IsStaticAdminKey || p.CredentialID == "" {
		t.Fatalf("unexpected admin resolve: %+v, ok=%v", p, ok)
	}
	if _, ok := store.Resolve("wrong-secret"); ok {
		t.Fatal("expected unknown secret to fail")
	}
}

func TestLoadOrGenerateDevCredentialsWithFallback_UnwritableDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	// /dev/null is not a directory, so /dev/null/signing.key.pem forces the
	// default RSA key directory to fail and exercise the user-writable fallback.
	cfg1, dir1, gen1, err := LoadOrGenerateDevCredentialsWithFallback("", "/dev/null/signing.key.pem")
	if err != nil {
		t.Fatalf("expected fallback to succeed, got error: %v", err)
	}
	if !gen1 {
		t.Fatal("expected generated=true on first boot")
	}
	if !strings.HasPrefix(dir1, home) {
		t.Fatalf("expected fallback dir under %s, got %s", home, dir1)
	}

	cfg2, dir2, gen2, err := LoadOrGenerateDevCredentialsWithFallback("", "/dev/null/signing.key.pem")
	if err != nil {
		t.Fatalf("second boot fallback failed: %v", err)
	}
	if gen2 || dir2 != dir1 || cfg2.AdminKey != cfg1.AdminKey {
		t.Fatalf("expected identical persisted credentials on second boot")
	}
}

func sha256HexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// A reviewer configured by digest approves with the secret, and the digest
// itself, which is all the engine's environment holds, approves nothing.
func TestParseCredentialConfig_ReviewerKeyHashes(t *testing.T) {
	const secret = "lelu_review_only-the-human-knows-this"
	digest := sha256HexOf(secret)
	env := map[string]string{
		"LELU_AGENT_KEYS":          "local:agent-secret-123456",
		"LELU_REVIEWER_KEYS":       "bob:reviewer-secret-54321",
		"LELU_REVIEWER_KEY_HASHES": "human:" + strings.ToUpper(digest),
		"LELU_ADMIN_KEY":           "admin-secret-1234567890",
		"LELU_STRICT_AUTH":         "true",
	}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := NewCredentialStore(cfg)
	if got := strings.Join(store.ReviewerNames(), ","); got != "bob,human" {
		t.Fatalf("reviewer names = %q", got)
	}

	name, ok := store.ResolveReviewer(secret)
	if !ok || name != "human" {
		t.Fatalf("ResolveReviewer(secret) = %q, %v", name, ok)
	}
	p, ok := store.Resolve(secret)
	if !ok || p.Class != ClassReviewer || p.CredentialName != "human" || p.CredentialID != credentialID("reviewer", secret) {
		t.Fatalf("Resolve(secret) = %+v, %v", p, ok)
	}
	for _, wrong := range []string{digest, strings.ToUpper(digest), secret + "x", ""} {
		if _, ok := store.ResolveReviewer(wrong); ok {
			t.Fatalf("ResolveReviewer(%q) accepted", wrong)
		}
		if _, ok := store.Resolve(wrong); ok {
			t.Fatalf("Resolve(%q) accepted", wrong)
		}
	}
	// Plaintext reviewers keep working beside hashed ones.
	if name, ok := store.ResolveReviewer("reviewer-secret-54321"); !ok || name != "bob" {
		t.Fatalf("plaintext reviewer = %q, %v", name, ok)
	}
}

// Strict auth is satisfied by hashed reviewers alone.
func TestParseCredentialConfig_StrictAuthWithOnlyReviewerHashes(t *testing.T) {
	env := map[string]string{
		"LELU_AGENT_KEYS":          "local:agent-secret-123456",
		"LELU_REVIEWER_KEY_HASHES": "human:" + sha256HexOf("lelu_review_only-the-human-knows-this"),
		"LELU_ADMIN_KEY":           "admin-secret-1234567890",
		"LELU_STRICT_AUTH":         "true",
	}
	if _, err := ParseCredentialConfig(func(k string) string { return env[k] }, false); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func makeScryptDigest(t *testing.T, secret string, salt []byte, n, r, p, keyLen int) string {
	t.Helper()
	hash, err := scrypt.Key([]byte(secret), salt, n, r, p, keyLen)
	if err != nil {
		t.Fatalf("scrypt.Key: %v", err)
	}
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s",
		n, r, p,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(hash),
	)
}

func TestHashReviewerKeyScrypt_ValidAndRandomSalt(t *testing.T) {
	const secret = "lelu_review_only-the-human-knows-this"
	d1, err := HashReviewerKeyScrypt(secret)
	if err != nil {
		t.Fatalf("HashReviewerKeyScrypt(1): %v", err)
	}
	d2, err := HashReviewerKeyScrypt(secret)
	if err != nil {
		t.Fatalf("HashReviewerKeyScrypt(2): %v", err)
	}
	if !strings.HasPrefix(d1, "scrypt$32768$8$1$") {
		t.Fatalf("unexpected digest prefix: %q", d1)
	}
	if d1 == d2 {
		t.Fatalf("expected distinct random salts for identical secrets, got identical digests")
	}

	parsed1, err := ParseScryptDigest(d1)
	if err != nil {
		t.Fatalf("ParseScryptDigest(d1): %v", err)
	}
	if !parsed1.Matches(secret) {
		t.Fatal("expected parsed digest to match original secret")
	}
	if parsed1.Matches(secret+"x") || parsed1.Matches("") || parsed1.Matches(d1) {
		t.Fatal("expected parsed digest to reject wrong secrets")
	}

	if _, err := HashReviewerKeyScrypt("short"); err == nil {
		t.Fatal("expected short secret to be rejected")
	}
}

func TestScryptDigest_WrongSaltFails(t *testing.T) {
	const secret = "lelu_review_salt-sensitivity-test-key"
	salt := []byte("0123456789abcdef")
	digestStr := makeScryptDigest(t, secret, salt, 16384, 8, 1, 32)

	parsed, err := ParseScryptDigest(digestStr)
	if err != nil {
		t.Fatalf("ParseScryptDigest: %v", err)
	}
	if !parsed.Matches(secret) {
		t.Fatal("expected match with original salt")
	}

	// Mutate a single byte in the salt and confirm verification fails.
	badSalt := append([]byte(nil), parsed.Salt...)
	badSalt[0] ^= 0xff
	tampered := &ScryptDigest{
		N:    parsed.N,
		R:    parsed.R,
		P:    parsed.P,
		Salt: badSalt,
		Hash: parsed.Hash,
	}
	if tampered.Matches(secret) {
		t.Fatal("expected verification to fail when salt is modified")
	}
}

func TestParseCredentialConfig_ScryptReviewerAndMixedFormats(t *testing.T) {
	const scryptSecret = "lelu_review_scrypt-secret-value-12345"
	const shaSecret = "lelu_review_legacy-sha256-secret-1234"
	const plainSecret = "lelu_review_plaintext-secret-12345678"

	scryptDigest := makeScryptDigest(t, scryptSecret, []byte("fixed-salt-16byt"), 16384, 8, 1, 32)
	shaDigest := sha256HexOf(shaSecret)

	env := map[string]string{
		"LELU_AGENT_KEYS":          "local:agent-secret-123456",
		"LELU_REVIEWER_KEYS":       "plain:" + plainSecret,
		"LELU_REVIEWER_KEY_HASHES": "alice:" + scryptDigest + ",legacy:" + shaDigest,
		"LELU_ADMIN_KEY":           "admin-secret-1234567890",
		"LELU_STRICT_AUTH":         "true",
	}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := NewCredentialStore(cfg)

	if got := strings.Join(store.ReviewerNames(), ","); got != "alice,legacy,plain" {
		t.Fatalf("reviewer names = %q, want alice,legacy,plain", got)
	}

	// Scrypt reviewer resolves via both ResolveReviewer and Resolve.
	if name, ok := store.ResolveReviewer(scryptSecret); !ok || name != "alice" {
		t.Fatalf("ResolveReviewer(scryptSecret) = %q, %v", name, ok)
	}
	p, ok := store.Resolve(scryptSecret)
	if !ok || p.Class != ClassReviewer || p.CredentialName != "alice" || p.CredentialID != credentialID("reviewer", scryptSecret) {
		t.Fatalf("Resolve(scryptSecret) = %+v, %v", p, ok)
	}

	// Legacy SHA-256 reviewer continues working alongside scrypt.
	if name, ok := store.ResolveReviewer(shaSecret); !ok || name != "legacy" {
		t.Fatalf("ResolveReviewer(shaSecret) = %q, %v", name, ok)
	}
	// Plaintext reviewer continues working alongside hashed ones.
	if name, ok := store.ResolveReviewer(plainSecret); !ok || name != "plain" {
		t.Fatalf("ResolveReviewer(plainSecret) = %q, %v", name, ok)
	}
	// Agent key still resolves as ClassAgent.
	if p, ok := store.Resolve("agent-secret-123456"); !ok || p.Class != ClassAgent || p.CredentialName != "local" {
		t.Fatalf("Resolve(agent) = %+v, %v", p, ok)
	}

	// Wrong secrets and raw digests are rejected.
	for _, wrong := range []string{scryptDigest, shaDigest, scryptSecret + "x", shaSecret + "x", ""} {
		if _, ok := store.ResolveReviewer(wrong); ok {
			t.Fatalf("ResolveReviewer(%q) unexpectedly accepted", wrong)
		}
		if _, ok := store.Resolve(wrong); ok {
			t.Fatalf("Resolve(%q) unexpectedly accepted", wrong)
		}
	}
}

func TestParseCredentialConfig_StrictAuthWithOnlyScryptReviewer(t *testing.T) {
	scryptDigest := makeScryptDigest(t, "lelu_review_strict-scrypt-only-secret", []byte("0123456789abcdef"), 16384, 8, 1, 32)
	env := map[string]string{
		"LELU_AGENT_KEYS":          "local:agent-secret-123456",
		"LELU_REVIEWER_KEY_HASHES": "human:" + scryptDigest,
		"LELU_ADMIN_KEY":           "admin-secret-1234567890",
		"LELU_STRICT_AUTH":         "true",
	}
	if _, err := ParseCredentialConfig(func(k string) string { return env[k] }, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseCredentialConfig_ScryptCollisionDetection(t *testing.T) {
	const shared = "shared-agent-and-reviewer-secret-123"
	scryptDigest := makeScryptDigest(t, shared, []byte("0123456789abcdef"), 16384, 8, 1, 32)

	t.Run("scrypt reviewer colliding with agent secret", func(t *testing.T) {
		env := map[string]string{
			"LELU_AGENT_KEYS":          "bot:" + shared,
			"LELU_REVIEWER_KEY_HASHES": "alice:" + scryptDigest,
		}
		_, err := ParseCredentialConfig(func(k string) string { return env[k] }, false)
		if err == nil || !strings.Contains(err.Error(), "duplicate credential secret") {
			t.Fatalf("expected duplicate credential secret error, got %v", err)
		}
	})

	t.Run("identical scrypt digests across two reviewers", func(t *testing.T) {
		env := map[string]string{
			"LELU_REVIEWER_KEY_HASHES": "alice:" + scryptDigest + ",bob:" + scryptDigest,
		}
		_, err := ParseCredentialConfig(func(k string) string { return env[k] }, false)
		if err == nil || !strings.Contains(err.Error(), "duplicate credential secret") {
			t.Fatalf("expected duplicate credential secret error, got %v", err)
		}
	})
}

func TestParseScryptDigest_RejectsMalformedAndUnsafeParams(t *testing.T) {
	validSalt := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	validHash := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	shortSalt := base64.RawURLEncoding.EncodeToString(make([]byte, 8))
	longSalt := base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	shortHash := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	longHash := base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	paddedSalt := base64.URLEncoding.EncodeToString(make([]byte, 16))

	cases := []struct {
		name   string
		raw    string
		errSub string
	}{
		{"too few fields", "scrypt$32768$8$1$" + validSalt, "malformed scrypt digest"},
		{"too many fields", "scrypt$32768$8$1$" + validSalt + "$" + validHash + "$extra", "malformed scrypt digest"},
		{"non-numeric N", "scrypt$abc$8$1$" + validSalt + "$" + validHash, "invalid scrypt N"},
		{"leading zero N", "scrypt$032768$8$1$" + validSalt + "$" + validHash, "invalid scrypt N"},
		{"negative r", "scrypt$32768$-8$1$" + validSalt + "$" + validHash, "invalid scrypt r"},
		{"zero p", "scrypt$32768$8$0$" + validSalt + "$" + validHash, "invalid scrypt p"},
		{"N not power of 2", "scrypt$20000$8$1$" + validSalt + "$" + validHash, "power of 2"},
		{"N too small", "scrypt$8192$8$1$" + validSalt + "$" + validHash, "power of 2"},
		{"N too large", "scrypt$2097152$1$1$" + validSalt + "$" + validHash, "power of 2"},
		{"r too large", "scrypt$16384$65$1$" + validSalt + "$" + validHash, "scrypt r must be between"},
		{"p too large", "scrypt$16384$8$17$" + validSalt + "$" + validHash, "scrypt p must be between"},
		{"excessive memory 128*N*r", "scrypt$1048576$8$1$" + validSalt + "$" + validHash, "memory cost"},
		{"excessive work factor N*r*p", "scrypt$524288$2$8$" + validSalt + "$" + validHash, "work factor"},
		{"padded base64url salt", "scrypt$32768$8$1$" + paddedSalt + "$" + validHash, "invalid base64url scrypt salt"},
		{"invalid base64url hash", "scrypt$32768$8$1$" + validSalt + "$not+valid/base64", "invalid base64url scrypt hash"},
		{"salt too short", "scrypt$32768$8$1$" + shortSalt + "$" + validHash, "salt length"},
		{"salt too long", "scrypt$32768$8$1$" + longSalt + "$" + validHash, "salt length"},
		{"hash too short", "scrypt$32768$8$1$" + validSalt + "$" + shortHash, "hash length"},
		{"hash too long", "scrypt$32768$8$1$" + validSalt + "$" + longHash, "hash length"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseScryptDigest(tc.raw)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errSub)
			}
			if !strings.Contains(err.Error(), tc.errSub) {
				t.Fatalf("expected error containing %q, got %q", tc.errSub, err.Error())
			}
			if strings.Contains(err.Error(), validSalt) || strings.Contains(err.Error(), validHash) {
				t.Fatalf("error message leaked digest material: %q", err.Error())
			}

			// Also verify ParseCredentialConfig rejects it without echoing the digest.
			env := map[string]string{"LELU_REVIEWER_KEY_HASHES": "alice:" + tc.raw}
			_, cfgErr := ParseCredentialConfig(func(k string) string { return env[k] }, false)
			if cfgErr == nil || !strings.Contains(cfgErr.Error(), tc.errSub) {
				t.Fatalf("ParseCredentialConfig expected error containing %q, got %v", tc.errSub, cfgErr)
			}
		})
	}
}

func TestScryptDigest_MatchesRejectsUnsafeStructParams(t *testing.T) {
	// Even if constructed directly in Go bypassing ParseScryptDigest, Matches
	// must refuse unsafe parameters without running scrypt.Key.
	unsafe := &ScryptDigest{
		N:    1 << 24,
		R:    8,
		P:    1,
		Salt: make([]byte, 16),
		Hash: make([]byte, 32),
	}
	if unsafe.Matches("anything-at-all-12345") {
		t.Fatal("expected unsafe ScryptDigest to return false")
	}
	var nilDigest *ScryptDigest
	if nilDigest.Matches("anything-at-all-12345") {
		t.Fatal("expected nil ScryptDigest to return false")
	}
}

func TestCredentialStore_ConcurrentScryptVerification(t *testing.T) {
	const scryptSecret = "lelu_review_concurrent-scrypt-secret-1"
	const shaSecret = "lelu_review_concurrent-sha256-secret-1"
	const agentSecret = "agent-concurrent-secret-123456"

	scryptDigest := makeScryptDigest(t, scryptSecret, []byte("concurrent-salt1"), 16384, 8, 1, 32)
	env := map[string]string{
		"LELU_AGENT_KEYS":          "bot:" + agentSecret,
		"LELU_REVIEWER_KEY_HASHES": "alice:" + scryptDigest + ",legacy:" + sha256HexOf(shaSecret),
		"LELU_ADMIN_KEY":           "admin-concurrent-secret-123456",
		"LELU_STRICT_AUTH":         "true",
	}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, true)
	if err != nil {
		t.Fatalf("ParseCredentialConfig: %v", err)
	}
	store := NewCredentialStore(cfg)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers*4)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if name, ok := store.ResolveReviewer(scryptSecret); !ok || name != "alice" {
				errs <- fmt.Errorf("ResolveReviewer(scrypt) = %q, %v", name, ok)
			}
			if p, ok := store.Resolve(scryptSecret); !ok || p.Class != ClassReviewer || p.CredentialName != "alice" {
				errs <- fmt.Errorf("Resolve(scrypt) = %+v, %v", p, ok)
			}
			if p, ok := store.Resolve(agentSecret); !ok || p.Class != ClassAgent || p.CredentialName != "bot" {
				errs <- fmt.Errorf("Resolve(agent) = %+v, %v", p, ok)
			}
			if _, ok := store.ResolveReviewer("wrong-secret-value-123456"); ok {
				errs <- fmt.Errorf("ResolveReviewer(wrong) unexpectedly succeeded")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// Cross-language interop vector: verifies that a scrypt digest generated with
// standard parameters (N=32768, r=8, p=1, unpadded base64url salt & hash, as
// produced by Node's crypto.scryptSync in lelu-mcp) verifies identically in Go.
func TestParseScryptDigest_KnownVector(t *testing.T) {
	const secret = "lelu_review_interop-test-vector-01"
	salt := []byte("lelu-salt-16byte")
	// Vector generated independently with Node.js crypto.scryptSync (N=32768, r=8, p=1, keyLen=32).
	const nodeVector = "scrypt$32768$8$1$bGVsdS1zYWx0LTE2Ynl0ZQ$ia0VEn9ZWWYTtKv7xP5kAdCXVKppdJLq09ByL2fIABg"

	digestStr := makeScryptDigest(t, secret, salt, DefaultScryptN, DefaultScryptR, DefaultScryptP, DefaultScryptKeyLen)
	if digestStr != nodeVector {
		t.Fatalf("interop vector mismatch:\n got: %q\nwant: %q", digestStr, nodeVector)
	}
	parsed, err := ParseScryptDigest(nodeVector)
	if err != nil {
		t.Fatalf("ParseScryptDigest: %v", err)
	}
	if !parsed.Matches(secret) {
		t.Fatal("expected known vector to match")
	}
	if parsed.String() != nodeVector {
		t.Fatalf("round-trip mismatch: got %q, want %q", parsed.String(), nodeVector)
	}
}
