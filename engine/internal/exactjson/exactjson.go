// Package exactjson decodes JSON call arguments without changing their
// numbers.
//
// encoding/json turns every number in a map[string]any into a float64, which
// cannot hold every integer above 2^53 or every long decimal. Two calls that
// differ only in such a number then looked the same: they had one approval
// fingerprint, matched the same policy condition, and showed the reviewer a
// number neither of them sent (GHSA-fmjv-hqgr-c6cj).
package exactjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Args is a JSON object whose numbers keep the value they were sent with.
//
// A number a float64 carries unchanged decodes as float64, exactly as it
// would in a plain map, so its encoding and every fingerprint over it are the
// same as before this type existed. Any other number decodes as a json.Number
// holding one canonical spelling of the value, so equal numbers still encode
// alike however they were written.
type Args map[string]interface{}

// UnmarshalJSON implements json.Unmarshaler.
func (a *Args) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]interface{}
	if err := dec.Decode(&m); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected data after JSON object")
	}
	for k, v := range m {
		c, err := exact(v)
		if err != nil {
			return err
		}
		m[k] = c
	}
	*a = m
	return nil
}

func exact(v interface{}) (interface{}, error) {
	switch t := v.(type) {
	case json.Number:
		return Number(t.String())
	case map[string]interface{}:
		for k, c := range t {
			e, err := exact(c)
			if err != nil {
				return nil, err
			}
			t[k] = e
		}
	case []interface{}:
		for i, c := range t {
			e, err := exact(c)
			if err != nil {
				return nil, err
			}
			t[i] = e
		}
	}
	return v, nil
}

// Number returns the value of a JSON number literal: a float64 when the
// shortest decimal that identifies that float64 has the literal's value, and
// otherwise a json.Number in canonical form. Magnitudes beyond a float64 are
// an error, as they are for encoding/json.
func Number(lit string) (interface{}, error) {
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil || math.IsInf(f, 0) {
		return nil, fmt.Errorf("number %.40q is out of range", lit)
	}
	want, err := parseDecimal(lit)
	if err != nil {
		return nil, err
	}
	got, err := parseDecimal(strconv.FormatFloat(f, 'e', -1, 64))
	if err != nil {
		return nil, err
	}
	if want == got {
		return f, nil
	}
	return json.Number(want.String()), nil
}

// HasInexact reports whether v holds a number a float64 cannot carry, which
// a reader that parses JSON numbers as doubles (any browser) would change.
func HasInexact(v interface{}) bool {
	switch t := v.(type) {
	case json.Number:
		n, err := Number(t.String())
		if err != nil {
			return true
		}
		_, isFloat := n.(float64)
		return !isFloat
	case Args:
		return HasInexact(map[string]interface{}(t))
	case map[string]interface{}:
		for _, c := range t {
			if HasInexact(c) {
				return true
			}
		}
	case []interface{}:
		for _, c := range t {
			if HasInexact(c) {
				return true
			}
		}
	}
	return false
}

// decimal is sign, digits without leading or trailing zeros, and a power of
// ten: one representation per value. Zero is the zero decimal. Comparing this
// form avoids expanding an exponent a caller chose.
type decimal struct {
	neg    bool
	digits string
	exp    int
}

func parseDecimal(lit string) (decimal, error) {
	var d decimal
	s := lit
	if strings.HasPrefix(s, "-") {
		d.neg, s = true, s[1:]
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		e, err := strconv.ParseInt(s[i+1:], 10, 32)
		if err != nil {
			return decimal{}, fmt.Errorf("number %.40q has an exponent out of range", lit)
		}
		d.exp, s = int(e), s[:i]
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		d.exp -= len(s) - i - 1
		s = s[:i] + s[i+1:]
	}
	s = strings.TrimLeft(s, "0")
	trimmed := strings.TrimRight(s, "0")
	if trimmed == "" {
		return decimal{}, nil
	}
	d.exp += len(s) - len(trimmed)
	d.digits = trimmed
	return d, nil
}

// String writes integers as plain digits and everything else as an integer
// with an exponent. Only called for values in float64 range, so an integer is
// at most a few hundred digits longer than its literal.
func (d decimal) String() string {
	if d.digits == "" {
		return "0"
	}
	s := d.digits
	if d.exp > 0 {
		s += strings.Repeat("0", d.exp)
	} else if d.exp < 0 {
		s += "e" + strconv.Itoa(d.exp)
	}
	if d.neg {
		s = "-" + s
	}
	return s
}
