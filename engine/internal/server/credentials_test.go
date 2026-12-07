package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
		{"strict auth missing reviewer keys", map[string]string{"LELU_STRICT_AUTH": "true", "LELU_ADMIN_KEY": "admin-secret-12345678", "LELU_AGENT_KEYS": "bot:agent-secret-12345678"}, true, "LELU_REVIEWER_KEYS is required"},
		{"prod missing all auth", map[string]string{}, true, "must be explicitly set in production"},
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
