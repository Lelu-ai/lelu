package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// Exit codes for `lelu-cli audit verify`.
const (
	exitVerified = 0 // nothing wrong found in what could be checked
	exitFailed   = 1 // the log was edited, reordered, has gaps or was truncated
	exitUsage    = 2 // bad arguments or unreadable input; nothing was verified
)

const (
	maxJWKSBytes  = 1 << 20  // a JWKS document is a few KB; 1 MiB is generous
	maxLineBytes  = 16 << 20 // one audit event; bounded so a hostile file can't exhaust memory on one line
	jwksTimeout   = 10 * time.Second
	maxListedRows = 20 // per category in human output; --json carries everything
)

const auditUsage = `Usage:
  lelu-cli audit verify <audit.jsonl|-> --jwks <file|url> [options]
  lelu-cli audit evidence --audit <audit.jsonl|-> --out <dir|bundle.zip> [options]
                            (see: lelu-cli audit evidence --help)
  lelu-cli audit prove <audit.jsonl|-> --seq N --checkpoints <file|url> [options]
  lelu-cli audit verify-proof <proof.json|-> --jwks <file|url> [--checkpoints <file|url>]

Checks a Lelu audit log: every receipt signature, every hash-chain link, the
order of sequence numbers, gaps between them and, with --high-water or
--state, events cut from the end.

Options:
  --jwks string             JWKS file, or URL such as http://localhost:8082/.well-known/jwks.json
                            (https required except for localhost)
  --high-water N            the writer's sequence high-water mark (next_seq in the chain state file)
  --state path              read the high-water mark from the chain state file (audit-chain.json)
  --genesis-prev-hash hash  prev_hash the first event must carry, when verifying a later segment
                            on its own (default "": the log starts at the beginning)
  --checkpoints file|url    signed checkpoints held outside the engine (LELU_AUDIT_CHECKPOINT_PATH);
                            reports truncation and rewrites against them, and the last proven event
  --unsigned-before N       accept unsigned events with a sequence number below N, for a log whose
                            signing was turned on later. Links are still checked. Use the number you
                            know, not one read from the log: a stripped signature looks the same
  --no-signatures           count gaps and reordering only, for a log that was never signed
  --json                    print the full report as JSON

Exit status: 0 nothing wrong found, 1 verification failed, 2 usage or input error.
Without --high-water, --state or --checkpoints, events deleted from the end cannot be detected.

audit prove writes an inclusion proof for one event against a checkpoint
(--tree-size N picks one; default: the newest that covers the event; --out
file, default stdout; --jwks checks the checkpoint first). audit verify-proof
checks such a proof without the log; with --checkpoints, the proof's
checkpoint must also be one of those, obtained independently.
`

// runAudit dispatches `lelu-cli audit <subcommand>`.
func runAudit(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stderr, auditUsage)
		if len(args) == 0 {
			return exitUsage
		}
		return exitVerified
	}
	switch args[0] {
	case "verify":
		return runAuditVerify(args[1:], stdout, stderr)
	case "evidence":
		return runAuditEvidence(args[1:], stdout, stderr)
	case "prove":
		return runAuditProve(args[1:], stdout, stderr)
	case "verify-proof":
		return runAuditVerifyProof(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown audit subcommand %q\n\n%s", args[0], auditUsage)
		return exitUsage
	}
}

func runAuditVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, auditUsage) }
	jwksSrc := fs.String("jwks", "", "")
	highWater := fs.Uint64("high-water", 0, "")
	statePath := fs.String("state", "", "")
	genesis := fs.String("genesis-prev-hash", "", "")
	noSigs := fs.Bool("no-signatures", false, "")
	unsignedBefore := fs.Uint64("unsigned-before", 0, "")
	asJSON := fs.Bool("json", false, "")
	checkpointsSrc := fs.String("checkpoints", "", "")

	// Accept flags before and after the file argument: the flag package stops
	// at the first positional, so parse again over whatever follows it.
	var positional []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return exitVerified
			}
			return exitUsage
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(positional) != 1 {
		fmt.Fprintf(stderr, "audit verify: expected exactly one log file, got %d\n\n%s", len(positional), auditUsage)
		return exitUsage
	}
	highWaterSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "high-water" {
			highWaterSet = true
		}
	})
	if highWaterSet && *statePath != "" {
		fmt.Fprintln(stderr, "audit verify: pass --high-water or --state, not both")
		return exitUsage
	}
	if *jwksSrc == "" && !*noSigs {
		fmt.Fprintln(stderr, "audit verify: --jwks is required (or --no-signatures for a log that was never signed)")
		return exitUsage
	}
	if *jwksSrc != "" && *noSigs {
		fmt.Fprintln(stderr, "audit verify: --jwks and --no-signatures are mutually exclusive")
		return exitUsage
	}
	if *checkpointsSrc != "" && *noSigs {
		fmt.Fprintln(stderr, "audit verify: --checkpoints needs --jwks: checkpoints are signed")
		return exitUsage
	}

	if *unsignedBefore > 0 && *noSigs {
		fmt.Fprintln(stderr, "audit verify: --unsigned-before and --no-signatures are mutually exclusive")
		return exitUsage
	}

	opts := audit.VerifyOptions{GenesisPrevHash: *genesis, SkipSignatures: *noSigs, UnsignedBefore: *unsignedBefore}
	switch {
	case highWaterSet:
		opts.HighWater, opts.HighWaterKnown = *highWater, true
	case *statePath != "":
		hash, hw, err := audit.ReadChainState(*statePath)
		if err != nil {
			fmt.Fprintf(stderr, "audit verify: read chain state %s: %v\n", *statePath, err)
			return exitUsage
		}
		opts.HighWater, opts.HighWaterKnown, opts.StateChainHash = hw, true, hash
	}

	var keys audit.KeySet
	if !*noSigs {
		raw, err := loadJWKS(*jwksSrc)
		if err != nil {
			fmt.Fprintf(stderr, "audit verify: %v\n", err)
			return exitUsage
		}
		if keys, err = audit.ParseJWKS(raw); err != nil {
			fmt.Fprintf(stderr, "audit verify: %s: %v\n", *jwksSrc, err)
			return exitUsage
		}
	}

	parsed, err := readAuditLog(positional[0])
	if err != nil {
		fmt.Fprintf(stderr, "audit verify: %v\n", err)
		return exitUsage
	}

	var cpRep *audit.CheckpointReport
	if *checkpointsSrc != "" {
		cps, err := loadCheckpoints(*checkpointsSrc)
		if err != nil {
			fmt.Fprintf(stderr, "audit verify: %v\n", err)
			return exitUsage
		}
		r := audit.VerifyCheckpoints(parsed.events, cps, keys)
		cpRep = &r
	}

	rep := audit.VerifyLog(parsed.events, keys, opts)
	failed := rep.FailureCount > 0 || rep.Missing > 0 || rep.HeadMissing > 0 ||
		len(rep.OutOfOrder) > 0 || rep.Truncated > 0 || rep.StateMismatch || (cpRep != nil && cpRep.Failed > 0)

	dpSummary := summarizeDecisionPaths(parsed.events)

	if *asJSON {
		out := struct {
			File           string   `json:"file"`
			Verified       bool     `json:"verified"`
			Complete       bool     `json:"complete"`
			SignaturesSkip bool     `json:"signatures_skipped,omitempty"`
			NonJSONLines   int      `json:"non_json_lines,omitempty"`
			WriterErrors   []string `json:"writer_errors,omitempty"`
			audit.ChainReport
			Checkpoints   *audit.CheckpointReport `json:"checkpoint_report,omitempty"`
			DecisionPaths *decisionPathSummary    `json:"decision_paths,omitempty"`
		}{positional[0], !failed, rep.Complete() && !*noSigs, *noSigs, parsed.nonJSON, parsed.writerErrors, rep, cpRep, dpSummary}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "audit verify: write report: %v\n", err)
			return exitUsage
		}
	} else {
		printReport(stdout, positional[0], rep, parsed, *noSigs, cpRep, dpSummary)
		if start := audit.SigningStart(parsed.events); !*noSigs && rep.FailureCount > 0 && start > *unsignedBefore {
			fmt.Fprintf(stdout, "\nNote: no event before seq %d is signed, as in a log whose signing was turned on later. If you know signing began there, "+
				"add --unsigned-before %d. If those events should be signed, their signatures were removed.\n", start, start)
		}
	}
	if failed {
		return exitFailed
	}
	return exitVerified
}

// loadJWKS reads a JWKS from a file or URL. URLs must be https, except for
// loopback hosts, where the local engine serves plain http.
func loadJWKS(src string) ([]byte, error) {
	if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
		f, err := os.Open(src)
		if err != nil {
			return nil, fmt.Errorf("read JWKS: %w", err)
		}
		defer f.Close()
		return readBounded(f, maxJWKSBytes, "JWKS file")
	}
	u, err := url.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("JWKS URL: %w", err)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return nil, fmt.Errorf("JWKS URL %s: plain http is accepted only for localhost; use https", src)
	}
	client := &http.Client{Timeout: jwksTimeout}
	resp, err := client.Get(src)
	if err != nil {
		return nil, fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch JWKS %s: HTTP %d", src, resp.StatusCode)
	}
	return readBounded(resp.Body, maxJWKSBytes, "JWKS response")
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readBounded(r io.Reader, limit int64, what string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", what, limit)
	}
	return b, nil
}

