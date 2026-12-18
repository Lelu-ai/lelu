package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/lelu-ai/lelu/engine/internal/exactjson"
)

// resourceFields decodes a request's `resource`: an object whose values are
// strings, numbers or booleans. Numbers and booleans become strings here, so
// policy, the approval fingerprint and the audit event all see one form and
// an approval for 100 can be redeemed with "100" or 100.0.
type resourceFields map[string]string

func (f *resourceFields) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("'resource' must be an object of string, number or boolean values")
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys) // so the error names the same field every time
	out := make(resourceFields, len(raw))
	for _, k := range keys {
		s, ok := resourceValue(raw[k])
		if !ok {
			return fmt.Errorf("'resource.%s' must be a string, number or boolean", k)
		}
		out[k] = s
	}
	*f = out
	return nil
}

// resourceValue returns the string form of one value. null stays "", as it
// was when the values could only be strings.
func resourceValue(raw json.RawMessage) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keeps integers above 2^53 exact
	var v interface{}
	if err := dec.Decode(&v); err != nil {
		return "", false
	}
	switch t := v.(type) {
	case nil:
		return "", true
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case json.Number:
		return canonicalNumber(t.String())
	default:
		return "", false
	}
}

// canonicalNumber writes a JSON number the way JavaScript's String() does for
// ordinary values: integers as plain digits, no trailing zeros, no exponent.
func canonicalNumber(lit string) (string, bool) {
	if i, err := strconv.ParseInt(lit, 10, 64); err == nil {
		return strconv.FormatInt(i, 10), true
	}
	v, err := exactjson.Number(lit)
	if err != nil {
		return "", false
	}
	n, ok := v.(float64)
	if !ok {
		// More digits than a float64 holds: keep them all.
		return v.(json.Number).String(), true
	}
	if n == 0 {
		return "0", true // -0.0
	}
	return strconv.FormatFloat(n, 'f', -1, 64), true
}
