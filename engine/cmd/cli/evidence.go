package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// `lelu-cli audit evidence` turns an audit log into a bundle an auditor can
// read without running Lelu: the chain verification result, decision counts,
// every human review with its reviewers, standing grants, redemptions,
// execution receipts and policy versions. Everything in it is derived from
// the audit log alone, and the output is byte-for-byte deterministic for the
// same input and flags, so two people can produce and compare the same
// bundle.

const evidenceUsage = `Usage:
  lelu-cli audit evidence --audit <audit.jsonl|-> --out <dir|bundle.zip> [options]

Builds an evidence bundle from a Lelu audit log: chain verification, decision
counts, human reviews with reviewer names and quorum votes, standing grants,
redemptions, execution receipts and the policy versions in force.

Options:
  --audit path              audit log (JSONL), or - for stdin (required)
  --out path                output directory, or a path ending in .zip (required)
  --jwks string             JWKS file or URL to check receipt signatures
  --no-signatures           skip signature checks (gaps and order are still checked)
  --high-water N            the writer's sequence high-water mark
  --state path              read the high-water mark from audit-chain.json
  --genesis-prev-hash hash  prev_hash the first event must carry (later log segment)
  --from time               only report events at or after this RFC 3339 time
  --to time                 only report events before this RFC 3339 time

Verification always covers the whole file; --from and --to only narrow the
reports. Exit status: 0 bundle written and verification passed, 1 bundle
written but verification failed, 2 usage or input error (nothing written).
`

// Event kinds in the bundle. Only events the engine wrote about itself
// (audit.OriginEngine) get a kind from their action: in any other event the
// caller chose the action, so the name proves nothing.
const (
	kindAuthorize        = "authorize"
	kindReviewResolution = "review_resolution"
	kindReviewVote       = "review_vote"
	kindRedemption       = "redemption"
	kindExecution        = "execution"
	kindGrantCreate      = "grant_create"
	kindGrantRevoke      = "grant_revoke"
	kindPolicyUpdate     = "policy_update"
	kindMCP              = "mcp"
	kindSecurity         = "security"
	kindImported         = "imported"
)

var (
	redeemReasonRE   = regexp.MustCompile(`^redeem review (\S+): (.*)$`)
	grantUseReasonRE = regexp.MustCompile(`^standing grant (\S+) by (\S+) \(`)
)

func classifyEvent(e audit.Event) string {
	if !e.IsEnforced() {
		return kindImported // observed in another system, not decided here (#478)
	}
	if !engineWritten(e) {
		if redeemReasonRE.MatchString(e.Reason) {
			return kindRedemption
		}
		return kindAuthorize
	}
	switch {
	case e.Action == "policy:update":
		return kindPolicyUpdate
	case e.Action == "review:executed":
		return kindExecution
	case e.Action == "review:approve-vote":
		return kindReviewVote
	case e.Action == "review:approve" || e.Action == "review:deny":
		return kindReviewResolution
	case e.Action == "grant:create":
		return kindGrantCreate
	case e.Action == "grant:revoke":
		return kindGrantRevoke
	case strings.HasPrefix(e.Action, "mcp:"):
		return kindMCP
	case audit.IsSecurityAction(e.Action):
		return kindSecurity
	default:
		return kindAuthorize
	}
}

// engineWritten reports whether the engine, not a caller, chose e's action
// and resource. Events from engines that signed an origin say so themselves.
// Older events don't, so they have to look like what the engine wrote.
func engineWritten(e audit.Event) bool {
	if e.Origin != "" {
		return e.Origin == audit.OriginEngine
	}
	return legacyEngineWritten(e)
}

// legacyEngineWritten judges an event with no origin. The action, actor and
// resource could all have come from a request body, but the decision and the
// reason were always the engine's, and an authorize decision never opens with
// the words the engine uses for these records.
func legacyEngineWritten(e audit.Event) bool {
	if e.InputHash != "" || redeemReasonRE.MatchString(e.Reason) {
		return false // only agent authorize decisions carry an input hash
	}
	// record checks an event about the review or grant with this id.
	record := func(decision, idKey, before, after string) bool {
		id := e.Resource[idKey]
		if e.Decision != decision || id == "" {
			return false
		}
		// Hash mode drops a caller's resource and keeps only the engine's, so
		// having one is proof enough. Its reason may have words masked.
		return e.PayloadMode == string(audit.PayloadModeHash) || strings.HasPrefix(e.Reason, before+id+after)
	}
	switch e.Action {
	case "review:approve":
		return record("allowed", "review_id", "human_review ", " approved by ")
	case "review:deny":
		return record("denied", "review_id", "human_review ", " denied by ")
	case "review:approve-vote":
		return record("allowed", "review_id", "human_review ", ": approval ")
	case "review:executed":
		return record("executed", "review_id", "review ", ": proposed ")
	case "grant:create":
		return record("allowed", "grant_id", "standing grant ", " by ")
	case "grant:revoke":
		return record("allowed", "grant_id", "standing grant ", " revoked by ")
	case "policy:update":
		return e.Decision == "allowed" && strings.HasPrefix(e.Reason, "replaced ")
	}
	// Security and MCP records have no common shape to check. They only
	// affect counts, never a review, grant or policy row.
	return true
}

