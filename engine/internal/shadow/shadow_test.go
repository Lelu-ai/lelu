package shadow

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFingerprintDeterministic(t *testing.T) {
	req := map[string]interface{}{
		"user_agent":     "lelu-test-agent/1.0",
		"api_key_prefix": "sk_test_123",
		"actor":          "invoice_bot",
	}
	fp1 := Fingerprint(req)
	fp2 := Fingerprint(req)
	if fp1 == "" {
		t.Fatal("empty fingerprint")
	}
	if fp1 != fp2 {
		t.Fatalf("fingerprints differ: %s != %s", fp1, fp2)
	}
}

func TestDetectShadowAgent(t *testing.T) {
	req := map[string]interface{}{
		"user_agent":     "unknown-agent/1.0",
		"api_key_prefix": "sk_unknown",
		"actor":          "shadow_bot",
	}
	registry := map[string]bool{} // empty registry
	reporter := NewReporter(nil)
	detector := New(registry, reporter)

	result, err := detector.Detect(req)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	if !result.IsShadow {
		t.Fatal("expected shadow, got registered")
	}
	if result.Fingerprint == "" {
		t.Fatal("empty fingerprint in result")
	}
}

func TestDetectRegisteredAgent(t *testing.T) {
	req := map[string]interface{}{
		"user_agent":     "lelu-approved/1.0",
		"api_key_prefix": "sk_app_legit",
		"actor":          "approved_bot",
	}
	fp := Fingerprint(req)
	registry := map[string]bool{fp: true}
	reporter := NewReporter(nil)
	detector := New(registry, reporter)

	result, err := detector.Detect(req)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	if result.IsShadow {
		t.Fatal("expected registered, got shadow")
	}
	if result.Reason != "fingerprint registered" {
		t.Fatalf("unexpected reason: %s", result.Reason)
	}
}

func TestDetectAnnouncesAnAgentOncePerTenant(t *testing.T) {
	d := New(map[string]bool{}, nil)
	detect := func(tenant, actor string) bool {
		t.Helper()
		res, err := d.Detect(map[string]interface{}{"actor": actor, "tenant_id": tenant})
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsShadow {
			t.Fatalf("%s/%s: every call from an unregistered agent is a finding", tenant, actor)
		}
		return res.Announce
	}
	for i, tc := range []struct {
		tenant, actor string
		want          bool
	}{
		{"acme", "bot", true},
		{"acme", "bot", false},
		{"acme", "other", true},
		{"globex", "bot", true}, // each tenant reads its own log
		{"globex", "bot", false},
	} {
		if got := detect(tc.tenant, tc.actor); got != tc.want {
			t.Errorf("call %d (%s/%s): Announce = %v, want %v", i, tc.tenant, tc.actor, got, tc.want)
		}
	}
}

func TestDetectNeverAnnouncesARegisteredAgent(t *testing.T) {
	req := map[string]interface{}{"actor": "approved_bot"}
	res, err := New(map[string]bool{Fingerprint(req): true}, nil).Detect(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Announce {
		t.Fatal("a registered agent was announced")
	}
}

func TestShouldAnnounceAgainAfterTheInterval(t *testing.T) {
	d := New(nil, nil)
	start := time.Now()
	for _, tc := range []struct {
		after time.Duration
		want  bool
	}{
		{0, true},
		{announceEvery - time.Second, false},
		{announceEvery, true},
		{announceEvery + time.Hour, false},
	} {
		if got := d.shouldAnnounce("t", "fp", start.Add(tc.after)); got != tc.want {
			t.Errorf("after %v: %v, want %v", tc.after, got, tc.want)
		}
	}
}

// A caller that invents actor names can't grow the map past the cap, and can't
// use a full map to keep a new agent out of the log.
func TestShouldAnnounceIsBoundedAndNeverSilentWhenFull(t *testing.T) {
	d := New(nil, nil)
	start := time.Now()
	for i := 0; i < maxAnnounced; i++ {
		d.shouldAnnounce("t", fmt.Sprint(i), start)
	}
	for i := 0; i < 2; i++ {
		if !d.shouldAnnounce("t", "new", start.Add(time.Minute)) {
			t.Fatal("a new agent was not announced while the map was full")
		}
	}
	if len(d.announced) != maxAnnounced {
		t.Fatalf("remembered %d findings, cap is %d", len(d.announced), maxAnnounced)
	}
	if d.shouldAnnounce("t", "0", start.Add(time.Minute)) {
		t.Fatal("a remembered agent was announced again while the map was full")
	}
	// Once the old entries lapse they make room again.
	later := start.Add(announceEvery)
	if !d.shouldAnnounce("t", "new", later) || d.shouldAnnounce("t", "new", later) {
		t.Fatal("want the agent announced once after the map made room")
	}
	if len(d.announced) != 1 {
		t.Fatalf("lapsed entries were kept: %d", len(d.announced))
	}
}

func TestShouldAnnounceOnceUnderConcurrency(t *testing.T) {
	d := New(nil, nil)
	var wg sync.WaitGroup
	var n atomic.Int32
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d.shouldAnnounce("t", "fp", time.Now()) {
				n.Add(1)
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("announced %d times, want 1", n.Load())
	}
}
