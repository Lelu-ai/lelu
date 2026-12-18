// Sample Cedar policy for the Lelu engine (#376). See docs/CEDAR.md.
//
// Load it with POLICY_PATH=/etc/lelu/auth.cedar (a .cedar extension selects
// Cedar), or test it with:
//   lelu-cli policy test --policy config/auth.cedar --cases <cases.yaml>
//
// Cedar has only permit and forbid. Lelu reads annotations for the rest:
// @decision("human_review") or @decision("compute") on a permit, @reason,
// @safe_tool and @safe_args, @approvals_required and @review_sla.
// A matching forbid always wins; with no matching permit the request is denied.

// Read-only tools are fine for any agent. Actions arrive normalized
// (lowercase snake_case), so getTicket and get_ticket both match.
@id("reads")
@reason("read-only actions are allowed")
permit (principal, action, resource)
when {
  context.action_normalized like "read_*" ||
  context.action_normalized like "get_*" ||
  context.action_normalized like "list_*"
};

// Small refunds go through when the agent is confident.
@id("small-refunds")
@reason("small refund within the agent's limit")
permit (principal == Agent::"billing_bot", action == Action::"refund_payment", resource)
when {
  context.args has amount &&
  context.args.amount <= 100 &&
  context.confidence.greaterThanOrEqual(decimal("0.8"))
};

// Larger refunds need two reviewers within an hour.
@id("big-refunds")
@decision("human_review")
@reason("refunds over 100 need human approval")
@approvals_required("2")
@review_sla("1h")
permit (principal == Agent::"billing_bot", action == Action::"refund_payment", resource)
when { context.args has amount && context.args.amount > 100 };

// Customer exports are redirected to a masked export.
@id("masked-export")
@decision("compute")
@reason("customer exports are masked")
@safe_tool("export_customers_masked")
@safe_args("{\"mask_pii\": true}")
permit (principal, action == Action::"export_customers", resource);

// Wire transfers are allowed only with a provider confidence signal.
@id("wire-transfers")
permit (principal == Agent::"billing_bot", action == Action::"wire_transfer", resource)
when { context.provider_signal_present };

// No agent deletes anything, whatever else permits it.
@id("no-deletes")
@reason("delete actions are never allowed for agents")
forbid (principal is Agent, action, resource)
when { context.action_normalized like "*delete*" };

// Human example: finance users can view invoices.
@id("finance-invoices")
permit (principal == User::"alice", action == Action::"view_invoices", resource);
