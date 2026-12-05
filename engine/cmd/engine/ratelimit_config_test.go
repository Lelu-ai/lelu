package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// captureLog redirects the standard logger for the duration of the test and
// returns the buffer it writes to.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

func TestParseRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        int
		wantIgnored bool
	}{
		{"unset uses the default", "", 6000, false},
		{"zero is kept", "0", 0, false},
		{"positive is kept", "250", 250, false},
		{"negative falls back", "-1", 6000, true},
		{"non-numeric falls back", "lots", 6000, true},
		{"fraction falls back", "1.5", 6000, true},
		{"surrounding space falls back", " 0 ", 6000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			if got := parseRateLimit("TENANT_AUTH_RATE_LIMIT", tc.value, 6000); got != tc.want {
				t.Errorf("parseRateLimit(%q) = %d, want %d", tc.value, got, tc.want)
			}
			ignored := strings.Contains(buf.String(), "ignoring TENANT_AUTH_RATE_LIMIT")
			if ignored != tc.wantIgnored {
				t.Errorf("parseRateLimit(%q) logged an ignored-value line = %v, want %v (log: %q)", tc.value, ignored, tc.wantIgnored, buf.String())
			}
		})
	}
}

// Issue #195: 0 was replaced by the default, so the limiter could not be
// turned off and the DISABLED warning could not be reached.
func TestNewTenantRateLimiterBothZeroDisables(t *testing.T) {
	buf := captureLog(t)
	rl := newTenantRateLimiter("0", "0")
	if rl != nil {
		t.Fatal("limiter was built with both limits at 0, want nil")
	}
	if !strings.Contains(buf.String(), "tenant rate limiting is DISABLED") {
		t.Errorf("missing the DISABLED warning, log: %q", buf.String())
	}
	for i := 0; i < defaultTenantAuthRateLimit+10; i++ {
		if !rl.AllowAuth("t1") || !rl.AllowMint("t1") {
			t.Fatalf("call %d was rate limited with the limiter disabled", i)
		}
	}
}

func TestNewTenantRateLimiterAuthZeroOnly(t *testing.T) {
	buf := captureLog(t)
	rl := newTenantRateLimiter("0", "3")
	if rl == nil {
		t.Fatal("limiter is nil, want it built because the mint limit is set")
	}
	for i := 0; i < defaultTenantAuthRateLimit+10; i++ {
		if !rl.AllowAuth("t1") {
			t.Fatalf("authorize call %d was rate limited with TENANT_AUTH_RATE_LIMIT=0", i)
		}
	}
	for i := 0; i < 3; i++ {
		if !rl.AllowMint("t1") {
			t.Fatalf("mint call %d was rate limited, want 3 allowed", i)
		}
	}
	if rl.AllowMint("t1") {
		t.Error("4th mint call was allowed, want it rate limited at 3/min")
	}
	out := buf.String()
	if !strings.Contains(out, "auth=unlimited, mint=3/min") {
		t.Errorf("enabled line does not show the limits in effect, log: %q", out)
	}
	if !strings.Contains(out, "TENANT_AUTH_RATE_LIMIT is 0") {
		t.Errorf("missing the warning for the unlimited endpoint, log: %q", out)
	}
	if strings.Contains(out, "tenant rate limiting is DISABLED") {
		t.Errorf("DISABLED warning logged while the mint limit is active, log: %q", out)
	}
}

func TestNewTenantRateLimiterMintZeroOnly(t *testing.T) {
	buf := captureLog(t)
	rl := newTenantRateLimiter("3", "0")
	if rl == nil {
		t.Fatal("limiter is nil, want it built because the authorize limit is set")
	}
	for i := 0; i < defaultTenantMintRateLimit+10; i++ {
		if !rl.AllowMint("t1") {
			t.Fatalf("mint call %d was rate limited with TENANT_MINT_RATE_LIMIT=0", i)
		}
	}
	for i := 0; i < 3; i++ {
		if !rl.AllowAuth("t1") {
			t.Fatalf("authorize call %d was rate limited, want 3 allowed", i)
		}
	}
	if rl.AllowAuth("t1") {
		t.Error("4th authorize call was allowed, want it rate limited at 3/min")
	}
	if out := buf.String(); !strings.Contains(out, "auth=3/min, mint=unlimited") || !strings.Contains(out, "TENANT_MINT_RATE_LIMIT is 0") {
		t.Errorf("log does not describe the limits in effect: %q", out)
	}
}

func TestNewTenantRateLimiterFallsBackToDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, auth, mint string
		wantIgnored      []string
	}{
		{"unset", "", "", nil},
		{"negative", "-5", "-1", []string{"ignoring TENANT_AUTH_RATE_LIMIT", "ignoring TENANT_MINT_RATE_LIMIT"}},
		{"non-numeric", "off", "none", []string{"ignoring TENANT_AUTH_RATE_LIMIT", "ignoring TENANT_MINT_RATE_LIMIT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			rl := newTenantRateLimiter(tc.auth, tc.mint)
			if rl == nil {
				t.Fatal("limiter is nil, want the defaults applied")
			}
			out := buf.String()
			if !strings.Contains(out, "auth=6000/min, mint=600/min") {
				t.Errorf("defaults not applied, log: %q", out)
			}
			for _, want := range tc.wantIgnored {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in log: %q", want, out)
				}
			}
			if tc.wantIgnored == nil && strings.Contains(out, "ignoring") {
				t.Errorf("unset values logged as ignored: %q", out)
			}
			for i := 0; i < defaultTenantMintRateLimit; i++ {
				if !rl.AllowMint("t1") {
					t.Fatalf("mint call %d was rate limited, want %d allowed", i, defaultTenantMintRateLimit)
				}
			}
			if rl.AllowMint("t1") {
				t.Errorf("mint call %d was allowed, want the default ceiling enforced", defaultTenantMintRateLimit+1)
			}
		})
	}
}

// INCIDENT_WEBHOOK_TIMEOUT_MS still goes through parseIntOr, where a zero
// timeout must stay rejected.
func TestParseIntOrStillRejectsZero(t *testing.T) {
	for _, value := range []string{"0", "-1", "abc", ""} {
		if got := parseIntOr(value, 2000); got != 2000 {
			t.Errorf("parseIntOr(%q, 2000) = %d, want 2000", value, got)
		}
	}
	if got := parseIntOr("1500", 2000); got != 1500 {
		t.Errorf("parseIntOr(\"1500\", 2000) = %d, want 1500", got)
	}
}
