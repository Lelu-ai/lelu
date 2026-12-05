package main

import "testing"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestPlatformAPIKey_Production(t *testing.T) {
	for _, key := range []string{"", "  ", "change-me-in-production", "platform-dev-key", "REPLACE_ME", "short-key"} {
		if _, err := platformAPIKey(env(map[string]string{"APP_ENV": "production", "PLATFORM_API_KEY": key})); err == nil {
			t.Errorf("production with key %q: want an error", key)
		}
	}
	// ENV is the fallback when APP_ENV is unset, matching the engine.
	if _, err := platformAPIKey(env(map[string]string{"ENV": "prod"})); err == nil {
		t.Error("ENV=prod without a key: want an error")
	}
	strong := "k3y-that-is-long-enough-0123456789"
	if got, err := platformAPIKey(env(map[string]string{"APP_ENV": "Production", "PLATFORM_API_KEY": strong})); err != nil || got != strong {
		t.Errorf("production with a strong key: got %q %v", got, err)
	}
}

func TestPlatformAPIKey_Development(t *testing.T) {
	if got, err := platformAPIKey(env(nil)); err != nil || got != devAPIKey {
		t.Errorf("dev without a key: want the dev fallback, got %q %v", got, err)
	}
	if got, err := platformAPIKey(env(map[string]string{"PLATFORM_API_KEY": "platform-dev-key"})); err != nil || got != "platform-dev-key" {
		t.Errorf("dev with the compose default: got %q %v", got, err)
	}
}

func TestOIDCSettings_PartialConfigIsAnError(t *testing.T) {
	if _, _, err := oidcSettings(env(map[string]string{"OIDC_ISSUER_URL": "https://idp.example"})); err == nil {
		t.Error("issuer without audience: want an error")
	}
	if _, _, err := oidcSettings(env(map[string]string{"OIDC_AUDIENCE": "lelu"})); err == nil {
		t.Error("audience without issuer: want an error")
	}
	if i, a, err := oidcSettings(env(nil)); err != nil || i != "" || a != "" {
		t.Errorf("neither: got %q %q %v", i, a, err)
	}
	if i, a, err := oidcSettings(env(map[string]string{"OIDC_ISSUER_URL": "https://idp.example", "OIDC_AUDIENCE": "lelu"})); err != nil || i == "" || a == "" {
		t.Errorf("both: got %q %q %v", i, a, err)
	}
}
