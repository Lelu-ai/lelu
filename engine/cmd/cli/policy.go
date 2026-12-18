package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
)

// Exit codes for `lelu-cli policy replay`.
const (
	replayOK      = 0 // replay ran (and --fail-on-new-deny, if set, found nothing)
	replayFailed  = 1 // --fail-on-new-deny found new denials, or --verify found a damaged log
	replayUsage   = 2 // bad arguments or unreadable input
	maxChangeRows = 30
)

const policyUsage = `Usage:
  lelu-cli policy replay --audit <audit.jsonl|-> --policy <proposed.yaml|.rego|.cedar> [options]
  lelu-cli policy test --policy <policy.yaml|.rego|.cedar> --cases <cases.yaml> [options]

` + "`policy test`" + ` runs table-driven cases against a policy; see
` + "`lelu-cli policy test --help`" + `. The rest of this text covers replay.

Replays the authorization decisions in an audit log against a proposed policy
and reports what would change. Use it before enforcing a policy you ran in
shadow mode, or on a pull request that changes the policy.

Options:
  --audit path               audit log (JSON lines from the engine's audit sink), or - for stdin
  --policy path              proposed policy: YAML, Rego (.rego file or a directory)
                             or Cedar (.cedar file)
  --current path             current policy; "before" is evaluated with it. Without it,
                             "before" is the decision the engine recorded
  --rego-query query         Rego query for Rego policies (default "data.lelu.authz")
  --since time               only events at or after this time: RFC 3339, or a duration
                             such as 720h meaning that long ago
  --actor name               only events with this actor
  --action glob              only events whose action matches, e.g. "send_*"
  --verify                   verify the log's signatures and chain first (needs --jwks)
  --jwks file|url            public keys for --verify
  --fail-on-new-deny         exit 1 if any replayed decision becomes deny
  --json                     print the full result as JSON
  --emit-cases path          also write the replayed decisions as test cases for
                             ` + "`lelu-cli policy test`" + `, expecting the outcome under --policy
                             (one case per distinct request; see POLICY_TEST.md)
  --emit-cases-limit n       at most n cases (default 200)

Exit status: 0 replay ran, 1 new denials with --fail-on-new-deny or a log that
failed --verify, 2 usage or input error.
`

func runPolicy(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stderr, policyUsage)
		if len(args) == 0 {
			return replayUsage
		}
		return replayOK
	}
	switch args[0] {
	case "replay":
		return runPolicyReplay(args[1:], stdout, stderr, time.Now())
	case "test":
		return runPolicyTest(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown policy subcommand %q\n\n%s", args[0], policyUsage)
		return replayUsage
	}
}

