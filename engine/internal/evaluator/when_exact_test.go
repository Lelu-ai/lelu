package evaluator

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/exactjson"
)

// GHSA-fmjv-hqgr-c6cj: a condition on an exact large integer also matched the
// integers that round to the same double.
func TestWhen_LargeIntegersCompareExactly(t *testing.T) {
	env, err := whenEnv()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		src, args string
		want      bool
	}{
		{`args.n == 1234567890123456789`, `{"n":1234567890123456789}`, true},
		{`args.n == 1234567890123456789`, `{"n":1234567890123456790}`, false},
		{`args.n in [1234567890123456789, 42]`, `{"n":1234567890123456790}`, false},
		{`args.n in [1234567890123456789, 42]`, `{"n":42}`, true},
		{`args.o.l[0] == 18446744073709551615u`, `{"o":{"l":[18446744073709551615]}}`, true},
		{`args.o.l[0] == 18446744073709551615u`, `{"o":{"l":[18446744073709551614]}}`, false},
		{`args.n > 500`, `{"n":1234567890123456789}`, true},
		{`args.n > 500`, `{"n":123456789012345678901234567890}`, true},
		{`args.n > 500.5`, `{"n":18446744073709551615}`, true},
		{`args.n < 0`, `{"n":-1234567890123456789}`, true},
	} {
		w, err := compileWhen(env, c.src)
		if err != nil {
			t.Fatal(err)
		}
		var args exactjson.Args
		if err := json.Unmarshal([]byte(c.args), &args); err != nil {
			t.Fatal(err)
		}
		got, err := w.eval(context.Background(), whenInput{args: args})
		if err != nil || got != c.want {
			t.Errorf("%s with %s: %v, %v; want %v", c.src, c.args, got, err, c.want)
		}
	}
}

// The refund limit reads the amount as a float; a number kept exact must not
// slip past it.
func TestNumericArg_ExactNumber(t *testing.T) {
	var args exactjson.Args
	if err := json.Unmarshal([]byte(`{"amount":1234567890123456789}`), &args); err != nil {
		t.Fatal(err)
	}
	if f, ok := numericArg(args, "amount"); !ok || f < 1e18 {
		t.Errorf("got %v, %v", f, ok)
	}
}