type evidenceOptions struct {
	verify  audit.VerifyOptions
	keys    audit.KeySet
	noSigs  bool
	from    time.Time
	to      time.Time
	logName string
	logHash string
}

// Bundle rows. Field order is the CSV column order.

type reviewRow struct {
	ReviewID              string   `json:"review_id"`
	ReviewedActor         string   `json:"reviewed_actor"`
	ReviewedAction        string   `json:"reviewed_action"`
	Outcome               string   `json:"outcome"` // approved | denied | pending (votes only)
	ResolvedAt            string   `json:"resolved_at,omitempty"`
	Reviewers             []string `json:"reviewers"`
	ReviewerAuthenticated string   `json:"reviewer_authenticated,omitempty"`
	ApprovalsRequired     int      `json:"approvals_required"`
	ApprovalVotes         int      `json:"approval_votes"`
	Notes                 []string `json:"notes,omitempty"`
	Redemptions           []string `json:"redemptions,omitempty"` // "allowed" or "denied: reason", in order
	ExecutionStatus       string   `json:"execution_status,omitempty"`
	ExecutionOutputHash   string   `json:"execution_output_hash,omitempty"`
	GrantIDs              []string `json:"grant_ids,omitempty"`
	TraceIDs              []string `json:"trace_ids"`
}

type grantRow struct {
	GrantID   string `json:"grant_id"`
	ReviewID  string `json:"review_id"`
	Scope     string `json:"scope"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	GrantedBy string `json:"granted_by"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	RevokedAt string `json:"revoked_at,omitempty"`
	RevokedBy string `json:"revoked_by,omitempty"`
	Uses      int    `json:"uses"`
}

type policyRow struct {
	Digest    string `json:"digest"`
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`
	Decisions int    `json:"decisions"`
}

type policyUpdateRow struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp"`
	Actor     string `json:"actor"`
	Change    string `json:"change"`
	TraceID   string `json:"trace_id"`
}

type evidenceCounts struct {
	Events     int            `json:"events_in_window"`
	ByKind     map[string]int `json:"by_kind"`
	ByDecision map[string]int `json:"authorize_by_decision"`
	ByActor    map[string]int `json:"authorize_by_actor"`
	ByAction   map[string]int `json:"authorize_by_action"`
	// Authorize decisions the engine returned without a policy evaluation it
	// could fingerprint (no input_hash): injection blocks, missing-confidence
	// decisions, human /v1/authorize calls.
	WithoutInputHash int `json:"authorize_without_input_hash"`
	ActorVerified    int `json:"authorize_actor_verified"`
	ProviderSignal   int `json:"authorize_provider_signal_present"`
	// ShadowMode counts authorize decisions made in shadow mode, which were
	// recorded and not enforced. They are in the other counts too.
	ShadowMode int `json:"authorize_shadow_mode,omitempty"`
	// WithoutOrigin counts events from an engine that did not yet sign who
	// wrote each record (see legacyEngineWritten).
	WithoutOrigin int `json:"events_without_origin"`
	// Decision-path breakdowns (#250), populated only when events carry
	// decision_path.
	ByMatchedRule      map[string]int `json:"authorize_by_matched_rule,omitempty"`
	ByConfidenceSource map[string]int `json:"authorize_by_confidence_source,omitempty"`
	ByDecisionCheck    map[string]int `json:"authorize_by_decision_check,omitempty"`
}

type evidenceBundle struct {
	files map[string][]byte
	ok    bool // verification passed
}

func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func inWindow(t time.Time, o evidenceOptions) bool {
	if !o.from.IsZero() && t.Before(o.from) {
		return false
	}
	if !o.to.IsZero() && !t.Before(o.to) {
		return false
	}
	return true
}

func reviewerName(actor string) string { return strings.TrimPrefix(actor, "reviewer:") }