func runPolicyReplay(args []string, stdout, stderr io.Writer, now time.Time) int {
	fs := flag.NewFlagSet("policy replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, policyUsage) }
	auditPath := fs.String("audit", "", "")
	proposedPath := fs.String("policy", "", "")
	currentPath := fs.String("current", "", "")
	regoQuery := fs.String("rego-query", "data.lelu.authz", "")
	since := fs.String("since", "", "")
	actor := fs.String("actor", "", "")
	action := fs.String("action", "", "")
	verify := fs.Bool("verify", false, "")
	jwksSrc := fs.String("jwks", "", "")
	failOnDeny := fs.Bool("fail-on-new-deny", false, "")
	asJSON := fs.Bool("json", false, "")
	emitCases := fs.String("emit-cases", "", "")
	emitLimit := fs.Int("emit-cases-limit", 200, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return replayOK
		}
		return replayUsage
	}
	if *emitLimit < 1 {
		fmt.Fprintln(stderr, "policy replay: --emit-cases-limit must be at least 1")
		return replayUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "policy replay: unexpected argument %q\n\n%s", fs.Arg(0), policyUsage)
		return replayUsage
	}
	if *auditPath == "" || *proposedPath == "" {
		fmt.Fprintf(stderr, "policy replay: --audit and --policy are required\n\n%s", policyUsage)
		return replayUsage
	}
	if *verify && *jwksSrc == "" {
		fmt.Fprintln(stderr, "policy replay: --verify needs --jwks")
		return replayUsage
	}

	var sinceT time.Time
	if *since != "" {
		t, err := parseSince(*since, now)
		if err != nil {
			fmt.Fprintf(stderr, "policy replay: --since: %v\n", err)
			return replayUsage
		}
		sinceT = t
	}

	proposed, proposedDep, err := loadPolicyFile(*proposedPath, *regoQuery)
	if err != nil {
		fmt.Fprintf(stderr, "policy replay: --policy: %v\n", err)
		return replayUsage
	}
	deps := []simulate.ArgsDependence{proposedDep}
	var current *evaluator.Evaluator
	if *currentPath != "" {
		var currentDep simulate.ArgsDependence
		current, currentDep, err = loadPolicyFile(*currentPath, *regoQuery)
		if err != nil {
			fmt.Fprintf(stderr, "policy replay: --current: %v\n", err)
			return replayUsage
		}
		deps = append(deps, currentDep)
	}

	parsed, err := readAuditLog(*auditPath)
	if err != nil {
		fmt.Fprintf(stderr, "policy replay: %v\n", err)
		return replayUsage
	}

	exit := replayOK
	var verifyNote string
	if *verify {
		raw, err := loadJWKS(*jwksSrc)
		if err != nil {
			fmt.Fprintf(stderr, "policy replay: %v\n", err)
			return replayUsage
		}
		keys, err := audit.ParseJWKS(raw)
		if err != nil {
			fmt.Fprintf(stderr, "policy replay: %s: %v\n", *jwksSrc, err)
			return replayUsage
		}
		rep := audit.VerifyLog(parsed.events, keys, audit.VerifyOptions{})
		if rep.FailureCount > 0 || rep.Missing > 0 || rep.HeadMissing > 0 || len(rep.OutOfOrder) > 0 {
			verifyNote = fmt.Sprintf("FAILED: %d event(s) failed verification, %d missing, %d out of order. Run `lelu-cli audit verify` for details. The replay below uses the log as it is.",
				rep.FailureCount, rep.Missing+rep.HeadMissing, len(rep.OutOfOrder))
			exit = replayFailed
		} else {
			verifyNote = fmt.Sprintf("OK: %d event(s), signatures and chain intact (tail not checked)", rep.Events)
		}
	}

	res := simulate.Replay(context.Background(), parsed.events, simulate.ReplayOptions{
		Since:    sinceT,
		Actor:    *actor,
		Action:   *action,
		Current:  current,
		Proposed: proposed,
		Deps:     deps,
		Sim:      simulate.Evaluator{Gate: confidence.New()},
	})

	if *emitCases != "" {
		n, err := writeReplayCases(*emitCases, *proposedPath, parsed.events, res.Items, *emitLimit)
		if err != nil {
			fmt.Fprintf(stderr, "policy replay: --emit-cases: %v\n", err)
			return replayUsage
		}
		fmt.Fprintf(stderr, "policy replay: wrote %d test case(s) to %s\n", n, *emitCases)
	}

	if *asJSON {
		out := struct {
			Audit    string `json:"audit"`
			Policy   string `json:"policy"`
			Current  string `json:"current,omitempty"`
			Before   string `json:"before_source"`
			Verified string `json:"verify,omitempty"`
			simulate.ReplayResult
		}{*auditPath, *proposedPath, *currentPath, beforeSource(*currentPath), verifyNote, res}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "policy replay: write result: %v\n", err)
			return replayUsage
		}
	} else {
		printReplay(stdout, *auditPath, *proposedPath, *currentPath, verifyNote, res)
	}
	if *failOnDeny && res.Summary.NewlyDenied > 0 {
		if !*asJSON {
			fmt.Fprintf(stdout, "\n--fail-on-new-deny: %d decision(s) would become deny.\n", res.Summary.NewlyDenied)
		}
		exit = replayFailed
	}
	return exit
}

func beforeSource(currentPath string) string {
	if currentPath == "" {
		return "recorded"
	}
	return "current_policy"
}

// parseSince accepts an RFC 3339 time or a duration meaning "that long ago".
func parseSince(v string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is neither an RFC 3339 time nor a duration such as 720h", v)
	}
	if d < 0 {
		return time.Time{}, fmt.Errorf("duration %q must not be negative", v)
	}
	return now.Add(-d), nil
}

// loadPolicyFile loads a YAML, Rego or Cedar policy and analyzes its use of
// call arguments. A .cedar file is Cedar; a directory or a .rego file is Rego;
// anything else is YAML.
func loadPolicyFile(p, regoQuery string) (*evaluator.Evaluator, simulate.ArgsDependence, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, simulate.ArgsDependence{}, err
	}
	ev := evaluator.New()
	if !st.IsDir() && evaluator.IsCedarPath(p) {
		if err := ev.LoadCedarPolicy(p); err != nil {
			return nil, simulate.ArgsDependence{}, err
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return nil, simulate.ArgsDependence{}, err
		}
		return ev, simulate.AnalyzeCedarPolicy(src), nil
	}
	if st.IsDir() || simulate.IsRegoPath(p) {
		if err := ev.LoadRegoPolicy(p, regoQuery); err != nil {
			return nil, simulate.ArgsDependence{}, err
		}
		src, err := readRegoSources(p, st.IsDir())
		if err != nil {
			return nil, simulate.ArgsDependence{}, err
		}
		return ev, simulate.AnalyzePolicy(src, true), nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, simulate.ArgsDependence{}, err
	}
	if err := ev.LoadPolicyBytes(data); err != nil {
		return nil, simulate.ArgsDependence{}, err
	}
	return ev, simulate.AnalyzePolicy(data, false), nil
}

