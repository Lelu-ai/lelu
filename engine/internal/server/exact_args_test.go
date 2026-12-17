package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
)

// GHSA-fmjv-hqgr-c6cj: integers above 2^53 were rounded before the
// fingerprint, so an approval for one number redeemed with its neighbour.

func rawPost(t *testing.T, srv *httptest.Server, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+reviewArgsKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func bigCall(n string) string {
	return fmt.Sprintf(`{"actor":"mailer","action":"send_customer_email","confidence":0.99,"args":{"account":%s,"l":[{"n":%s}]}}`, n, n)
}

func TestRedeem_LargeIntegerMustMatchExactly(t *testing.T) {
	srv, q, _, _ := newQueueCapEnv(t, 100)
	code, body := rawPost(t, srv, "/v1/agent/authorize", bigCall("1234567890123456789"))
	require.Equal(t, 200, code, body)
	page, err := q.ListPendingPage(t.Context(), 10, 0)
	require.NoError(t, err)
	require.Len(t, page.Items, 1, body)
	item := page.Items[0]
	assert.Contains(t, item.ArgsExact, `"account":1234567890123456789`, "the reviewer must be shown the number that was sent")

	require.NoError(t, q.Approve(t.Context(), item.ID, "alice", ""))
	code, body = rawPost(t, srv, "/v1/queue/"+item.ID+"/redeem", bigCall("1234567890123456790"))
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = rawPost(t, srv, "/v1/queue/"+item.ID+"/redeem", bigCall("1234567890123456789"))
	assert.Equal(t, http.StatusOK, code, body)
}

func TestResourceNumbersKeepEveryDigit(t *testing.T) {
	for lit, want := range map[string]string{
		"12345678901234567891": "12345678901234567891", "0.12345678901234567891": "12345678901234567891e-20",
		"100.0": "100", "-0.0": "0", "1e3": "1000", "0.5": "0.5",
	} {
		got, ok := canonicalNumber(lit)
		assert.True(t, ok)
		assert.Equal(t, want, got, lit)
	}
}