// buildEvidence derives every bundle file from the parsed log.
func buildEvidence(p parsedLog, o evidenceOptions) (evidenceBundle, error) {
	rep := audit.VerifyLog(p.events, o.keys, o.verify)
	failed := rep.FailureCount > 0 || rep.Missing > 0 || rep.HeadMissing > 0 ||
		len(rep.OutOfOrder) > 0 || rep.Truncated > 0 || rep.StateMismatch

	counts := evidenceCounts{
		ByKind: map[string]int{}, ByDecision: map[string]int{},
		ByActor: map[string]int{}, ByAction: map[string]int{},
	}
	reviews := map[string]*reviewRow{}
	review := func(id string) *reviewRow {
		r, ok := reviews[id]
		if !ok {
			r = &reviewRow{ReviewID: id, ApprovalsRequired: 1, Outcome: "pending"}
			reviews[id] = r
		}
		return r
	}
	grants := map[string]*grantRow{}
	grant := func(id string) *grantRow {
		g, ok := grants[id]
		if !ok {
			g = &grantRow{GrantID: id}
			grants[id] = g
		}
		return g
	}
	policies := map[string]*policyRow{}
	var updates []policyUpdateRow

	var decisionsCSV bytes.Buffer
	dw := csv.NewWriter(&decisionsCSV)
	_ = dw.Write([]string{"seq", "timestamp", "kind", "tenant_id", "actor", "actor_verified", "action",
		"decision", "reason", "confidence", "provider_signal_present", "policy_digest", "input_hash", "trace_id", "origin",
		"matched_rule", "confidence_source", "missing_signal_mode", "decision_checks", "guidance", "shadow_mode", "review_id"})

	for _, e := range p.events {
		if !inWindow(e.Timestamp, o) {
			continue
		}
		kind := classifyEvent(e)
		counts.Events++
		counts.ByKind[kind]++
		if e.Origin == "" {
			counts.WithoutOrigin++
		}
		var matchedRule, dpConfSource, missingMode, dpChecks string
		if e.DecisionPath != nil {
			matchedRule = e.DecisionPath.MatchedRule
			dpConfSource = e.DecisionPath.ConfidenceSource
			missingMode = e.DecisionPath.MissingSignalMode
			dpChecks = strings.Join(e.DecisionPath.Checks, ";")
		}
		_ = dw.Write([]string{strconv.FormatUint(e.Seq, 10), ts(e.Timestamp), kind, e.TenantID, e.Actor,
			strconv.FormatBool(e.ActorVerified), e.Action, e.Decision, e.Reason,
			strconv.FormatFloat(e.ConfidenceScore, 'f', -1, 64), strconv.FormatBool(e.ProviderSignalPresent),
			e.PolicyDigest, e.InputHash, e.TraceID, e.Origin,
			matchedRule, dpConfSource, missingMode, dpChecks, e.Guidance, strconv.FormatBool(e.ShadowMode), e.ReviewID})

		switch kind {
		case kindAuthorize:
			counts.ByDecision[e.Decision]++
			counts.ByActor[e.Actor]++
			counts.ByAction[e.Action]++
			if e.DecisionPath != nil {
				if e.DecisionPath.MatchedRule != "" {
					if counts.ByMatchedRule == nil {
						counts.ByMatchedRule = map[string]int{}
					}
					counts.ByMatchedRule[e.DecisionPath.MatchedRule]++
				}
				if e.DecisionPath.ConfidenceSource != "" {
					if counts.ByConfidenceSource == nil {
						counts.ByConfidenceSource = map[string]int{}
					}
					counts.ByConfidenceSource[e.DecisionPath.ConfidenceSource]++
				}
				for _, ch := range e.DecisionPath.Checks {
					if counts.ByDecisionCheck == nil {
						counts.ByDecisionCheck = map[string]int{}
					}
					counts.ByDecisionCheck[ch]++
				}
			}
			if e.InputHash == "" {
				counts.WithoutInputHash++
			}
			if e.ActorVerified {
				counts.ActorVerified++
			}
			if e.ShadowMode {
				counts.ShadowMode++
			}
			if e.ProviderSignalPresent {
				counts.ProviderSignal++
			}
			if m := grantUseReasonRE.FindStringSubmatch(e.Reason); m != nil && e.Decision == "allowed" {
				grant(m[1]).Uses++
			}
			if d := e.PolicyDigest; d != "" {
				pr, ok := policies[d]
				if !ok {
					pr = &policyRow{Digest: d, FirstSeen: ts(e.Timestamp)}
					policies[d] = pr
				}
				pr.LastSeen = ts(e.Timestamp)
				pr.Decisions++
			}
		case kindReviewVote:
			r := review(e.Resource["review_id"])
			r.ReviewedActor, r.ReviewedAction = e.Resource["reviewed_actor"], e.Resource["reviewed_action"]
			r.Reviewers = appendUnique(r.Reviewers, reviewerName(e.Actor))
			if n, err := strconv.Atoi(e.Resource["approvals_required"]); err == nil {
				r.ApprovalsRequired = n
			}
			if n, err := strconv.Atoi(e.Resource["approvals"]); err == nil && n > r.ApprovalVotes {
				r.ApprovalVotes = n
			}
			r.Notes = append(r.Notes, reviewerName(e.Actor)+": "+e.Reason)
			r.TraceIDs = append(r.TraceIDs, e.TraceID)
		case kindReviewResolution:
			r := review(e.Resource["review_id"])
			r.ReviewedActor, r.ReviewedAction = e.Resource["reviewed_actor"], e.Resource["reviewed_action"]
			r.Reviewers = appendUnique(r.Reviewers, reviewerName(e.Actor))
			r.ReviewerAuthenticated = e.Resource["reviewer_authenticated"]
			r.ResolvedAt = ts(e.Timestamp)
			if e.Decision == "allowed" {
				r.Outcome = "approved"
				// The vote that completes a quorum is logged as the
				// resolution, not as a vote.
				if r.ApprovalVotes < r.ApprovalsRequired {
					r.ApprovalVotes++
				}
			} else {
				r.Outcome = "denied"
			}
			r.Notes = append(r.Notes, reviewerName(e.Actor)+": "+e.Reason)
			r.TraceIDs = append(r.TraceIDs, e.TraceID)
		case kindRedemption:
			m := redeemReasonRE.FindStringSubmatch(e.Reason)
			r := review(m[1])
			if r.ReviewedAction == "" {
				r.ReviewedAction = e.Action
			}
			if r.ReviewedActor == "" {
				r.ReviewedActor = e.Actor
			}
			if e.Decision == "allowed" {
				r.Redemptions = append(r.Redemptions, "allowed")
			} else {
				r.Redemptions = append(r.Redemptions, "denied: "+m[2])
			}
			r.TraceIDs = append(r.TraceIDs, e.TraceID)
		case kindExecution:
			r := review(e.Resource["review_id"])
			if r.ReviewedAction == "" {
				r.ReviewedAction = e.Resource["reviewed_action"]
			}
			if r.ReviewedActor == "" {
				r.ReviewedActor = e.Actor
			}
			r.ExecutionStatus = e.Resource["execution_status"]
			r.ExecutionOutputHash = e.Resource["output_hash"]
			r.TraceIDs = append(r.TraceIDs, e.TraceID)
		case kindGrantCreate:
			g := grant(e.Resource["grant_id"])
			g.ReviewID = e.Resource["review_id"]
			g.Scope = e.Resource["scope"]
			g.Actor = e.Resource["actor"]
			g.Action = e.Resource["grant_action"]
			g.ExpiresAt = e.Resource["expires_at"]
			g.GrantedBy = reviewerName(e.Actor)
			g.CreatedAt = ts(e.Timestamp)
			if g.ReviewID != "" {
				r := review(g.ReviewID)
				r.GrantIDs = appendUnique(r.GrantIDs, g.GrantID)
			}
		case kindGrantRevoke:
			g := grant(e.Resource["grant_id"])
			if g.ReviewID == "" {
				g.ReviewID = e.Resource["review_id"]
			}
			g.RevokedAt = ts(e.Timestamp)
			g.RevokedBy = e.Actor
		case kindPolicyUpdate:
			updates = append(updates, policyUpdateRow{Seq: e.Seq, Timestamp: ts(e.Timestamp),
				Actor: e.Actor, Change: e.Reason, TraceID: e.TraceID})
		}
	}
	dw.Flush()

	files := map[string][]byte{}
	addJSON := func(name string, v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		files[name] = append(b, '\n')
		return nil
	}

	verification := struct {
		Log               string   `json:"log"`
		LogSHA256         string   `json:"log_sha256"`
		Verified          bool     `json:"verified"`
		Complete          bool     `json:"complete"`
		SignaturesChecked bool     `json:"signatures_checked"`
		HighWaterChecked  bool     `json:"high_water_checked"`
		NonJSONLines      int      `json:"non_json_lines"`
		WriterErrors      []string `json:"writer_errors"`
		audit.ChainReport
	}{o.logName, o.logHash, !failed, rep.Complete() && !o.noSigs, !o.noSigs, rep.HighWaterKnown,
		p.nonJSON, nonNil(p.writerErrors), rep}
	if err := addJSON("verification.json", verification); err != nil {
		return evidenceBundle{}, err
	}
	if err := addJSON("counts.json", counts); err != nil {
		return evidenceBundle{}, err
	}
	files["events.csv"] = decisionsCSV.Bytes()

	reviewList := make([]reviewRow, 0, len(reviews))
	for _, r := range reviews {
		r.Reviewers = nonNil(r.Reviewers)
		r.TraceIDs = nonNil(r.TraceIDs)
		reviewList = append(reviewList, *r)
	}
	sort.Slice(reviewList, func(i, j int) bool {
		a, b := reviewList[i], reviewList[j]
		if a.ResolvedAt != b.ResolvedAt {
			return a.ResolvedAt < b.ResolvedAt
		}
		return a.ReviewID < b.ReviewID
	})
	if err := addJSON("reviews.json", reviewList); err != nil {
		return evidenceBundle{}, err
	}
	files["reviews.csv"] = csvOf([]string{"review_id", "reviewed_actor", "reviewed_action", "outcome", "resolved_at",
		"reviewers", "reviewer_authenticated", "approvals_required", "approval_votes", "redemptions",
		"execution_status", "execution_output_hash", "grant_ids"}, func(add func(...string)) {
		for _, r := range reviewList {
			add(r.ReviewID, r.ReviewedActor, r.ReviewedAction, r.Outcome, r.ResolvedAt,
				strings.Join(r.Reviewers, ";"), r.ReviewerAuthenticated, strconv.Itoa(r.ApprovalsRequired),
				strconv.Itoa(r.ApprovalVotes), strings.Join(r.Redemptions, ";"), r.ExecutionStatus,
				r.ExecutionOutputHash, strings.Join(r.GrantIDs, ";"))
		}
	})

	grantList := make([]grantRow, 0, len(grants))
	for _, g := range grants {
		grantList = append(grantList, *g)
	}
	sort.Slice(grantList, func(i, j int) bool {
		if grantList[i].CreatedAt != grantList[j].CreatedAt {
			return grantList[i].CreatedAt < grantList[j].CreatedAt
		}
		return grantList[i].GrantID < grantList[j].GrantID
	})
	if err := addJSON("grants.json", grantList); err != nil {
		return evidenceBundle{}, err
	}
	files["grants.csv"] = csvOf([]string{"grant_id", "review_id", "scope", "actor", "action", "granted_by",
		"created_at", "expires_at", "revoked_at", "revoked_by", "uses"}, func(add func(...string)) {
		for _, g := range grantList {
			add(g.GrantID, g.ReviewID, g.Scope, g.Actor, g.Action, g.GrantedBy, g.CreatedAt, g.ExpiresAt,
				g.RevokedAt, g.RevokedBy, strconv.Itoa(g.Uses))
		}
	})

	policyList := make([]policyRow, 0, len(policies))
	for _, pr := range policies {
		policyList = append(policyList, *pr)
	}
	sort.Slice(policyList, func(i, j int) bool {
		if policyList[i].FirstSeen != policyList[j].FirstSeen {
			return policyList[i].FirstSeen < policyList[j].FirstSeen
		}
		return policyList[i].Digest < policyList[j].Digest
	})
	if updates == nil {
		updates = []policyUpdateRow{}
	}
	if err := addJSON("policies.json", struct {
		Versions []policyRow       `json:"versions"`
		Updates  []policyUpdateRow `json:"updates"`
	}{policyList, updates}); err != nil {
		return evidenceBundle{}, err
	}

	files["summary.md"] = []byte(evidenceSummary(o, verification.Verified, verification.Complete, rep, p, counts,
		reviewList, grantList, policyList, updates))
	files["README.txt"] = []byte(evidenceReadme)

	// The manifest hashes every other file, so a reader can check the bundle
	// is the one that was produced.
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	type entry struct {
		File   string `json:"file"`
		SHA256 string `json:"sha256"`
		Bytes  int    `json:"bytes"`
	}
	man := struct {
		Tool    string  `json:"tool"`
		Log     string  `json:"log"`
		LogHash string  `json:"log_sha256"`
		From    string  `json:"from,omitempty"`
		To      string  `json:"to,omitempty"`
		Files   []entry `json:"files"`
	}{Tool: "lelu-cli audit evidence", Log: o.logName, LogHash: o.logHash, From: ts(o.from), To: ts(o.to)}
	for _, n := range names {
		sum := sha256.Sum256(files[n])
		man.Files = append(man.Files, entry{n, hex.EncodeToString(sum[:]), len(files[n])})
	}
	if err := addJSON("manifest.json", man); err != nil {
		return evidenceBundle{}, err
	}
	return evidenceBundle{files: files, ok: !failed}, nil
}

