package sync

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingLoader struct {
	mu    gosync.Mutex
	loads [][]byte
	err   error
}

func (l *recordingLoader) LoadPolicyBytes(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.loads = append(l.loads, append([]byte(nil), data...))
	return nil
}

func (l *recordingLoader) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.loads)
}

func sign(body, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestNewDefaults(t *testing.T) {
	w := New(Config{}, &recordingLoader{})
	assert.Equal(t, 30*time.Second, w.cfg.PollInterval)
	assert.Equal(t, "default", w.cfg.TenantID)

	w = New(Config{PollInterval: time.Second, TenantID: "acme"}, &recordingLoader{})
	assert.Equal(t, time.Second, w.cfg.PollInterval)
	assert.Equal(t, "acme", w.cfg.TenantID)
}

func TestPollLoadsPolicyAndUsesETag(t *testing.T) {
	var gotHeaders []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = append(gotHeaders, r.Header.Clone())
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte("policy-v1"))
	}))
	defer srv.Close()

	loader := &recordingLoader{}
	w := New(Config{ControlPlaneURL: srv.URL, TenantID: "acme", APIKey: "k123"}, loader)

	require.NoError(t, w.poll(context.Background()))
	require.Equal(t, 1, loader.count())
	assert.Equal(t, "policy-v1", string(loader.loads[0]))
	assert.Equal(t, `"v1"`, w.etag)

	require.Len(t, gotHeaders, 1)
	assert.Equal(t, "acme", gotHeaders[0].Get("X-Tenant-ID"))
	assert.Equal(t, "Bearer k123", gotHeaders[0].Get("Authorization"))
	assert.Empty(t, gotHeaders[0].Get("If-None-Match"))

	// Second poll sends the ETag, gets 304 and does not reload.
	require.NoError(t, w.poll(context.Background()))
	assert.Equal(t, 1, loader.count())
	assert.Equal(t, `"v1"`, gotHeaders[1].Get("If-None-Match"))
}

func TestPollWithoutAPIKeySendsNoAuthorization(t *testing.T) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Values("Authorization")
		_, _ = w.Write([]byte("p"))
	}))
	defer srv.Close()

	require.NoError(t, New(Config{ControlPlaneURL: srv.URL}, &recordingLoader{}).poll(context.Background()))
	assert.Empty(t, auth)
}

func TestPollRejectsNonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	loader := &recordingLoader{}
	err := New(Config{ControlPlaneURL: srv.URL}, loader).poll(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "500")
	assert.Equal(t, 0, loader.count())
}

func TestPollUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	require.Error(t, New(Config{ControlPlaneURL: url}, &recordingLoader{}).poll(context.Background()))
}

func TestPollVerifiesSignature(t *testing.T) {
	const secret = "s3cret"
	const body = "policy-body"
	var sig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sig != "" {
			w.Header().Set("X-Lelu-Signature", sig)
		}
		w.Header().Set("ETag", `"e"`)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	for name, s := range map[string]string{
		"missing":       "",
		"wrong secret":  sign(body, "other"),
		"other body":    sign("policy-bodx", secret),
		"not hex":       "zz",
		"uppercase hex": hexUpper(sign(body, secret)),
	} {
		t.Run(name, func(t *testing.T) {
			sig = s
			loader := &recordingLoader{}
			w := New(Config{ControlPlaneURL: srv.URL, HMACSecret: secret}, loader)
			err := w.poll(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "signature")
			assert.Equal(t, 0, loader.count())
			assert.Empty(t, w.etag, "a rejected policy must not be cached as current")
		})
	}

	sig = sign(body, secret)
	loader := &recordingLoader{}
	w := New(Config{ControlPlaneURL: srv.URL, HMACSecret: secret}, loader)
	require.NoError(t, w.poll(context.Background()))
	require.Equal(t, 1, loader.count())
	assert.Equal(t, body, string(loader.loads[0]))
}

func hexUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'f' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

// A policy the loader rejects leaves the ETag unchanged, so the next poll
// fetches it again instead of getting 304 for a policy that never loaded.
func TestPollLoaderErrorKeepsOldETag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"bad"`)
		_, _ = w.Write([]byte("bad policy"))
	}))
	defer srv.Close()

	loader := &recordingLoader{err: errors.New("invalid policy")}
	w := New(Config{ControlPlaneURL: srv.URL}, loader)
	w.etag = `"good"`
	err := w.poll(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid policy")
	assert.Equal(t, `"good"`, w.etag)
}

func TestStartFetchesImmediatelyAndStopsOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("p"))
	}))
	defer srv.Close()

	loader := &recordingLoader{}
	// A long interval: the only load within the test is the immediate one.
	w := New(Config{ControlPlaneURL: srv.URL, PollInterval: time.Hour}, loader)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Start(ctx)
		close(done)
	}()

	require.Eventually(t, func() bool { return loader.count() == 1 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
}

func TestStartPollsOnInterval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("p"))
	}))
	defer srv.Close()

	loader := &recordingLoader{}
	w := New(Config{ControlPlaneURL: srv.URL, PollInterval: 20 * time.Millisecond}, loader)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Start(ctx)

	require.Eventually(t, func() bool { return loader.count() >= 3 }, 5*time.Second, 10*time.Millisecond)
}

func TestVerifyHMAC(t *testing.T) {
	data := []byte("payload")
	good := sign("payload", "k")
	assert.True(t, verifyHMAC(data, "k", good))
	assert.False(t, verifyHMAC(data, "k2", good))
	assert.False(t, verifyHMAC([]byte("payloaD"), "k", good))
	assert.False(t, verifyHMAC(data, "k", ""))
	assert.False(t, verifyHMAC(data, "k", good[:len(good)-1]))
}
