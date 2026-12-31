package lelu

// Tests against a real engine binary, built from ../../engine/cmd/engine.
// They are skipped under -short, and when the engine cannot be built (no go
// toolchain on PATH, no engine source next to this module). Set
// LELU_ENGINE_BINARY to use an engine that is already built.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	itAgentKey    = "go-sdk-it-agent-key-0123456789abcdef"
	itReviewerKey = "go-sdk-it-reviewer-key-0123456789abcdef"
	itAdminKey    = "go-sdk-it-admin-key-0123456789abcdef"
	itActor       = "go_sdk_bot"
)

const itPolicy = `version: "1.0"
rules:
  - id: review-git-push
    actor: ` + itActor + `
    match: "git_push"
    decision: human_review
    reason: "Pushes need a human approval"
roles:
  bot:
    allow:
      - read_issue
      - git_push
agent_scopes:
  ` + itActor + `:
    inherits: bot
`

var (
	engineBuildOnce sync.Once
	engineBinPath   string
	engineBuildErr  error
	engineBuildDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if engineBuildDir != "" {
		_ = os.RemoveAll(engineBuildDir)
	}
	os.Exit(code)
}

// engineBinary returns a built engine, building it once per test run.
func engineBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("real-engine test skipped in -short mode")
	}
	engineBuildOnce.Do(func() {
		if p := os.Getenv("LELU_ENGINE_BINARY"); p != "" {
			engineBinPath = p
			return
		}
		goBin, err := exec.LookPath("go")
		if err != nil {
			engineBuildErr = fmt.Errorf("no go toolchain on PATH: %w", err)
			return
		}
		src, err := filepath.Abs(filepath.Join("..", "..", "engine"))
		if err != nil {
			engineBuildErr = err
			return
		}
		if _, err := os.Stat(filepath.Join(src, "cmd", "engine", "main.go")); err != nil {
			engineBuildErr = fmt.Errorf("engine source not found: %w", err)
			return
		}
		dir, err := os.MkdirTemp("", "lelu-go-sdk-engine-")
		if err != nil {
			engineBuildErr = err
			return
		}
		engineBuildDir = dir
		out := filepath.Join(dir, "lelu-engine")
		cmd := exec.Command(goBin, "build", "-o", out, "./cmd/engine")
		cmd.Dir = src
		if b, err := cmd.CombinedOutput(); err != nil {
			engineBuildErr = fmt.Errorf("go build ./cmd/engine: %v\n%s", err, b)
			return
		}
		engineBinPath = out
	})
	if engineBuildErr != nil {
		t.Skipf("cannot build the engine: %v", engineBuildErr)
	}
	return engineBinPath
}

type testEngine struct {
	URL string
	PID int
}

// startEngine runs the engine on a free port with its state in a temp dir and
// stops it when the test ends.
func startEngine(t *testing.T) *testEngine {
	t.Helper()
	bin := engineBinary(t)
	dir := t.TempDir()

	policy := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policy, []byte(itPolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	logs := &bytes.Buffer{}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"LISTEN_ADDR="+addr,
		"POLICY_PATH="+policy,
		"DATABASE_PATH="+filepath.Join(dir, "lelu.db"),
		"LELU_RSA_KEY_PATH="+filepath.Join(dir, "signing.pem"),
		"LELU_STATE_DIR="+dir,
		"LELU_AUDIT_STATE_PATH="+filepath.Join(dir, "audit-chain.json"),
		"LELU_AGENT_KEYS="+itActor+":"+itAgentKey,
		"LELU_REVIEWER_KEYS=alice:"+itReviewerKey,
		"LELU_ADMIN_KEY="+itAdminKey,
		"LELU_STRICT_AUTH=true",
		"JWT_SIGNING_KEY=go-sdk-it-jwt-signing-key-0123456789",
		"VAULT_KEY=go-sdk-it-vault-key-0123456789abcdef",
		"CONFIDENCE_ALLOW_UNVERIFIED=true",
		"BEHAVIORAL_ANALYTICS_ENABLED=false",
		"REDIS_ADDR=",
	)
	cmd.Stdout = nil // the audit log
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start engine: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
		if t.Failed() {
			t.Logf("engine log:\n%s", logs.String())
		}
	})

	url := "http://" + addr
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := http.Get(url + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case <-exited:
			t.Fatalf("engine exited at startup:\n%s", logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine did not become healthy:\n%s", logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	return &testEngine{URL: url, PID: cmd.Process.Pid}
}

// approveAsReviewer approves a review with the reviewer key, as a human would
// from the dashboard or the CLI.
func approveAsReviewer(e *testEngine, reviewID string) error {
	req, err := http.NewRequest(http.MethodPost, e.URL+"/v1/queue/"+reviewID+"/approve", strings.NewReader(`{"note":"looks right"}`))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+itReviewerKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("approve: HTTP %d", resp.StatusCode)
	}
	return nil
}

