package exactjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func encode(t *testing.T, body string) string {
	t.Helper()
	var a Args
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Numbers a float64 carries must encode as they always have, or every
// approval issued before an upgrade would stop matching.
func TestOrdinaryNumbersEncodeAsBefore(t *testing.T) {
	for _, n := range []string{"0", "-0", "-0.0", "1", "10", "100.0", "0.1", "-2.50", "1e3", "1E+21", "1e-7", "123456.789",
		"9007199254740991", "9007199254740992", "1e23", "5e-324", "1.7976931348623157e308", "0.30000000000000004"} {
		body := `{"n":` + n + `,"l":[` + n + `],"o":{"x":` + n + `}}`
		var plain map[string]interface{}
		if err := json.Unmarshal([]byte(body), &plain); err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(plain)
		if got := encode(t, body); got != string(want) {
			t.Errorf("%s: got %s, want %s", n, got, want)
		}
	}
}

func TestNeighboursStayDifferent(t *testing.T) {
	for _, p := range [][2]string{
		{"9007199254740992", "9007199254740993"},
		{"9999999999999999", "10000000000000000"},
		{"1234567890123456789", "1234567890123456790"},
		{"1234567890123456789", "1234567890123456800"},
		{"-1234567890123456789", "-1234567890123456790"},
		{"18446744073709551615", "18446744073709551616"},
		{"0.1234567890123456789", "0.1234567890123456788"},
		{"1e-400", "0"},
	} {
		for _, f := range []string{`{"n":%}`, `{"n":[1,%]}`, `{"n":{"m":%}}`} {
			a, b := encode(t, strings.Replace(f, "%", p[0], 1)), encode(t, strings.Replace(f, "%", p[1], 1))
			if a == b {
				t.Errorf("%s and %s both encode as %s", p[0], p[1], a)
			}
		}
	}
}

func TestEqualValuesEncodeAlike(t *testing.T) {
	want := `{"n":1234567890123456789}`
	for _, n := range []string{"1234567890123456789", "1234567890123456789.0", "1234567890123456789.00e0", "1.234567890123456789e18", "12345678901234567890e-1"} {
		if got := encode(t, `{"n":`+n+`}`); got != want {
			t.Errorf("%s: got %s", n, got)
		}
	}
}

func TestNullAndErrors(t *testing.T) {
	var a Args
	if err := json.Unmarshal([]byte("null"), &a); err != nil || a != nil {
		t.Errorf("null: %v %v", a, err)
	}
	for _, body := range []string{`{"n":1e999}`, `{"n":1e-99999999999999999999}`, `[1]`, `"x"`} {
		if err := json.Unmarshal([]byte(body), &a); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
}

func TestHasInexact(t *testing.T) {
	for body, want := range map[string]bool{`{"a":[{"b":1234567890123456789}]}`: true, `{"a":[{"b":12}],"s":"1234567890123456789"}`: false} {
		var a Args
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			t.Fatal(err)
		}
		if got := HasInexact(a); got != want {
			t.Errorf("%s: %v", body, got)
		}
	}
}