func appendUnique(s []string, v string) []string {
	if v == "" {
		return s
	}
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func csvOf(header []string, rows func(add func(...string))) []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write(header)
	rows(func(f ...string) { _ = w.Write(f) })
	w.Flush()
	return b.Bytes()
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func evidenceSummary(o evidenceOptions, verified, complete bool, rep audit.ChainReport, p parsedLog,
	c evidenceCounts, reviews []reviewRow, grants []grantRow, policies []policyRow, updates []policyUpdateRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Lelu audit evidence\n\n")
	fmt.Fprintf(&b, "Log: `%s` (sha256 `%s`)\n\n", o.logName, o.logHash)
	if !o.from.IsZero() || !o.to.IsZero() {
		fmt.Fprintf(&b, "Window: %s to %s. Verification covers the whole log.\n\n", orDash(ts(o.from)), orDash(ts(o.to)))
	}

	b.WriteString("## Integrity\n\n")
	switch {
	case !verified:
		fmt.Fprintf(&b, "**FAILED.** %d event(s) failed signature or link checks, %d missing, %d out of order, %d truncated. See verification.json.\n\n",
			rep.FailureCount, rep.Missing+rep.HeadMissing, len(rep.OutOfOrder), rep.Truncated)
		if rep.StateMismatch {
			b.WriteString("The chain state file belongs to another log, so events deleted from the end of this one would not show.\n\n")
		}
	case complete:
		fmt.Fprintf(&b, "Verified and complete: %d events, every signature and chain link checks out, no gaps, and the tail matches the high-water mark.\n\n", rep.Events)
	default:
		fmt.Fprintf(&b, "No problems found in %d events, but the log is **not certified complete**:", rep.Events)
		if o.noSigs {
			b.WriteString(" signatures were not checked;")
		}
		if !rep.HighWaterKnown {
			b.WriteString(" no high-water mark was given, so events deleted from the end cannot be detected;")
		}
		b.WriteString(" see verification.json.\n\n")
	}
	if len(p.writerErrors) > 0 {
		fmt.Fprintf(&b, "The writer recorded %d failure line(s): those events were never logged.\n\n", len(p.writerErrors))
	}
	if p.nonJSON > 0 {
		fmt.Fprintf(&b, "%d line(s) were not JSON and were skipped.\n\n", p.nonJSON)
	}

	if c.WithoutOrigin > 0 {
		fmt.Fprintf(&b, "%d event(s) come from an engine version that did not sign whether the engine or a caller wrote each record. Reviews, grants and policy updates among them were accepted only if their decision and reason match what the engine writes.\n\n", c.WithoutOrigin)
	}

	b.WriteString("## Decisions\n\n")
	fmt.Fprintf(&b, "%d events in the window; %d authorize decisions.\n\n", c.Events, c.ByKind[kindAuthorize])
	if n := c.ByKind[kindSecurity]; n > 0 {
		fmt.Fprintf(&b, "%d security event(s): failed authentication, rate-limit rejections, token mints, agent registry and vault access (kind %q in events.csv). They are not authorize decisions and are not counted below.\n\n", n, kindSecurity)
	}
	if n := c.ByKind[kindImported]; n > 0 {
		fmt.Fprintf(&b, "%d event(s) imported from a hosted assistant's compliance log (kind %q in events.csv). Lelu did not decide or enforce them, and they are not counted below.\n\n", n, kindImported)
	}
	if c.ShadowMode > 0 {
		fmt.Fprintf(&b, "%d of the authorize decisions were made in shadow mode (shadow_mode is true in events.csv): Lelu recorded them and let the calls through. They are counted below as decided, not as enforced.\n\n", c.ShadowMode)
	}
	b.WriteString("| Decision | Count |\n|---|---|\n")
	for _, k := range sortedKeys(c.ByDecision) {
		fmt.Fprintf(&b, "| %s | %d |\n", k, c.ByDecision[k])
	}
	fmt.Fprintf(&b, "\n%d of the authorize decisions came from a verified agent identity (workload token); the rest name a self-asserted actor. %d carried a provider confidence signal.\n\n",
		c.ActorVerified, c.ProviderSignal)
	if len(c.ByMatchedRule) > 0 || len(c.ByConfidenceSource) > 0 || len(c.ByDecisionCheck) > 0 {
		b.WriteString("### Decision paths\n\n")
		if len(c.ByConfidenceSource) > 0 {
			b.WriteString("| Confidence source | Count |\n|---|---|\n")
			for _, k := range sortedKeys(c.ByConfidenceSource) {
				fmt.Fprintf(&b, "| %s | %d |\n", k, c.ByConfidenceSource[k])
			}
			b.WriteString("\n")
		}
		if len(c.ByMatchedRule) > 0 {
			b.WriteString("| Matched rule | Count |\n|---|---|\n")
			for _, k := range sortedKeys(c.ByMatchedRule) {
				fmt.Fprintf(&b, "| %s | %d |\n", k, c.ByMatchedRule[k])
			}
			b.WriteString("\n")
		}
		if len(c.ByDecisionCheck) > 0 {
			b.WriteString("| Check | Count |\n|---|---|\n")
			for _, k := range sortedKeys(c.ByDecisionCheck) {
				fmt.Fprintf(&b, "| %s | %d |\n", k, c.ByDecisionCheck[k])
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## Human review\n\n")
	approved, denied, pending, executed := 0, 0, 0, 0
	for _, r := range reviews {
		switch r.Outcome {
		case "approved":
			approved++
		case "denied":
			denied++
		default:
			pending++
		}
		if r.ExecutionStatus != "" {
			executed++
		}
	}
	fmt.Fprintf(&b, "%d review(s) with a recorded verdict or vote: %d approved, %d denied, %d with votes but no verdict in the window. %d have an execution receipt.\n\n",
		len(reviews), approved, denied, pending, executed)
	unauth := 0
	for _, r := range reviews {
		if r.ReviewerAuthenticated == "false" {
			unauth++
		}
	}
	if unauth > 0 {
		fmt.Fprintf(&b, "**%d review(s) were resolved without an authenticated reviewer** (LELU_REVIEWER_KEYS unset): the reviewer name is self-asserted.\n\n", unauth)
	}
	if len(reviews) > 0 {
		b.WriteString("| Review | Action | Outcome | Reviewers | Approvals | Redeemed | Executed |\n|---|---|---|---|---|---|---|\n")
		for _, r := range reviews {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %d of %d | %s | %s |\n", short(r.ReviewID), r.ReviewedAction, r.Outcome,
				strings.Join(r.Reviewers, ", "), r.ApprovalVotes, r.ApprovalsRequired,
				orDash(strings.Join(r.Redemptions, "; ")), orDash(r.ExecutionStatus))
		}
		b.WriteString("\n")
	}

	b.WriteString("## Standing grants\n\n")
	if len(grants) == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("| Grant | Scope | Actor | Action | Granted by | Expires | Revoked | Uses |\n|---|---|---|---|---|---|---|---|\n")
		for _, g := range grants {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %d |\n", short(g.GrantID), orDash(g.Scope), orDash(g.Actor),
				orDash(g.Action), orDash(g.GrantedBy), orDash(g.ExpiresAt), orDash(g.RevokedAt), g.Uses)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Policy versions\n\n")
	if len(policies) == 0 {
		b.WriteString("No decision in the window carries a policy digest.\n\n")
	} else {
		b.WriteString("| Digest | First seen | Last seen | Decisions |\n|---|---|---|---|\n")
		for _, pr := range policies {
			fmt.Fprintf(&b, "| %s | %s | %s | %d |\n", short(pr.Digest), pr.FirstSeen, pr.LastSeen, pr.Decisions)
		}
		b.WriteString("\n")
	}
	if len(updates) > 0 {
		fmt.Fprintf(&b, "%d policy update(s) through the API:\n\n", len(updates))
		for _, u := range updates {
			fmt.Fprintf(&b, "- %s by `%s`: %s\n", u.Timestamp, u.Actor, u.Change)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Limits of this evidence\n\n")
	b.WriteString("- The audit log stores a hash of each request, not its arguments, so the bundle shows that a review was approved and redeemed against a fixed payload, not what that payload contained.\n")
	b.WriteString("- Execution receipts are the caller's own report of what ran, not independent proof.\n")
	b.WriteString("- A review that was requested but never resolved has no row in reviews.csv: the authorize event that raised it does not record the review id. Count `human_review` decisions in events.csv for requests.\n")
	b.WriteString("- Policy changes made outside the API (editing the file, control-plane sync) are visible only as a new digest in the policy versions table.\n")
	return b.String()
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

const evidenceReadme = `Lelu audit evidence bundle
==========================

Produced by "lelu-cli audit evidence" from a Lelu audit log. Every file is
derived from that log alone. The same log and flags always produce the same
bytes, so anyone holding the log can rebuild the bundle and compare
manifest.json.

summary.md         Short human-readable summary: integrity result, decision
                   counts, human reviews, standing grants, policy versions,
                   and the limits of this evidence.
verification.json  Result of checking the whole log: receipt signatures,
                   hash-chain links, sequence order, gaps and (if a
                   high-water mark was given) truncation. "verified" means
                   nothing wrong was found; "complete" additionally needs
                   signatures checked and a high-water mark.
counts.json        Counts of events in the window by kind, and of authorize
                   decisions by decision, actor and action.
events.csv         Every event in the window, one row each, in log order.
                   "kind" is authorize, review_vote, review_resolution,
                   redemption, execution, grant_create, grant_revoke,
                   policy_update, security, mcp or imported (a hosted
                   assistant's record that Lelu did not decide). "origin" is engine for
                   a record the engine wrote about itself, caller for a
                   decision about a call someone requested, and empty in
                   logs from engines that did not record it. Only engine
                   records become reviews, grants or policy updates.
                   matched_rule, confidence_source, missing_signal_mode and
                   decision_checks record the decision path when present.
                   "shadow_mode" is true when the engine only recorded the
                   decision and let the call through. "review_id" is the
                   review a held call waited on.
reviews.json/.csv  One row per human review that has a vote, verdict,
                   redemption or execution receipt in the window: reviewers,
                   whether they were authenticated, quorum votes, redemption
                   results, the execution receipt and any standing grant the
                   approval created.
grants.json/.csv   Standing grants: who granted what to whom, scope, expiry,
                   revocation, and how many authorize decisions used them.
policies.json      Policy digests in force for authorize decisions (first and
                   last seen) and policy updates made through the API.
manifest.json      SHA-256 of every other file and of the input log.

Times are UTC (RFC 3339). Reviewer names come from LELU_REVIEWER_KEYS when
reviewer_authenticated is true; otherwise they are whatever the caller sent.
`

func runAuditEvidence(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit evidence", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, evidenceUsage) }
	logPath := fs.String("audit", "", "")
	outPath := fs.String("out", "", "")
	jwksSrc := fs.String("jwks", "", "")
	noSigs := fs.Bool("no-signatures", false, "")
	highWater := fs.Uint64("high-water", 0, "")
	statePath := fs.String("state", "", "")
	genesis := fs.String("genesis-prev-hash", "", "")
	fromS := fs.String("from", "", "")
	toS := fs.String("to", "", "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitVerified
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "audit evidence: unexpected argument %q (use --audit)\n\n%s", fs.Arg(0), evidenceUsage)
		return exitUsage
	}
	if *logPath == "" || *outPath == "" {
		fmt.Fprintf(stderr, "audit evidence: --audit and --out are required\n\n%s", evidenceUsage)
		return exitUsage
	}
	if *jwksSrc == "" && !*noSigs {
		fmt.Fprintln(stderr, "audit evidence: --jwks is required (or --no-signatures for a log that was never signed)")
		return exitUsage
	}
	if *jwksSrc != "" && *noSigs {
		fmt.Fprintln(stderr, "audit evidence: --jwks and --no-signatures are mutually exclusive")
		return exitUsage
	}
	highWaterSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "high-water" {
			highWaterSet = true
		}
	})
	if highWaterSet && *statePath != "" {
		fmt.Fprintln(stderr, "audit evidence: pass --high-water or --state, not both")
		return exitUsage
	}

	o := evidenceOptions{noSigs: *noSigs}
	o.verify = audit.VerifyOptions{GenesisPrevHash: *genesis, SkipSignatures: *noSigs}
	switch {
	case highWaterSet:
		o.verify.HighWater, o.verify.HighWaterKnown = *highWater, true
	case *statePath != "":
		hash, hw, err := audit.ReadChainState(*statePath)
		if err != nil {
			fmt.Fprintf(stderr, "audit evidence: read chain state %s: %v\n", *statePath, err)
			return exitUsage
		}
		o.verify.HighWater, o.verify.HighWaterKnown, o.verify.StateChainHash = hw, true, hash
	}
	for _, f := range []struct {
		s   string
		dst *time.Time
		n   string
	}{{*fromS, &o.from, "--from"}, {*toS, &o.to, "--to"}} {
		if f.s == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, f.s)
		if err != nil {
			fmt.Fprintf(stderr, "audit evidence: %s: want an RFC 3339 time such as 2026-12-01T00:00:00Z: %v\n", f.n, err)
			return exitUsage
		}
		*f.dst = t.UTC()
	}
	if !o.from.IsZero() && !o.to.IsZero() && !o.from.Before(o.to) {
		fmt.Fprintln(stderr, "audit evidence: --from must be before --to")
		return exitUsage
	}
	if !*noSigs {
		raw, err := loadJWKS(*jwksSrc)
		if err != nil {
			fmt.Fprintf(stderr, "audit evidence: %v\n", err)
			return exitUsage
		}
		if o.keys, err = audit.ParseJWKS(raw); err != nil {
			fmt.Fprintf(stderr, "audit evidence: %s: %v\n", *jwksSrc, err)
			return exitUsage
		}
	}

	// Read the log once into memory so it can be hashed and parsed from the
	// same bytes.
	var raw []byte
	var err error
	if *logPath == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(*logPath)
	}
	if err != nil {
		fmt.Fprintf(stderr, "audit evidence: read log: %v\n", err)
		return exitUsage
	}
	sum := sha256.Sum256(raw)
	o.logHash = hex.EncodeToString(sum[:])
	o.logName = filepath.Base(*logPath)
	if *logPath == "-" {
		o.logName = "stdin"
	}
	parsed, err := parseAuditLog(bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintf(stderr, "audit evidence: %v\n", err)
		return exitUsage
	}

	bundle, err := buildEvidence(parsed, o)
	if err != nil {
		fmt.Fprintf(stderr, "audit evidence: %v\n", err)
		return exitUsage
	}
	if err := writeBundle(*outPath, bundle.files); err != nil {
		fmt.Fprintf(stderr, "audit evidence: %v\n", err)
		return exitUsage
	}
	fmt.Fprintf(stdout, "Wrote evidence bundle to %s (%d files)\n", *outPath, len(bundle.files))
	if !bundle.ok {
		fmt.Fprintln(stdout, "Verification FAILED: see verification.json and summary.md")
		return exitFailed
	}
	return exitVerified
}

// zipEpoch is the fixed modification time written into zip entries, so the
// archive bytes depend only on the content.
var zipEpoch = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

func writeBundle(out string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.HasSuffix(strings.ToLower(out), ".zip") {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, n := range names {
			w, err := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Deflate, Modified: zipEpoch})
			if err != nil {
				return fmt.Errorf("zip %s: %w", n, err)
			}
			if _, err := w.Write(files[n]); err != nil {
				return fmt.Errorf("zip %s: %w", n, err)
			}
		}
		if err := zw.Close(); err != nil {
			return fmt.Errorf("zip: %w", err)
		}
		return os.WriteFile(out, buf.Bytes(), 0o644)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", out, err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(out, n), files[n], 0o644); err != nil {
			return fmt.Errorf("write %s: %w", n, err)
		}
	}
	return nil
}
