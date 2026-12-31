package nhi

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// ToolCapability classifies the security-relevant capability of a tool/action.
type ToolCapability string

const (
	CapPrivateRead    ToolCapability = "private_read"
	CapUntrustedInput ToolCapability = "untrusted_input"
	CapEgress         ToolCapability = "egress"
	CapDestructive    ToolCapability = "destructive"
)

// orderedCapabilities defines the canonical output order for ClassifyTool.
var orderedCapabilities = []ToolCapability{
	CapPrivateRead,
	CapUntrustedInput,
	CapEgress,
	CapDestructive,
}

// Built-in default patterns for each capability. All matching uses
// evaluator.MatchAnyPattern (case-insensitive, camelCase/separator normalized,
// "*" wildcards).
var (
	defaultPrivateReadPatterns = []string{
		"*secret*", "*vault*", "*credential*", "*password*", "*keychain*",
		"*.env*", "*.ssh*", "*private*",
		"*gmail*", "*inbox*",
		"read_email*", "email_read*", "get_email*", "list_email*", "search_email*",
		"mail_read*", "read_mail*",
		"read_file*", "file_read*", "fs_read*", "cat_file*",
		"db_read*", "db_query*", "sql_query*", "query_db*", "select_*",
		"database_read*", "database_query*",
		"crm_read*", "crm_get*", "customer_read*", "customer_db*",
		"user_read*", "read_user*", "get_user*",
		"drive_read*", "docs_read*", "slack_read*", "calendar_read*",
		"notes_read*", "kb_read*", "wiki_read*", "notion_read*", "jira_read*",
		"read_private*", "*_read_private*",
	}

	defaultUntrustedInputPatterns = []string{
		"*web_fetch*", "*web_search*", "*web_browse*", "*web_scrape*", "*web_crawl*", "*web_read*",
		"fetch_url*", "url_fetch*", "fetch_page*", "fetch_web*", "get_url*", "load_url*",
		"browse*", "scrape*", "crawl*", "search_web*", "internet_search*",
		"http_get*", "rss_*", "feed_read*", "read_feed*",
		"*untrusted*", "external_fetch*", "external_read*",
		"read_issue*", "issue_read*", "github_issue*",
		"read_comment*", "comment_read*", "read_ticket*", "ticket_read*", "support_ticket*",
		"read_webpage*", "webpage_*", "html_fetch*",
	}

	// Aligned with session taint's defaultEgressPatterns, excluding read-only
	// email patterns so tools like gmail_read/read_email classify as
	// private_read rather than egress.
	defaultEgressCapabilityPatterns = []string{
		"send_*", "*_send", "*_send_*",
		"post", "post_*", "*_post", "*_post_*",
		"http_put*", "http_patch*", "http_request*", "http_call*", "http_send*",
		"*upload*", "*webhook*", "*exfil*",
		"email_send*", "compose_email*", "mail_send*", "smtp_*",
		"publish*", "*_publish", "notify*", "*_notify", "broadcast*", "tweet*",
		"git_push*", "push_*", "curl*", "wget*", "export_*", "*_export",
		"slack_message*", "slack_notify*", "discord_send*", "discord_post*",
		"teams_send*", "teams_post*",
	}

	defaultDestructivePatterns = []string{
		"*delete*", "*remove*", "*drop*", "*destroy*", "*purge*", "*wipe*",
		"*truncate*", "*revoke*", "*terminate*", "*kill*",
		"rm_*", "*_rm", "unlink*", "format_disk*", "reset_*",
		"exec_*", "*_exec", "shell*", "bash*", "run_command*", "run_shell*",
		"eval_*", "system_cmd*",
		"db_write*", "db_drop*", "sql_exec*",
		"write_file*", "file_write*", "fs_write*",
		"refund*", "*_refund", "transfer_funds*", "wire_transfer*",
		"charge_*", "payout*", "payment_send*",
		"deploy*", "rollback*", "chmod*", "chown*", "sudo*",
	}

	// Mirrors server.defaultEgressPatterns so session_rules without an explicit
	// egress list matches the same egress tools that session taint enforces.
	sessionTaintDefaultEgressPatterns = []string{
		"send_*", "*email*", "http_*",
		"post", "post_*", "*_post", "*_post_*",
		"*upload*", "*webhook*",
		"fetch*", "curl*", "wget*",
	}
)

// ToolClassifier classifies tool names into capabilities using built-in
// patterns plus optional policy session_rules and tool_capabilities overrides.
type ToolClassifier struct {
	patterns map[ToolCapability][]string
	none     []string // tools the policy says have no capability
}

// NewToolClassifier builds a ToolClassifier from an optional PosturePolicy.
func NewToolClassifier(policy *evaluator.PosturePolicy) *ToolClassifier {
	pats := map[ToolCapability][]string{
		CapPrivateRead:    append([]string(nil), defaultPrivateReadPatterns...),
		CapUntrustedInput: append([]string(nil), defaultUntrustedInputPatterns...),
		CapEgress:         append([]string(nil), defaultEgressCapabilityPatterns...),
		CapDestructive:    append([]string(nil), defaultDestructivePatterns...),
	}
	var none []string
	if policy != nil {
		none = policy.ToolCapabilities[evaluator.CapabilityNone]
		if len(policy.SessionRules.SensitiveRead) > 0 {
			pats[CapPrivateRead] = append(pats[CapPrivateRead], policy.SessionRules.SensitiveRead...)
		}
		if len(policy.SessionRules.Egress) > 0 {
			pats[CapEgress] = append(pats[CapEgress], policy.SessionRules.Egress...)
		}
		for capKey, extra := range policy.ToolCapabilities {
			capVal := ToolCapability(capKey)
			if _, ok := pats[capVal]; ok && len(extra) > 0 {
				pats[capVal] = append(pats[capVal], extra...)
			}
		}
	}
	return &ToolClassifier{patterns: pats, none: none}
}