type parsedLog struct {
	events       []audit.Event
	nonJSON      int      // lines that are not JSON objects (e.g. other output mixed into stdout)
	writerErrors []string // the writer's own {"error":...} lines: events it failed to record
}

// readAuditLog reads JSONL audit output: one event per line. The engine's
// audit sink also carries its own diagnostic lines ({"error": ...}) when it
// fails to sign or write an event; those are reported, not verified.
func readAuditLog(path string) (parsedLog, error) {
	if path == "-" {
		return parseAuditLog(os.Stdin)
	}
	f, err := os.Open(path)
	if err != nil {
		return parsedLog{}, fmt.Errorf("open log: %w", err)
	}
	defer f.Close()
	return parseAuditLog(f)
}

// parseAuditLog reads JSONL audit events from r; see readAuditLog.
func parseAuditLog(r io.Reader) (parsedLog, error) {
	var out parsedLog
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxLineBytes)
	for line := 1; sc.Scan(); line++ {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		if b[0] != '{' {
			out.nonJSON++
			continue
		}
		var probe struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(b, &probe); err != nil {
			out.nonJSON++
			continue
		}
		if probe.Error != "" {
			msg := fmt.Sprintf("line %d: %s", line, probe.Error)
			if probe.Detail != "" {
				msg += ": " + probe.Detail
			}
			out.writerErrors = append(out.writerErrors, msg)
			continue
		}
		var e audit.Event
		if err := json.Unmarshal(b, &e); err != nil {
			return parsedLog{}, fmt.Errorf("line %d: not an audit event: %w", line, err)
		}
		out.events = append(out.events, e)
	}
	if err := sc.Err(); err != nil {
		return parsedLog{}, fmt.Errorf("read log: %w", err)
	}
	return out, nil
}

var reasonText = map[string]string{
	audit.ReasonBrokenLink:   "prev_hash does not match the event before it: an event was removed, inserted or moved just before this one",
	audit.ReasonBadGenesis:   "first event does not continue from the expected start: the head of the log is missing or replaced (pass --genesis-prev-hash for a later segment)",
	audit.ReasonBadSignature: "signature does not match the content: this event was edited",
	audit.ReasonUnsigned:     "event has no signature",
	audit.ReasonUnknownKey:   "no key in the JWKS matches this event's kid",
	audit.ReasonUnencodable:  "event could not be canonicalized",
}

type decisionPathSummary struct {
	Events             int            `json:"events"`
	ByConfidenceSource map[string]int `json:"by_confidence_source,omitempty"`
	ByMatchedRule      map[string]int `json:"by_matched_rule,omitempty"`
	ByCheck            map[string]int `json:"by_check,omitempty"`
}

func summarizeDecisionPaths(events []audit.Event) *decisionPathSummary {
	var s decisionPathSummary
	for _, e := range events {
		if e.DecisionPath == nil {
			continue
		}
		s.Events++
		if e.DecisionPath.ConfidenceSource != "" {
			if s.ByConfidenceSource == nil {
				s.ByConfidenceSource = map[string]int{}
			}
			s.ByConfidenceSource[e.DecisionPath.ConfidenceSource]++
		}
		if e.DecisionPath.MatchedRule != "" {
			if s.ByMatchedRule == nil {
				s.ByMatchedRule = map[string]int{}
			}
			s.ByMatchedRule[e.DecisionPath.MatchedRule]++
		}
		for _, ch := range e.DecisionPath.Checks {
			if s.ByCheck == nil {
				s.ByCheck = map[string]int{}
			}
			s.ByCheck[ch]++
		}
	}
	if s.Events == 0 {
		return nil
	}
	return &s
}

func formatCountMap(m map[string]int) string {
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
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	return strings.Join(parts, ", ")
}

