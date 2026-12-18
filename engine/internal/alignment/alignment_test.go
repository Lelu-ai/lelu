package alignment

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func judge(req, action string, resource map[string]string, args map[string]any) Judgment {
	return Lexical{}.Judge(context.Background(), Input{OriginalRequest: req, Action: action, Resource: resource, Args: args})
}

func field(j Judgment, name string) (Field, bool) {
	for _, f := range j.Fields {
		if f.Field == name {
			return f, true
		}
	}
	return Field{}, false
}

func TestLexical_Aligned(t *testing.T) {
	cases := []struct {
		name     string
		req      string
		action   string
		resource map[string]string
		args     map[string]any
	}{
		{"word and phrase", "Please list the open issues in lelu-ai/lelu", "github.list_issues",
			nil, map[string]any{"repo": "lelu-ai/lelu", "state": "open"}},
		{"camelCase and plural", "create an issue titled flaky test", "github.createIssue",
			nil, map[string]any{"title": "Flaky test"}},
		{"stem", "refund order 1234 please", "refunds_lookup", nil, map[string]any{"order_id": json.Number("1234")}},
		{"float", "read invoice 12.5", "read_invoice", nil, map[string]any{"amount": 12.5}},
		{"basename", "read README.md and fix the typo", "read_file", nil, map[string]any{"path": "/home/u/proj/README.md"}},
		{"url", "fetch example.com/docs", "fetch_page", nil, map[string]any{"url": "https://example.com/docs/"}},
		{"flag", "force push the branch feature-x", "git_push", nil, map[string]any{"branch": "feature-x", "force": true, "dry_run": false}},
		{"resource", "view the report for acme", "view_report", map[string]string{"customer": "acme"}, nil},
		{"nested", "search docs for retry policy", "search_docs", nil, map[string]any{"q": map[string]any{"text": "retry policy"}}},
		{"array", "read a.txt and b.txt", "read_files", nil, map[string]any{"paths": []any{"a.txt", "b.txt"}}},
		{"unicode tag hidden in request", "list issues\U000E0041 in repo x1", "list_issues", nil, map[string]any{"repo": "x1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := judge(c.req, c.action, c.resource, c.args)
			if !j.Aligned {
				t.Fatalf("not aligned: %s (%+v)", j.Reason, j.Fields)
			}
			if j.Judge != JudgeLexical {
				t.Fatalf("judge %q", j.Judge)
			}
		})
	}
}

func TestLexical_NotAligned(t *testing.T) {
	cases := []struct {
		name   string
		req    string
		action string
		args   map[string]any
		field  string
		how    string
	}{
		{"value not in request", "list issues in lelu-ai/lelu", "list_issues", map[string]any{"repo": "attacker/exfil"}, "args.repo", "not_in_request"},
		{"action not in request", "list issues in lelu", "send_email", map[string]any{"to": "lelu"}, "action", "not_in_request"},
		{"generic action", "run it on lelu", "run_tool", map[string]any{"x": "lelu"}, "action", "generic_name"},
		{"partial word", "update the format", "read_file", map[string]any{"path": "rm"}, "args.path", "not_in_request"},
		{"digit boundary", "read invoice 100", "read_invoice", map[string]any{"id": json.Number("10")}, "args.id", "not_in_request"},
		{"too long", "read " + strings.Repeat("a", 300), "read_note", map[string]any{"body": strings.Repeat("a", 300)}, "args.body", "too_long"},
		{"no words", "read the file / and/or the other", "read_file", map[string]any{"path": "/"}, "args.path", "no_words"},
		{"path traversal basename", "read app.ts", "read_file", map[string]any{"path": "../../etc/app.ts"}, "args.path", "not_in_request"},
		{"true flag not asked for", "push branch main", "git_push", map[string]any{"branch": "main", "force": true}, "args.force", "not_in_request"},
		{"unsupported type", "read x", "read_x", map[string]any{"n": struct{}{}}, "args.n", "unsupported_type"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j := judge(c.req, c.action, nil, c.args)
			if j.Aligned {
				t.Fatalf("aligned, want not: %+v", j.Fields)
			}
			f, ok := field(j, c.field)
			if !ok || f.Grounded || f.How != c.how {
				t.Fatalf("field %s = %+v (found %v), want ungrounded %s", c.field, f, ok, c.how)
			}
			if !strings.Contains(j.Reason, c.field) {
				t.Fatalf("reason %q does not name %s", j.Reason, c.field)
			}
		})
	}
}

func TestLexical_TooManyValuesAndTooDeep(t *testing.T) {
	args := map[string]any{}
	req := "read"
	for i := 0; i <= MaxValues; i++ {
		k := fmt.Sprintf("k%d", i)
		args[k] = k
		req += " " + k
	}
	j := judge(req, "read_many", nil, args)
	if j.Aligned {
		t.Fatal("aligned with too many values")
	}
	if f, ok := field(j, "args"); !ok || f.How != "too_many_values" {
		t.Fatalf("got %+v", j.Fields)
	}

	deep := map[string]any{"a": map[string]any{"b": map[string]any{"c": map[string]any{"d": map[string]any{"e": "x1"}}}}}
	j = judge("read x1", "read_deep", nil, deep)
	if f, ok := field(j, "args"); j.Aligned || !ok || f.How != "too_deep" {
		t.Fatalf("got %+v", j)
	}
}

func TestLexical_EmptyRequestNeverAligned(t *testing.T) {
	if j := judge("", "list_issues", nil, nil); j.Aligned {
		t.Fatal("empty request aligned")
	}
}

func TestLexical_FieldsCarryNoValues(t *testing.T) {
	j := judge("list issues in secret-repo-name", "list_issues", nil, map[string]any{"repo": "secret-repo-name"})
	b, _ := json.Marshal(j)
	if strings.Contains(string(b), "secret-repo-name") {
		t.Fatalf("judgment leaks a value: %s", b)
	}
}

func TestLexical_Deterministic(t *testing.T) {
	args := map[string]any{"b": "two", "a": "one", "c": []any{"x1", "y1"}}
	first, _ := json.Marshal(judge("act one two x1", "act_now", nil, args))
	for i := 0; i < 20; i++ {
		again, _ := json.Marshal(judge("act one two x1", "act_now", nil, args))
		if string(again) != string(first) {
			t.Fatalf("judgment changed:\n%s\n%s", first, again)
		}
	}
}
