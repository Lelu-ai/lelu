package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/lelu-ai/lelu/engine/internal/alignment"
	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// Task-aligned auto-approve (#380). A call held for human review by a policy
// rule with auto_approve: task_aligned is approved without a reviewer only
// when nothing but that rule asked for a person, the call is low risk, and
// the judge finds it grounded in the user's original request. The threat
// model is docs/TASK_ALIGNED_AUTO_APPROVE.md; read it before loosening any
// of the exclusions below.

// Exclusion causes, as they appear in task_alignment.excluded.
const (
	excludeNoOriginalRequest      = "no_original_request"
	excludeOriginalRequestTooLong = "original_request_too_long"
	excludeOriginalRequestInject  = "original_request_injection"
	excludeOriginalRequestScreen  = "original_request_unscreened"
	excludeOutcomeDeny            = "outcome_deny"
	excludeOutcomeReadOnly        = "outcome_read_only"
	excludeConfidenceSource       = "confidence_source"
	excludeConfidence             = "confidence"
	excludeRisk                   = "risk"
	excludeCriticality            = "criticality"
	excludeDestructive            = "destructive"
	excludeMCPTool                = "mcp_tool"
	excludeSessionTaint           = "session_taint"
	excludeInjection              = "injection"
	excludeQuorum                 = "quorum"
	excludeRecentDenials          = "recent_denials"
	excludeActorUnverified        = "actor_unverified"
	excludeDataflow               = "dataflow"
	excludeDelegation             = "delegation"
)

// autoApproveFacts is everything the exclusions read, gathered from the
// decision pipeline so the rules below are one pure function.
type autoApproveFacts struct {
	outcome           decisionOutcome // merged outcome before auto-approve
	confidenceSource  confidence.Source
	confidenceOutcome decisionOutcome
	riskOutcome       decisionOutcome
	criticality       float64
	destructive       bool
	mcpOutcome        decisionOutcome
	taintEscalated    bool
	sessionTainted    bool
	injection         bool
	approvalsRequired int
	recentDenials     int
	request           string
	requestInjection  bool // the screen scored the original request above 0
	requestUnscreened bool // the screen failed on the original request
	// actorUnverified: LELU_REQUIRE_VERIFIED_ACTOR=review held the call
	// because no token proved who the agent is (#230).
	actorUnverified bool
	// dataflow: the MCP proxy recognized a canary token, a secret or text
	// from tool output in the arguments (#219).
	dataflow bool
	// delegation: the policy of an agent that delegated this call asks for
	// more than the agent's own does.
	delegation bool
}

// autoApproveExclusions lists every cause that rules auto-approval out. An
// empty list means only the judge's verdict is left to decide.
func autoApproveExclusions(f autoApproveFacts) []string {
	var out []string
	add := func(cond bool, cause string) {
		if cond {
			out = append(out, cause)
		}
	}
	add(strings.TrimSpace(f.request) == "", excludeNoOriginalRequest)
	add(len(f.request) > alignment.MaxRequestBytes, excludeOriginalRequestTooLong)
	add(f.requestInjection, excludeOriginalRequestInject)
	add(f.requestUnscreened, excludeOriginalRequestScreen)
	// Only a review is ever relaxed: never a deny or a read_only downgrade.
	add(f.outcome == outcomeDeny, excludeOutcomeDeny)
	add(f.outcome == outcomeReadOnly, excludeOutcomeReadOnly)
	// A consistency block, a self-reported number or no signal is lower
	// assurance than provider log-probs (#253, #378).
	add(f.confidenceSource != confidence.SourceLogProbs, excludeConfidenceSource)
	add(f.confidenceOutcome != outcomeAllow, excludeConfidence)
	add(f.riskOutcome != outcomeAllow, excludeRisk)
	add(f.criticality > criticalityLow, excludeCriticality)
	add(f.destructive, excludeDestructive)
	add(f.mcpOutcome != outcomeAllow, excludeMCPTool)
	add(f.taintEscalated || f.sessionTainted, excludeSessionTaint)
	add(f.injection, excludeInjection)
	add(f.approvalsRequired > 1, excludeQuorum)
	add(f.recentDenials > 0, excludeRecentDenials)
	add(f.actorUnverified, excludeActorUnverified)
	add(f.dataflow, excludeDataflow)
	add(f.delegation, excludeDelegation)
	return out
}

// destructiveWords name actions that destroy, take over or move money.
// Matched as whole words of the action name and of command-like arguments,
// regardless of any criticality rule: a policy can lower an action's
// criticality, but not make delete_* eligible for auto-approve.
var destructiveWords = []string{
	"delete", "drop", "truncate", "purge", "wipe", "destroy", "erase", "remove", "rm", "rmdir",
	"terminate", "kill", "reset", "revoke", "disable", "uninstall", "overwrite", "force",
	"shred", "mkfs", "dd", "chmod", "chown", "sudo", "su", "root", "admin", "grant",
	"approve", "refund", "transfer", "payment", "pay", "wire", "charge", "exec", "shell", "eval",
}

// commandArgKeys are argument names whose value is code or a command.
var commandArgKeys = map[string]bool{
	"command": true, "cmd": true, "script": true, "sql": true, "query": true, "code": true, "shell": true,
}