func printReport(w io.Writer, file string, rep audit.ChainReport, p parsedLog, noSigs bool, cpRep *audit.CheckpointReport, dp *decisionPathSummary) {
	fmt.Fprintf(w, "Audit log: %s\n", file)
	fmt.Fprintf(w, "Events:    %d\n", rep.Events)
	if noSigs {
		fmt.Fprintln(w, "Signatures: NOT CHECKED (--no-signatures): edits cannot be detected")
	} else if rep.FailureCount == 0 {
		fmt.Fprintln(w, "Signatures and links: OK")
		if rep.PreSigning > 0 {
			fmt.Fprintf(w, "  %d event(s) from before signing began have no signature: an edit made since then would show, an earlier one would not\n", rep.PreSigning)
		}
	} else {
		fmt.Fprintf(w, "Signatures and links: FAILED at %d event(s)\n", rep.FailureCount)
		for i, f := range rep.Failures {
			if i == maxListedRows {
				fmt.Fprintf(w, "  ... and %d more (use --json for all)\n", rep.FailureCount-maxListedRows)
				break
			}
			for _, r := range f.Reasons {
				fmt.Fprintf(w, "  event #%d (seq %d): %s\n", f.Index, f.Seq, reasonText[r])
			}
		}
	}

	if len(rep.OutOfOrder) > 0 {
		fmt.Fprintf(w, "Order: FAILED, %d event(s) out of sequence\n", len(rep.OutOfOrder))
		for i, d := range rep.OutOfOrder {
			if i == maxListedRows {
				fmt.Fprintf(w, "  ... and %d more\n", len(rep.OutOfOrder)-maxListedRows)
				break
			}
			fmt.Fprintf(w, "  event #%d has seq %d after seq %d: reordered or duplicated\n", d.Index, d.Seq, d.PrevSeq)
		}
	} else {
		fmt.Fprintln(w, "Order: OK")
	}

	if rep.Missing > 0 || rep.HeadMissing > 0 {
		fmt.Fprintf(w, "Gaps: FAILED, %d sequence number(s) missing\n", rep.Missing+rep.HeadMissing)
		if rep.HeadMissing > 0 {
			fmt.Fprintf(w, "  seq 1 to %d: absent before the first event\n", rep.HeadMissing)
		}
		for i, g := range rep.Gaps {
			if i == maxListedRows {
				fmt.Fprintf(w, "  ... and %d more gaps\n", len(rep.Gaps)-maxListedRows)
				break
			}
			fmt.Fprintf(w, "  %d event(s) missing between seq %d and %d\n", g.Count, g.After, g.Before)
		}
	} else {
		fmt.Fprintln(w, "Gaps: none")
	}

	switch {
	case !rep.HighWaterKnown:
		fmt.Fprintln(w, "Tail: NOT CHECKED: pass --high-water or --state to detect events deleted from the end")
	case rep.StateMismatch:
		fmt.Fprintln(w, "Tail: FAILED, the chain state file belongs to another log: the last event it names is not in this one, so events deleted from the end would not show")
	case rep.Truncated > 0:
		fmt.Fprintf(w, "Tail: FAILED, %d event(s) missing after the last one (truncated)\n", rep.Truncated)
	default:
		fmt.Fprintln(w, "Tail: OK")
	}

	if rep.Unnumbered > 0 {
		fmt.Fprintf(w, "Warning: %d event(s) carry no sequence number; their absence cannot be detected\n", rep.Unnumbered)
	}
	if len(p.writerErrors) > 0 {
		fmt.Fprintf(w, "Warning: the writer recorded %d failure line(s); the events they name were never logged:\n", len(p.writerErrors))
		for i, e := range p.writerErrors {
			if i == maxListedRows {
				fmt.Fprintf(w, "  ... and %d more\n", len(p.writerErrors)-maxListedRows)
				break
			}
			fmt.Fprintf(w, "  %s\n", e)
		}
	}
	if p.nonJSON > 0 {
		fmt.Fprintf(w, "Warning: skipped %d line(s) that are not JSON objects\n", p.nonJSON)
	}

	if cpRep != nil {
		printCheckpointReport(w, *cpRep)
	}

	if dp != nil {
		fmt.Fprintf(w, "Decision paths: %d event(s)\n", dp.Events)
		if len(dp.ByConfidenceSource) > 0 {
			fmt.Fprintf(w, "  confidence sources: %s\n", formatCountMap(dp.ByConfidenceSource))
		}
		if len(dp.ByMatchedRule) > 0 {
			fmt.Fprintf(w, "  matched rules:      %s\n", formatCountMap(dp.ByMatchedRule))
		}
		if len(dp.ByCheck) > 0 {
			fmt.Fprintf(w, "  checks fired:       %s\n", formatCountMap(dp.ByCheck))
		}
	}

	failed := rep.FailureCount > 0 || rep.Missing > 0 || rep.HeadMissing > 0 || len(rep.OutOfOrder) > 0 || rep.Truncated > 0 || rep.StateMismatch ||
		(cpRep != nil && cpRep.Failed > 0)
	switch {
	case failed:
		fmt.Fprintln(w, "\nResult: FAILED")
	case noSigs || !rep.Complete():
		fmt.Fprintln(w, "\nResult: no problems found, but the log is not certified complete (see above)")
	default:
		fmt.Fprintln(w, "\nResult: VERIFIED and complete")
	}
}