// Classify returns the deduplicated, canonically ordered capabilities matching
// tool. Tools matching no capability return nil (empty slice).
func (c *ToolClassifier) Classify(tool string) []ToolCapability {
	tool = strings.TrimSpace(tool)
	if tool == "" || tool == "*" || evaluator.MatchAnyPattern(c.none, tool) {
		return nil
	}
	var out []ToolCapability
	for _, capVal := range orderedCapabilities {
		if evaluator.MatchAnyPattern(c.patterns[capVal], tool) {
			out = append(out, capVal)
		}
	}
	return out
}

// ClassifyTool classifies a single tool name using built-in patterns and any
// overrides from policy (which may be nil).
func ClassifyTool(tool string, policy *evaluator.PosturePolicy) []ToolCapability {
	return NewToolClassifier(policy).Classify(tool)
}

// ── COMBO-01: Data Exfiltration Path ─────────────────────────────────────────
//
// Detects agents that can simultaneously reach private_read, untrusted_input,
// and egress tools without egress being gated by human_review/deny or guarded
// by a session_rules block. This is the "lethal trifecta" for prompt-injection
// data exfiltration.

func checkCOMBO01(e *NHIEntry, policy *evaluator.PosturePolicy, mcpTools []string) []OWASPFinding {
	// Only evaluate agent identities (registered agents and policy-defined scopes).
	if e.Type != NHITypeRegisteredAgent && e.Type != NHITypePolicyScope {
		return nil
	}

	actorName := e.Name
	if policy != nil {
		if resolved := policy.ResolveScopeName(e.PolicyScope, e.Name, e.ID); resolved != "" {
			actorName = resolved
		}
	}

	var tools []string
	if policy != nil {
		tools = policy.AgentReachableTools(actorName, e.Scopes, mcpTools)
	} else {
		tools = dedupeSorted(e.Scopes)
	}
	if len(tools) == 0 {
		return nil
	}

	classifier := NewToolClassifier(policy)
	var privateReads, untrustedInputs, egressTools []string
	for _, t := range tools {
		for _, capVal := range classifier.Classify(t) {
			switch capVal {
			case CapPrivateRead:
				privateReads = append(privateReads, t)
			case CapUntrustedInput:
				untrustedInputs = append(untrustedInputs, t)
			case CapEgress:
				egressTools = append(egressTools, t)
			}
		}
	}

	if len(privateReads) == 0 || len(untrustedInputs) == 0 || len(egressTools) == 0 {
		return nil
	}

	// Determine which egress tools are NOT gated by a human_review/deny/compute
	// policy rule or by a session_rules block covering the agent's private reads.
	var ungatedEgress []string
	var unguardedPrivateReads []string
	unguardedPRSet := make(map[string]struct{})

	for _, eg := range egressTools {
		if policy != nil && policy.IsActionGated(actorName, eg) {
			continue
		}
		if policy != nil && sessionRulesCoversEgress(policy.SessionRules, eg) && len(policy.SessionRules.SensitiveRead) > 0 {
			// Egress is tainted when the private read matches sensitive_read.
			// Only private reads NOT covered by sensitive_read remain exposed.
			exposedPR := false
			for _, pr := range privateReads {
				if !evaluator.MatchAnyPattern(policy.SessionRules.SensitiveRead, pr) {
					exposedPR = true
					unguardedPRSet[pr] = struct{}{}
				}
			}
			if !exposedPR {
				continue
			}
		} else {
			for _, pr := range privateReads {
				unguardedPRSet[pr] = struct{}{}
			}
		}
		ungatedEgress = append(ungatedEgress, eg)
	}

	if len(ungatedEgress) == 0 {
		return nil
	}

	for _, pr := range privateReads {
		if _, ok := unguardedPRSet[pr]; ok {
			unguardedPrivateReads = append(unguardedPrivateReads, pr)
		}
	}
	if len(unguardedPrivateReads) == 0 {
		unguardedPrivateReads = privateReads
	}

	return []OWASPFinding{{
		CheckID:  "COMBO-01",
		Title:    "Data Exfiltration Path — Private Read + Untrusted Input + Ungated Egress",
		Severity: "high",
		Description: fmt.Sprintf(
			"Agent %q can reach private_read (%s), untrusted_input (%s), and ungated egress (%s). "+
				"A prompt injection from untrusted input can read private data and exfiltrate it through the egress tool.",
			e.Name,
			strings.Join(unguardedPrivateReads, ", "),
			strings.Join(untrustedInputs, ", "),
			strings.Join(ungatedEgress, ", "),
		),
		Remediation: "Add a session_rules block covering sensitive_read and egress to taint sessions before data leaves, " +
			"route egress tools to human_review (or deny) in policy rules, " +
			"or split private_read, untrusted_input, and egress across separate agents.",
	}}
}

func sessionRulesCoversEgress(sr evaluator.SessionRules, tool string) bool {
	if len(sr.Egress) > 0 {
		return evaluator.MatchAnyPattern(sr.Egress, tool)
	}
	return evaluator.MatchAnyPattern(sessionTaintDefaultEgressPatterns, tool)
}

func dedupeSorted(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && s != "*" {
			seen[s] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