// readRegoSources concatenates the .rego files of a policy, for analysis only.
func readRegoSources(p string, isDir bool) ([]byte, error) {
	if !isDir {
		return os.ReadFile(p)
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	var all []byte
	for _, e := range entries {
		if e.IsDir() || !simulate.IsRegoPath(e.Name()) {
			continue
		}
		b, err := os.ReadFile(p + string(os.PathSeparator) + e.Name())
		if err != nil {
			return nil, err
		}
		all = append(append(all, b...), '\n')
	}
	return all, nil
}

var outcomeOrder = []string{simulate.OutcomeAllow, simulate.OutcomeReadOnly, simulate.OutcomeCompute, simulate.OutcomeReview, simulate.OutcomeDeny}

func printReplay(w io.Writer, auditPath, proposedPath, currentPath, verifyNote string, res simulate.ReplayResult) {
	s := res.Summary
	fmt.Fprintf(w, "Policy replay: %s against %s\n", auditPath, proposedPath)
	if currentPath != "" {
		fmt.Fprintf(w, "Before: evaluated with %s\n", currentPath)
	} else {
		fmt.Fprintln(w, "Before: the decision the engine recorded")
	}
	if verifyNote != "" {
		fmt.Fprintf(w, "Verify: %s\n", verifyNote)
	}

	fmt.Fprintf(w, "\nDecisions:      %d", s.Decisions)
	if s.NotDecisions > 0 {
		fmt.Fprintf(w, " (%d other audit records skipped)", s.NotDecisions)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Replayed:       %d\n", s.Replayed)
	fmt.Fprintf(w, "  Unchanged:    %d\n", s.Unchanged)
	fmt.Fprintf(w, "  Changed:      %d\n", s.Changed)
	fmt.Fprintf(w, "    newly deny:   %d\n", s.NewlyDenied)
	fmt.Fprintf(w, "    newly review: %d\n", s.NewlyReview)
	fmt.Fprintf(w, "    newly allow:  %d\n", s.NewlyAllowed)
	if s.OtherChanges > 0 {
		fmt.Fprintf(w, "    other:        %d (to read_only or compute)\n", s.OtherChanges)
	}
	fmt.Fprintf(w, "Not replayable: %d\n", s.NotReplayable)
	if s.Errors > 0 {
		fmt.Fprintf(w, "Errors:         %d (see --json)\n", s.Errors)
	}

	// The shadow → enforce view: recorded decisions are what the engine
	// decided (in shadow mode, what enforcement would have done).
	fmt.Fprintln(w, "\nOutcomes (recorded → under the proposed policy):")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, o := range outcomeOrder {
		fmt.Fprintf(tw, "  %s\t%d\t→\t%d\n", o, s.Recorded[o], s.Proposed[o])
	}
	tw.Flush()
	blockedNow := s.Recorded[simulate.OutcomeDeny] + s.Recorded[simulate.OutcomeReview] + s.Recorded[simulate.OutcomeCompute]
	blockedAfter := s.Proposed[simulate.OutcomeDeny] + s.Proposed[simulate.OutcomeReview] + s.Proposed[simulate.OutcomeCompute]
	fmt.Fprintf(w, "Stopped or held (deny, review, compute): %d recorded, %d under the proposed policy.\n", blockedNow, blockedAfter)
	fmt.Fprintln(w, "For a log written in shadow mode, the recorded column is what enforcement would have done.")

	if len(res.Changes) > 0 {
		fmt.Fprintln(w, "\nChanges by action:")
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  ACTION\tBEFORE\tAFTER\tCOUNT\tEXAMPLE TRACE IDS")
		for i, g := range res.Changes {
			if i == maxChangeRows {
				fmt.Fprintf(tw, "  … %d more (see --json)\t\t\t\t\n", len(res.Changes)-maxChangeRows)
				break
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\n", g.Action, g.Before, g.After, g.Count, strings.Join(g.Examples, ", "))
		}
		tw.Flush()
	}

	if s.NotReplayable > 0 {
		reasons := map[string]int{}
		for _, it := range res.Items {
			if it.NotReplayed != "" {
				reasons[it.NotReplayed]++
			}
		}
		keys := make([]string, 0, len(reasons))
		for k := range reasons {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return reasons[keys[i]] > reasons[keys[j]] })
		fmt.Fprintln(w, "\nNot replayable (counted with their recorded outcome):")
		for _, k := range keys {
			fmt.Fprintf(w, "  %d × %s\n", reasons[k], k)
		}
	}
}
