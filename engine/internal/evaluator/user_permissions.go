package evaluator

import (
	"fmt"
	"sort"
	"strings"
)

// On-behalf-of authorization (#231).
//
// When an agent acts for a user, the engine verifies the user's token
// (X-Lelu-User-Token) and the policy sees the user as user (CEL),
// input.user (Rego) and context.user (Cedar), with the same fields as agent
// (see identity.go) plus present (a verified user token came with the call).
// user_absent (context.user_absent, input.user_absent) is true when none did:
// the agent runs in the background with no user present.
//
// A YAML policy can also say what each user may do, so a call is allowed
// only when the agent's policy and the user's permissions both allow it:
//
//	user_permissions:
//	  roles_claim: groups          # the user token claim naming the roles
//	  roles:
//	    billing-admins: {allow: ["refund_*", "read_*"]}
//	    support:        {allow: ["read_*"], deny: ["read_ssn"]}
//	  default: deny                # an action none of the user's roles allows
//	  absent_user: human_review    # a call with no verified user
//
// The agent's decision and the user's are combined, the stricter winning:
//
//	user denies          deny
//	user needs review    human_review, unless the agent already denies
//	user allows          the agent's decision
//
// A deny pattern in any of the user's roles wins over an allow in another.
// The user layer applies to YAML policies; a Rego or Cedar policy reads
// input.user / context.user and writes the intersection itself.

// UserPermissions is the user_permissions policy section.
type UserPermissions struct {
	// RolesClaim names the claim holding the user's roles: a list, or a
	// space-separated string (an OAuth scope claim). Default "roles".
	RolesClaim string `yaml:"roles_claim,omitempty"`
	// Roles maps a role (a value of RolesClaim) to the actions it allows
	// and denies.
	Roles map[string]Role `yaml:"roles"`
	// Default is the user's decision for an action none of their roles
	// allows: deny (default) or human_review.
	Default string `yaml:"default,omitempty"`
	// AbsentUser is the decision when no verified user came with the call:
	// allow (default, so calls without a user token behave as before),
	// human_review or deny.
	AbsentUser string `yaml:"absent_user,omitempty"`
}

func validateUserPermissions(u *UserPermissions) error {
	if u == nil {
		return nil
	}
	switch u.Default {
	case "", "deny", "human_review":
	default:
		return fmt.Errorf("user_permissions.default %q is not one of deny, human_review", u.Default)
	}
	switch u.AbsentUser {
	case "", "allow", "deny", "human_review":
	default:
		return fmt.Errorf("user_permissions.absent_user %q is not one of allow, deny, human_review", u.AbsentUser)
	}
	return nil
}

// userRoles reads the user's roles from their claims.
func (u *UserPermissions) userRoles(claims map[string]interface{}) []string {
	claim := u.RolesClaim
	if claim == "" {
		claim = "roles"
	}
	var out []string
	switch v := claims[claim].(type) {
	case string:
		out = strings.Fields(v)
	case []interface{}:
		for _, e := range v {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, v...)
	}
	sort.Strings(out)
	return out
}

// userOutcome is what the user layer says about a request.
type userOutcome int

const (
	userAllow userOutcome = iota
	userReview
	userDeny
)

// userDecision applies user_permissions to req.
func (p *Policy) userDecision(req AgentAuthRequest) (userOutcome, string) {
	u := p.UserPermissions
	if u == nil {
		return userAllow, ""
	}
	if !req.User.Verified {
		switch u.AbsentUser {
		case "deny":
			return userDeny, "no verified user is present (user_permissions.absent_user: deny)"
		case "human_review":
			return userReview, "no verified user is present (user_permissions.absent_user: human_review)"
		}
		return userAllow, ""
	}
	act := newActionName(req.Action)
	roles := u.userRoles(req.User.Claims)
	for _, r := range roles {
		role, ok := u.Roles[r]
		if !ok {
			continue
		}
		for _, d := range role.Deny {
			if p.match(d, act) {
				return userDeny, fmt.Sprintf("user %q may not %q: denied by role %q pattern %q", req.User.ID, req.Action, r, d)
			}
		}
	}
	for _, r := range roles {
		role, ok := u.Roles[r]
		if !ok {
			continue
		}
		for _, a := range role.Allow {
			if p.match(a, act) {
				return userAllow, ""
			}
		}
	}
	if u.Default == "human_review" {
		return userReview, fmt.Sprintf("none of user %q's roles allows %q; a human must approve acting for them", req.User.ID, req.Action)
	}
	return userDeny, fmt.Sprintf("user %q may not %q: none of their roles (%s) allows it", req.User.ID, req.Action, strings.Join(roles, ", "))
}

// intersectUser combines the agent's decision with the user's: the call is
// allowed only when both allow it.
func intersectUser(d *Decision, o userOutcome, reason string) *Decision {
	if o == userAllow {
		return d
	}
	agentDenies := !d.Allowed && !d.RequiresHumanReview && d.DowngradedScope == ""
	if agentDenies {
		return d
	}
	if o == userReview && d.RequiresHumanReview {
		d.Reason += "; " + reason
		// The user's permissions want a person too, so the agent rule's
		// auto_approve (#380) can't settle the review on its own.
		d.AutoApprove = ""
		return d
	}
	out := &Decision{Allowed: false, Reason: reason, PolicyDigest: d.PolicyDigest, MatchedRule: d.MatchedRule}
	if out.MatchedRule == "" {
		out.MatchedRule = "default"
	}
	if o == userReview {
		out.RequiresHumanReview = true
	}
	return out
}
