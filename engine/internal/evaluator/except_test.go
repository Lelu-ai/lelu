package evaluator

import (
	"context"
	"strings"
	"testing"
)

// #224: substring patterns deny harmless names such as "undelete_backup";
// except carves those out without turning the deny into whole-word matching.
func TestShippedPolicyExceptCarveOuts(t *testing.T) {
	e := loadShippedPolicy(t)
	eval := func(action string) *Decision {
		t.Helper()
		d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "cloud_customer", Action: action, Confidence: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, a := range []string{"undelete_backup", "UndeleteBackup", "undelete", "dropdown_select", "DropdownSelect", "dropdown"} {
		if d := eval(a); !d.Allowed && !d.RequiresHumanReview {
			t.Errorf("%s: want not denied, got denied (%s)", a, d.Reason)
		}
		if denied, reason, _ := e.IsAlwaysDenied("cloud_customer", a); denied {
			t.Errorf("%s: IsAlwaysDenied = true (%s)", a, reason)
		}
	}
	for _, a := range []string{"drop_table", "droptable", "DropTable", "deleteall", "delete_user", "DeleteUser", "bulk_delete", "drop_dropdown"} {
		if d := eval(a); d.Allowed || d.RequiresHumanReview {
			t.Errorf("%s: want deny, got allowed=%v review=%v (%s)", a, d.Allowed, d.RequiresHumanReview, d.Reason)
		}
		if denied, _, _ := e.IsAlwaysDenied("cloud_customer", a); !denied {
			t.Errorf("%s: IsAlwaysDenied = false, want true", a)
		}
	}
}

func TestRuleExceptFallsThrough(t *testing.T) {
	e := New()
	policy := `
version: "1.0"
rules:
  - id: no-delete
    match: "*delete*"
    except: ["undelete_*"]
    decision: deny
  - id: review-rest
    match: "*"
    decision: human_review
roles: {}
agent_scopes:
  a:
    inherits: r
`
	if err := e.LoadPolicyBytes([]byte(policy)); err != nil {
		t.Fatal(err)
	}
	for action, wantReview := range map[string]bool{
		"undelete_backup": true,
		"UndeleteBackup":  true,
		"delete_user":     false,
		"undelete":        false, // "undelete_*" needs the underscore
	} {
		d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: action, Confidence: 1})
		if err != nil {
			t.Fatal(err)
		}
		if d.RequiresHumanReview != wantReview || d.Allowed {
			t.Errorf("%s: review=%v allowed=%v, want review=%v (%s)", action, d.RequiresHumanReview, d.Allowed, wantReview, d.Reason)
		}
		hd, err := e.Evaluate(context.Background(), AuthRequest{Action: action})
		if err != nil {
			t.Fatal(err)
		}
		if hd.RequiresHumanReview != wantReview {
			t.Errorf("human %s: review=%v, want %v (%s)", action, hd.RequiresHumanReview, wantReview, hd.Reason)
		}
	}
}

func TestRuleExceptValidation(t *testing.T) {
	for _, c := range []struct {
		except string
		want   string
	}{
		{`[""]`, "except[0] is empty"},
		{`["  "]`, "except[0] is empty"},
		{`["undelete_*", "*"]`, "except[1] \"*\" matches every action"},
		{`["**"]`, "matches every action"},
	} {
		policy := "version: \"1.0\"\nrules:\n  - id: r\n    match: \"*delete*\"\n    except: " + c.except + "\n    decision: deny\n"
		err := New().LoadPolicyBytes([]byte(policy))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("except %s: err = %v, want %q", c.except, err, c.want)
		}
	}
}

func TestRuleExceptLint(t *testing.T) {
	e := New()
	policy := `
version: "1.0"
rules:
  - id: no-delete
    match: "*delete*"
    except: ["UndeleteBackup", "restore_backup", "undelete_*"]
    decision: deny
`
	if err := e.LoadPolicyBytes([]byte(policy)); err != nil {
		t.Fatal(err)
	}
	w := strings.Join(e.PolicyWarnings(), "\n")
	for _, want := range []string{
		`rules[0] ("no-delete").except[0]: pattern "UndeleteBackup" contains uppercase letters`,
		`rules[0] ("no-delete").except[1]: "restore_backup" is not matched by the rule's match pattern "*delete*", so this exception never applies`,
	} {
		if !strings.Contains(w, want) {
			t.Errorf("warnings missing %q; got:\n%s", want, w)
		}
	}
	if strings.Contains(w, "except[2]") {
		t.Errorf("unexpected warning for except[2]:\n%s", w)
	}
}