func TestRealEngine_AuthorizeAndReview(t *testing.T) {
	e := startEngine(t)
	ctx := context.Background()
	c := NewClient(ClientConfig{BaseURL: e.URL, APIKey: itAgentKey})

	// Allowed, with a provider confidence signal.
	read, err := c.Authorize(ctx, AuthorizeRequest{
		Tool:   "read_issue",
		Actor:  itActor,
		Signal: &ConfidenceSignal{Provider: "local", TokenProbabilities: []float64{0.97, 0.99, 0.98}},
		Args:   map[string]interface{}{"number": 42},
	})
	if err != nil {
		t.Fatalf("authorize read_issue: %v", err)
	}
	if !read.Allowed() || read.TraceID == "" || !read.ProviderSignalPresent || read.ConfidenceUsed < 0.9 {
		t.Fatalf("read_issue: want allowed with a provider signal, got %+v", read)
	}
	if !read.ActorVerified {
		t.Fatalf("the named agent key should verify the actor: %+v", read)
	}

	// Not in the actor's scope.
	drop, err := c.Authorize(ctx, AuthorizeRequest{Tool: "drop_database", Actor: itActor, Confidence: ptr(0.95)})
	if err != nil {
		t.Fatalf("authorize drop_database: %v", err)
	}
	if drop.Allowed() || drop.Decision != "deny" || drop.Reason == "" {
		t.Fatalf("drop_database: want deny with a reason, got %+v", drop)
	}

	// Human review, then wait, approve and redeem.
	push := AuthorizeRequest{
		Tool:       "git_push",
		Actor:      itActor,
		Confidence: ptr(0.95),
		Resource:   map[string]string{"repo": "acme/api"},
		Args:       map[string]interface{}{"branch": "fix-login"},
	}
	held, err := c.Authorize(ctx, push)
	if err != nil {
		t.Fatalf("authorize git_push: %v", err)
	}
	if !held.RequiresHumanReview() || held.ReviewID == "" {
		t.Fatalf("git_push: want human_review with a review ID, got %+v", held)
	}

	pending, err := c.WaitForReview(ctx, held.ReviewID, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("wait (pending): %v", err)
	}
	if !pending.Pending() || pending.Action != "git_push" || pending.Actor != itActor {
		t.Fatalf("want the pending item, got %+v", pending)
	}

	// The agent's own key cannot approve.
	if err := func() error {
		req, _ := http.NewRequest(http.MethodPost, e.URL+"/v1/queue/"+held.ReviewID+"/approve", strings.NewReader(`{"resolved_by":"bot"}`))
		req.Header.Set("Authorization", "Bearer "+itAgentKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return errors.New("the agent key approved its own review")
		}
		return nil
	}(); err != nil {
		t.Fatal(err)
	}

	approved := make(chan error, 1)
	go func() {
		time.Sleep(700 * time.Millisecond)
		approved <- approveAsReviewer(e, held.ReviewID)
	}()
	// Longer than the client's 5s default Timeout would allow if it applied,
	// but the approval arrives well before.
	item, err := c.WaitForReview(ctx, held.ReviewID, 20*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if err := <-approved; err != nil {
		t.Fatal(err)
	}
	if !item.Approved() || item.ResolvedBy != "alice" {
		t.Fatalf("want approved by alice, got %+v", item)
	}

	// A different push is refused, and does not spend the approval.
	tampered := push
	tampered.Args = map[string]interface{}{"branch": "main"}
	refused, err := c.RedeemReview(ctx, held.ReviewID, tampered)
	if err != nil {
		t.Fatalf("redeem tampered: %v", err)
	}
	if refused.Allowed || refused.Reason == "" {
		t.Fatalf("tampered redeem: want refused with a reason, got %+v", refused)
	}

	// The approved push redeems, once. Confidence is not part of the binding.
	push.Confidence = ptr(0.8)
	ok, err := c.WaitAndRedeem(ctx, held.ReviewID, push, 5*time.Second)
	if err != nil {
		t.Fatalf("wait and redeem: %v", err)
	}
	if !ok.Allowed || ok.ReviewID != held.ReviewID || ok.TraceID == "" {
		t.Fatalf("redeem: want allowed, got %+v", ok)
	}
	again, err := c.RedeemReview(ctx, held.ReviewID, push)
	if err != nil {
		t.Fatalf("second redeem: %v", err)
	}
	if again.Allowed {
		t.Fatalf("an approval must redeem only once, got %+v", again)
	}

	// The deprecated wrapper reaches the engine too.
	legacy, err := c.AgentAuthorize(ctx, AgentAuthRequest{Actor: itActor, Action: "read_issue", Confidence: 0.95})
	if err != nil {
		t.Fatalf("agent authorize: %v", err)
	}
	if !legacy.Allowed() || legacy.TraceID == "" || legacy.ConfidenceUsed != 0.95 {
		t.Fatalf("agent authorize: want allowed, got %+v", legacy)
	}
}

func TestRealEngine_ReviewerCalls(t *testing.T) {
	e := startEngine(t)
	ctx := context.Background()
	agent := NewClient(ClientConfig{BaseURL: e.URL, APIKey: itAgentKey})
	reviewer := NewClient(ClientConfig{BaseURL: e.URL, APIKey: itReviewerKey})
	hold := func(branch string) (AuthorizeRequest, string) {
		t.Helper()
		req := AuthorizeRequest{Tool: "git_push", Actor: itActor, Args: map[string]interface{}{"branch": branch}, Confidence: ptr(0.95)}
		d, err := agent.Authorize(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if !d.RequiresHumanReview() || d.ReviewID == "" {
			t.Fatalf("want human_review, got %+v", d)
		}
		return req, d.ReviewID
	}

	// Denied: listed, then not redeemable.
	req, id := hold("one")
	page, err := reviewer.ListPendingReviews(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != id {
		t.Fatalf("want the held review, got %+v", page)
	}
	if err := reviewer.DenyReview(ctx, id, ResolveOptions{Note: "no"}); err != nil {
		t.Fatal(err)
	}
	if res, err := agent.WaitAndRedeem(ctx, id, req, time.Second); err != nil || res.Allowed {
		t.Fatalf("a denied review must not redeem, got %+v, %v", res, err)
	}

	// The agent's own key can do none of this.
	req, id = hold("two")
	var engErr *EngineError
	if _, err := agent.ApproveReview(ctx, id, ApproveOptions{ResolveOptions: ResolveOptions{ResolvedBy: "alice"}}); !errors.As(err, &engErr) || engErr.Status != http.StatusForbidden {
		t.Fatalf("the agent key approved its own review: %v", err)
	}
	if _, err := agent.ListPendingReviews(ctx); !errors.As(err, &engErr) || engErr.Status != http.StatusForbidden {
		t.Fatalf("the agent key listed the queue: %v", err)
	}

	// Approved with a standing grant, by a reviewer key beside the client's own.
	res, err := agent.ApproveReview(ctx, id, ApproveOptions{
		ResolveOptions: ResolveOptions{ReviewerKey: itReviewerKey, Note: "ok"},
		Scope:          ApproveSameCall, TTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || !res.ReviewerAuthenticated || res.ResolvedBy != "alice" || res.Grant == nil || res.Grant.ReviewID != id {
		t.Fatalf("want an approval with a grant, got %+v", res)
	}

	// A changed request is refused, and the reason names what changed.
	changed := req
	changed.Actor = "other_bot"
	refused, err := agent.RedeemReview(ctx, id, changed)
	if err != nil {
		t.Fatal(err)
	}
	if refused.Allowed || !strings.HasSuffix(refused.Reason, "(different: actor)") {
		t.Fatalf("got %+v", refused)
	}

	if ok, err := agent.WaitAndRedeem(ctx, id, req, time.Second); err != nil || !ok.Allowed {
		t.Fatalf("redeem: got %+v, %v", ok, err)
	}
	report, err := agent.ReportExecution(ctx, id, ExecutionReport{Status: ExecutionSucceeded, OutputHash: "sha256:1"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != ExecutionSucceeded || report.OutputHash != "sha256:1" || report.ReportedAt == nil {
		t.Fatalf("got %+v", report)
	}

	// The grant covers the same call until it is revoked.
	if d, err := agent.Authorize(ctx, req); err != nil || !d.Allowed() {
		t.Fatalf("want the grant to allow the same call, got %+v, %v", d, err)
	}
	grants, err := reviewer.ListGrants(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].ID != res.Grant.ID {
		t.Fatalf("want the one grant, got %+v", grants)
	}
	revoked, err := reviewer.RevokeGrant(ctx, res.Grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.RevokedAt == nil {
		t.Fatalf("want a revoked grant, got %+v", revoked)
	}
	if grants, err := reviewer.ListGrants(ctx, true); err != nil || len(grants) != 0 {
		t.Fatalf("want no active grant, got %+v, %v", grants, err)
	}
	if d, err := agent.Authorize(ctx, req); err != nil || !d.RequiresHumanReview() {
		t.Fatalf("want human_review after the revoke, got %+v, %v", d, err)
	}
}

func TestRealEngine_WrongKeyIsAnEngineError(t *testing.T) {
	e := startEngine(t)
	c := NewClient(ClientConfig{BaseURL: e.URL, APIKey: "not-a-key"})
	_, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "read_issue", Actor: itActor})
	var engErr *EngineError
	if !errors.As(err, &engErr) || engErr.Status != http.StatusUnauthorized {
		t.Fatalf("want a 401 EngineError, got %v", err)
	}
}

func ptr[T any](v T) *T { return &v }
