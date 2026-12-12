package server

import (
	"crypto/sha256"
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

// scryptEntryOf is the LELU_REVIEWER_KEY_HASHES scrypt digest of secret at the
// cheapest parameters the engine accepts.
func scryptEntryOf(t *testing.T, secret string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := scrypt.Key([]byte(secret), salt, 1<<14, 8, 1, 32)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("scrypt$%d$8$1$%s$%s", 1<<14, hex.EncodeToString(salt), hex.EncodeToString(key))
}

// A reviewer configured by scrypt digest approves with the secret through
// X-Lelu-Reviewer-Key (ResolveReviewer). Bearer resolution never runs scrypt,
// and SHA-256 and plaintext reviewers keep working beside it.
func TestParseCredentialConfig_ReviewerKeyScrypt(t *testing.T) {
	const secret = "correct horse battery staple"
	const shaSecret = "lelu_review_only-the-human-knows-this"
	entry := scryptEntryOf(t, secret)
	env := map[string]string{
		"LELU_AGENT_KEYS":          "local:agent-secret-123456",
		"LELU_REVIEWER_KEYS":       "bob:reviewer-secret-54321",
		"LELU_REVIEWER_KEY_HASHES": "human:" + entry + ", carol:" + sha256HexOf(shaSecret),
		"LELU_ADMIN_KEY":           "admin-secret-1234567890",
		"LELU_STRICT_AUTH":         "true",
	}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := NewCredentialStore(cfg)
	if got := strings.Join(store.ReviewerNames(), ","); got != "bob,carol,human" {
		t.Fatalf("reviewer names = %q", got)
	}

	if name, ok := store.ResolveReviewer(secret); !ok || name != "human" {
		t.Fatalf("ResolveReviewer(secret) = %q, %v", name, ok)
	}
	if p, ok := store.Resolve(secret); ok {
		t.Fatalf("Resolve(secret) = %+v; Bearer must not check scrypt entries", p)
	}
	for _, wrong := range []string{entry, secret + "x", "Correct horse battery staple"} {
		if _, ok := store.ResolveReviewer(wrong); ok {
			t.Fatalf("ResolveReviewer(%q) accepted", wrong)
		}
	}
	if name, ok := store.ResolveReviewer(shaSecret); !ok || name != "carol" {
		t.Fatalf("SHA-256 reviewer = %q, %v", name, ok)
	}
	if name, ok := store.ResolveReviewer("reviewer-secret-54321"); !ok || name != "bob" {
		t.Fatalf("plaintext reviewer = %q, %v", name, ok)
	}
	if p, ok := store.Resolve("agent-secret-123456"); !ok || p.Class != ClassAgent {
		t.Fatalf("agent = %+v, %v", p, ok)
	}
}

func TestParseCredentialConfig_ReviewerKeyScryptRejects(t *testing.T) {
	salt := strings.Repeat("ab", 16)
	key := strings.Repeat("cd", 32)
	entry := func(n, r, p, s, k string) string {
		return "alice:scrypt$" + n + "$" + r + "$" + p + "$" + s + "$" + k
	}
	many := make([]string, maxScryptEntries+1)
	for i := range many {
		many[i] = fmt.Sprintf("r%d:scrypt$16384$8$1$%s$%s", i, salt, key)
	}
	cases := []struct {
		name, value, wantErr string
	}{
		{"too few fields", "alice:scrypt$16384$8$1$" + salt, "must be scrypt$N$r$p"},
		{"too many fields", entry("16384", "8", "1", salt, key) + "$00", "must be scrypt$N$r$p"},
		{"N not a number", entry("x", "8", "1", salt, key), "decimal integers"},
		{"N not canonical", entry("+16384", "8", "1", salt, key), "decimal integers"},
		{"N too small", entry("8192", "8", "1", salt, key), "power of two"},
		{"N too large", entry("262144", "8", "1", salt, key), "power of two"},
		{"N not a power of two", entry("20000", "8", "1", salt, key), "power of two"},
		{"r not 8", entry("16384", "16", "1", salt, key), "r must be 8"},
		{"p zero", entry("16384", "8", "0", salt, key), "p must be 1 to 4"},
		{"p too large", entry("16384", "8", "5", salt, key), "p must be 1 to 4"},
		{"N*p too large", entry("131072", "8", "2", salt, key), "N*p at most"},
		{"salt not hex", entry("16384", "8", "1", strings.Repeat("zz", 16), key), "salt must be"},
		{"salt too short", entry("16384", "8", "1", "abcd", key), "salt must be"},
		{"key too short", entry("16384", "8", "1", salt, "abcd"), "key must be"},
		{"key missing", entry("16384", "8", "1", salt, ""), "key must be"},
		{"too many scrypt entries", strings.Join(many, ","), "more than 8 scrypt entries"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"LELU_REVIEWER_KEY_HASHES": tc.value}
			_, err := ParseCredentialConfig(func(k string) string { return env[k] }, false)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), salt) {
				t.Fatalf("error leaks the digest: %v", err)
			}
		})
	}

	// The largest accepted parameters still parse.
	for _, ok := range []string{
		entry("131072", "8", "1", salt, key),
		entry("16384", "8", "4", salt, key),
		entry("16384", "8", "1", strings.Repeat("ab", 64), strings.Repeat("CD", 64)),
	} {
		env := map[string]string{"LELU_REVIEWER_KEY_HASHES": ok}
		if _, err := ParseCredentialConfig(func(k string) string { return env[k] }, false); err != nil {
			t.Fatalf("%s: unexpected error: %v", ok, err)
		}
	}
}

// A scrypt reviewer whose secret is also another credential's is refused, as
// for the other forms.
func TestParseCredentialConfig_ReviewerKeyScryptCollision(t *testing.T) {
	env := map[string]string{
		"LELU_AGENT_KEYS":          "bot:shared-secret-12345678",
		"LELU_REVIEWER_KEY_HASHES": "alice:" + scryptEntryOf(t, "shared-secret-12345678"),
	}
	_, err := ParseCredentialConfig(func(k string) string { return env[k] }, false)
	if err == nil || !strings.Contains(err.Error(), "duplicate credential secret detected between reviewer:alice and agent:bot") {
		t.Fatalf("err = %v", err)
	}
}

// A digest written by `lelu-mcp reviewer-key --format scrypt` (Node's
// crypto.scrypt, N=2^17) verifies here.
func TestParseCredentialConfig_ReviewerKeyScryptFromLeluMCP(t *testing.T) {
	const entry = "scrypt$131072$8$1$6c656c752d6d63702d746573742d73616c74$cc57e129dac7a9d118410286385c34f980faab5ff00b964785c3359aa9c5df3c"
	env := map[string]string{"LELU_REVIEWER_KEY_HASHES": "human:" + entry}
	cfg, err := ParseCredentialConfig(func(k string) string { return env[k] }, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	store := NewCredentialStore(cfg)
	if name, ok := store.ResolveReviewer("correct horse battery staple"); !ok || name != "human" {
		t.Fatalf("ResolveReviewer = %q, %v", name, ok)
	}
	if _, ok := store.ResolveReviewer("correct horse battery staplE"); ok {
		t.Fatal("wrong secret accepted")
	}
}
