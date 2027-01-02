package tokens

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxDelegationDepth is how many delegations one chain may hold. A to B to C
// is two.
const MaxDelegationDepth = 5

// Delegation is the claim that makes a token a delegation token: who may use
// it, and every delegation that led to it. Only POST /v1/agent/delegate sets
// it, so a capability token from /v1/tokens/mint is never one, whatever its
// scope says.
//
// A delegation token narrows what its holder may do and never adds to it.
type Delegation struct {
	TenantID string `json:"tenant_id,omitempty"`
	// Delegatee is the agent the token was issued to.
	Delegatee string `json:"delegatee"`
	// Links are the delegations in order, the first delegator first. A call
	// must be within every link, not only the last one.
	Links []DelegationLink `json:"links"`
}

// DelegationLink is one delegation: who delegated, and which actions.
type DelegationLink struct {
	// TokenID is the token this link was issued with. Revoking it ends every
	// delegation made from it. Empty on a token's own last link, whose ID is
	// the token's jti.
	TokenID string `json:"token_id,omitempty"`
	// Delegator is the delegating agent as the engine resolved it, and
	// PolicyScope the agent_scopes name its policy is under, if mapped.
	Delegator   string `json:"delegator"`
	PolicyScope string `json:"policy_scope,omitempty"`
	// Verified, Method, Issuer, IssuerName and Subject say how the delegator
	// was proven when it delegated.
	Verified   bool   `json:"verified,omitempty"`
	Method     string `json:"method,omitempty"`
	Issuer     string `json:"issuer,omitempty"`
	IssuerName string `json:"issuer_name,omitempty"`
	Subject    string `json:"subject,omitempty"`
	// Actions are the granted action patterns.
	Actions []string `json:"actions"`
}

// MintDelegationToken creates a delegation token. The scope claim lists the
// last link's actions, as it did before the delegation claim existed.
func (s *Service) MintDelegationToken(ctx context.Context, d Delegation, actingFor string, ttl time.Duration) (*MintResult, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	return s.mint(ctx, AgentClaims{
		Scope:      strings.Join(d.Links[len(d.Links)-1].Actions, ","),
		ActingFor:  actingFor,
		Delegation: &d,
	}, ttl)
}

// ValidateDelegationToken validates raw as ValidateToken does, requires it to
// be a delegation token, and requires every delegation it was made from to be
// still in force.
func (s *Service) ValidateDelegationToken(ctx context.Context, raw string) (*AgentClaims, error) {
	claims, err := s.ValidateToken(ctx, raw)
	if err != nil {
		return nil, err
	}
	if claims.Delegation == nil {
		return nil, errors.New("tokens: not a delegation token")
	}
	if err := claims.Delegation.validate(); err != nil {
		return nil, err
	}
	last := len(claims.Delegation.Links) - 1
	for _, l := range claims.Delegation.Links[:last] {
		if err := s.checkLive(ctx, l.TokenID); err != nil {
			return nil, fmt.Errorf("delegation by %q that this one was made from: %w", l.Delegator, err)
		}
	}
	return claims, nil
}

func (d Delegation) validate() error {
	if d.Delegatee == "" || len(d.Links) == 0 {
		return errors.New("tokens: delegation needs a delegatee and at least one link")
	}
	if len(d.Links) > MaxDelegationDepth {
		return fmt.Errorf("tokens: delegation chain is longer than %d", MaxDelegationDepth)
	}
	for _, l := range d.Links {
		if l.Delegator == "" || len(l.Actions) == 0 {
			return errors.New("tokens: every delegation needs a delegator and at least one action")
		}
	}
	return nil
}