func hasDestructiveWord(s string) bool {
	tokens := strings.FieldsFunc(evaluator.NormalizeName(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, t := range tokens {
		for _, w := range destructiveWords {
			if t == w {
				return true
			}
		}
	}
	return false
}

// isDestructiveCall reports whether the action name, a command-like
// argument, or the MCP tool's destructiveHint marks the call destructive.
func isDestructiveCall(req agentAuthorizeRequest) bool {
	if actionCriticality(req.Action) >= criticalityHigh || hasDestructiveWord(req.Action) {
		return true
	}
	for k, v := range req.Args {
		if !commandArgKeys[strings.ToLower(k)] {
			continue
		}
		if s, ok := v.(string); ok && hasDestructiveWord(s) {
			return true
		}
	}
	if req.MCPTool != nil {
		if v, ok := req.MCPTool.Annotations["destructiveHint"].(bool); ok && v {
			return true
		}
	}
	return false
}

// screenOriginalRequest runs the injection screen over the original request.
// Any score above zero, in any band, counts: the request is the thing the
// judge trusts, so a hint of injection in it is enough to ask a person.
func (h *Handler) screenOriginalRequest(ctx context.Context, text string) (flagged, failed bool) {
	if strings.TrimSpace(text) == "" {
		return false, false
	}
	screen := h.injectionScreen
	if screen == nil {
		screen = injection.DefaultScreen()
	}
	verdict, _, err := screen.Check(ctx, injection.Input{Resource: map[string]string{"original_request": text}})
	if err != nil || len(verdict.Errors) > 0 {
		return verdict.Score > 0, true
	}
	return verdict.Score > 0, false
}

// sessionTainted reports whether the session, principal or credential of
// this call carries taint, whether or not this call is egress.
func (h *Handler) sessionTainted(ctx context.Context, req agentAuthorizeRequest, actorVerified bool, now time.Time) bool {
	if h.sessionTaint == nil || h.eval == nil {
		return false
	}
	ttl := sessionTaintTTL(h.eval.SessionRules())
	sc := newTaintScope(ctx, req.TenantID, req.SessionID, req.Actor, actorVerified)
	_, _, tainted := h.sessionTaint.lookup(sc, ttl, now)
	return tainted
}

// SetAlignmentJudge replaces the judge task-aligned auto-approve uses. nil
// restores the default lexical judge. A judge must fail closed.
func (h *Handler) SetAlignmentJudge(j alignment.Judge) {
	if j == nil {
		j = alignment.Lexical{}
	}
	h.alignmentJudge = j
}

// decideTaskAlignment runs the exclusions and the judge for a call held by a
// rule that opted in. The caller approves the call when AutoApproved is set.
func (h *Handler) decideTaskAlignment(ctx context.Context, req agentAuthorizeRequest, rule string, f autoApproveFacts) *alignment.Decision {
	d := &alignment.Decision{
		Mode:                 evaluator.AutoApproveTaskAligned,
		Rule:                 rule,
		OriginalRequestBytes: len(req.OriginalRequest),
	}
	if req.OriginalRequest != "" {
		sum := sha256.Sum256([]byte(req.OriginalRequest))
		d.OriginalRequestSHA256 = hex.EncodeToString(sum[:])
	}
	d.Excluded = autoApproveExclusions(f)

	if strings.TrimSpace(req.OriginalRequest) != "" && len(req.OriginalRequest) <= alignment.MaxRequestBytes {
		judge := h.alignmentJudge
		if judge == nil {
			judge = alignment.Lexical{}
		}
		j := safeJudge(ctx, judge, alignment.Input{
			OriginalRequest: req.OriginalRequest,
			Action:          req.Action,
			Resource:        req.Resource,
			Args:            req.Args,
		})
		d.Judgment = &j
	}
	d.AutoApproved = len(d.Excluded) == 0 && d.Judgment != nil && d.Judgment.Aligned
	return d
}

// safeJudge runs a judge and turns a panic into a not-aligned verdict.
func safeJudge(ctx context.Context, judge alignment.Judge, in alignment.Input) (j alignment.Judgment) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("alignment judge %s panicked: %v", judge.Name(), r)
			j = alignment.Judgment{Judge: judge.Name(), Reason: "the judge failed, so the call is not aligned"}
		}
	}()
	return judge.Judge(ctx, in)
}

// autoApproveReason is the decision reason for an auto-approved call.
func autoApproveReason(d *alignment.Decision, policyReason string) string {
	return fmt.Sprintf("auto-approved: task-aligned under rule %q (judge %s: %s); without it: %s",
		d.Rule, d.Judgment.Judge, d.Judgment.Reason, policyReason)
}

// auditTaskAlignment converts a decision to its signed audit record.
func auditTaskAlignment(d *alignment.Decision, request string) *audit.TaskAlignment {
	if d == nil {
		return nil
	}
	a := &audit.TaskAlignment{
		Mode:                  d.Mode,
		Rule:                  d.Rule,
		AutoApproved:          d.AutoApproved,
		Excluded:              d.Excluded,
		OriginalRequestSHA256: d.OriginalRequestSHA256,
		OriginalRequestBytes:  d.OriginalRequestBytes,
		OriginalRequest:       request,
	}
	if len(request) > alignment.MaxRequestBytes {
		a.OriginalRequest = ""
	}
	if j := d.Judgment; j != nil {
		a.Judge, a.Aligned, a.Reason = j.Judge, j.Aligned, j.Reason
		for _, f := range j.Fields {
			if f.Grounded {
				a.Grounded = append(a.Grounded, f.Field)
			} else {
				a.Ungrounded = append(a.Ungrounded, f.Field)
			}
		}
	}
	return a
}
