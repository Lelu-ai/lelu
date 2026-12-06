package server

import (
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/lelu-ai/lelu/engine/internal/mcpauth"
)

type recordedRouteMux struct {
	patterns []string
	seen     map[string]int
}

func newRecordedRouteMux() *recordedRouteMux {
	return &recordedRouteMux{seen: make(map[string]int)}
}

func (m *recordedRouteMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.seen[pattern]++
}

func (m *recordedRouteMux) Handle(pattern string, _ http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.seen[pattern]++
}

// TestAllRegisteredRoutesClassified enumerates every route registered by a
// fully-featured Handler (including conditional OIDC/MCP discovery and
// mcpauth OAuth routes) and verifies that:
//   - every registered route has an explicit entry in routePolicies,
//   - no route is registered more than once,
//   - every RoutePolicy is well-formed (either Public or >=1 valid class),
//   - routePolicies contains no stale/unregistered entries.
func TestAllRegisteredRoutesClassified(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite3: %v", err)
	}
	defer db.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	mcpSrv, err := mcpauth.New(mcpauth.Config{
		DB:         db,
		SigningKey: key,
		Issuer:     "https://lelu.test",
	})
	if err != nil {
		t.Fatalf("mcpauth.New: %v", err)
	}

	h := &Handler{
		advertiseAS: true,
		mcpAuth:     mcpSrv,
	}

	rec := newRecordedRouteMux()
	h.registerRoutesOn(rec)

	if len(rec.patterns) == 0 {
		t.Fatal("expected registered routes, got 0")
	}

	for pattern, count := range rec.seen {
		if count > 1 {
			t.Errorf("duplicate route registration detected: %q (%d times)", pattern, count)
		}
		policy, ok := routePolicies[pattern]
		if !ok {
			t.Errorf("unclassified route registered on mux: %q — add an explicit RoutePolicy in route_auth.go", pattern)
			continue
		}
		if policy.Public && len(policy.AllowedClasses) > 0 {
			t.Errorf("conflicting policy for %q: Public=true must not also specify AllowedClasses", pattern)
		}
		if !policy.Public && len(policy.AllowedClasses) == 0 {
			t.Errorf("empty AllowedClasses for non-public route %q", pattern)
		}
		for _, c := range policy.AllowedClasses {
			if !c.Valid() {
				t.Errorf("invalid CredentialClass %q in routePolicies[%q]", c, pattern)
			}
		}
	}

	for pattern := range routePolicies {
		if rec.seen[pattern] == 0 {
			t.Errorf("routePolicies contains %q which was not registered on mux", pattern)
		}
	}
}

func TestAuthorizeRoute_DefaultDenyAndRoleMatrix(t *testing.T) {
	agent := Principal{Class: ClassAgent, CredentialName: "agent-1"}
	reviewer := Principal{Class: ClassReviewer, CredentialName: "alice"}
	admin := Principal{Class: ClassAdmin, CredentialName: "admin"}
	unknown := Principal{Class: CredentialClass("superadmin")}
	empty := Principal{}

	for _, p := range []Principal{agent, reviewer, admin, unknown, empty} {
		if ok, _ := AuthorizeRoute("GET /v1/nonexistent-unclassified", p, false); ok {
			t.Fatalf("expected unclassified route to deny %+v", p)
		}
	}

	for pattern, policy := range routePolicies {
		t.Run(pattern, func(t *testing.T) {
			if policy.Public {
				for _, p := range []Principal{agent, reviewer, admin, unknown, empty} {
					if ok, reason := AuthorizeRoute(pattern, p, false); !ok {
						t.Fatalf("public route %q denied %+v: %s", pattern, p, reason)
					}
				}
				return
			}

			if ok, _ := AuthorizeRoute(pattern, unknown, false); ok {
				t.Fatalf("route %q allowed unknown class", pattern)
			}
			if ok, _ := AuthorizeRoute(pattern, empty, false); ok {
				t.Fatalf("route %q allowed empty principal", pattern)
			}

			wantAllowed := map[CredentialClass]bool{}
			for _, c := range policy.AllowedClasses {
				wantAllowed[c] = true
			}

			for _, p := range []Principal{agent, reviewer, admin} {
				got, _ := AuthorizeRoute(pattern, p, false)
				if got != wantAllowed[p.Class] {
					t.Errorf("AuthorizeRoute(%q, %s) = %v, want %v", pattern, p.Class, got, wantAllowed[p.Class])
				}
			}
		})
	}

	if ok, _ := AuthorizeRoute("GET /metrics", agent, false); ok {
		t.Fatal("GET /metrics should deny agent when metricsPublic=false")
	}
	if ok, _ := AuthorizeRoute("GET /metrics", empty, true); !ok {
		t.Fatal("GET /metrics should allow when metricsPublic=true")
	}
}

func TestPolicyMux_Enforces403ForUnauthorizedClass(t *testing.T) {
	h := &Handler{}
	mux := http.NewServeMux()
	pm := &policyMux{handler: h, inner: mux}

	called := false
	pm.HandleFunc("PUT /v1/policy", func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPut, "/v1/policy", nil)
	req = req.WithContext(withPrincipal(req.Context(), Principal{Class: ClassAgent, CredentialName: "bot"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent on PUT /v1/policy, got %d", rec.Code)
	}
	if called {
		t.Fatal("protected handler executed despite 403")
	}

	req2 := httptest.NewRequest(http.MethodPut, "/v1/policy", nil)
	req2 = req2.WithContext(withPrincipal(req2.Context(), Principal{Class: ClassAdmin, CredentialName: "ops"}))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK || !called {
		t.Fatalf("expected 200 for admin on PUT /v1/policy, got %d (called=%v)", rec2.Code, called)
	}
}
