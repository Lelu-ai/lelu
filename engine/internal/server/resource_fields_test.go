package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResourceFields_AcceptsScalars(t *testing.T) {
	var req agentAuthorizeRequest
	require.NoError(t, json.Unmarshal([]byte(`{"resource":{
		"s":"inv-7","n":100,"f":100.0,"d":0.5,"e":1e2,"neg":-0.0,
		"big":9007199254740993,"t":true,"b":false,"z":null}}`), &req))
	assert.Equal(t, resourceFields{
		"s": "inv-7", "n": "100", "f": "100", "d": "0.5", "e": "100", "neg": "0",
		"big": "9007199254740993", "t": "true", "b": "false", "z": "",
	}, req.Resource)
}

func TestResourceFields_RejectsObjectsAndArrays(t *testing.T) {
	for body, want := range map[string]string{
		`{"resource":{"a":1,"meta":{"x":1}}}`: "'resource.meta' must be a string, number or boolean",
		`{"resource":{"ids":[1,2]}}`:          "'resource.ids' must be a string, number or boolean",
		`{"resource":{"n":1e999}}`:            "'resource.n' must be a string, number or boolean",
		`{"resource":"inv-7"}`:                "'resource' must be an object",
	} {
		var req agentAuthorizeRequest
		err := json.Unmarshal([]byte(body), &req)
		require.Error(t, err, body)
		assert.Contains(t, err.Error(), want)
	}
	var req agentAuthorizeRequest
	require.NoError(t, json.Unmarshal([]byte(`{"resource":null}`), &req))
	assert.Nil(t, req.Resource)
}

// An approval is bound to the fingerprint, so 100, 100.0 and "100" must agree,
// and a string resource must keep the fingerprint it had before.
func TestResourceFields_SameFingerprint(t *testing.T) {
	fp := func(resource string) string {
		var req agentAuthorizeRequest
		require.NoError(t, json.Unmarshal([]byte(`{"actor":"a","action":"refund","resource":`+resource+`}`), &req))
		return effectFingerprint(req)
	}
	want := effectFingerprintOf("a", "", "refund", map[string]string{"amount": "100"}, nil, "", "", nil)
	for _, r := range []string{`{"amount":"100"}`, `{"amount":100}`, `{"amount":100.0}`} {
		assert.Equal(t, want, fp(r), r)
	}
	assert.NotEqual(t, want, fp(`{"amount":101}`))
}

func TestAgentAuthorize_NumericResource(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	post := func(resource string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.handleAgentAuthorize(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize",
			strings.NewReader(`{"actor":"bot","action":"read_file","confidence":0.95,"resource":`+resource+`}`)))
		return rec
	}
	assert.Equal(t, http.StatusOK, post(`{"amount":100}`).Code)
	rec := post(`{"amount":[100]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "resource.amount")
}
