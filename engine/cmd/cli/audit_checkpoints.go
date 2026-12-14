package main

// Checkpoint commands (#252): `audit verify --checkpoints`, `audit prove` and
// `audit verify-proof`. See docs/AUDIT_RECEIPTS.md#checkpoints.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

const (
	maxCheckpointBytes = 64 << 20 // a checkpoint is ~600 bytes; this is ~100k of them
	maxProofBytes      = 16 << 20
)

var checkpointStatusText = map[string]string{
	audit.CheckpointBadSignature:     "checkpoint signature does not verify: it proves nothing",
	audit.CheckpointTreeStartMissing: "the log does not contain the event this checkpoint's tree starts at",
	audit.CheckpointTruncated:        "TRUNCATED: the log is shorter than this checkpoint",
	audit.CheckpointRewritten:        "REWRITTEN: the log no longer contains the events this checkpoint committed to",
}

func printCheckpointReport(w io.Writer, r audit.CheckpointReport) {
	if r.Failed == 0 {
		fmt.Fprintf(w, "Checkpoints: OK, %d checked\n", r.Checkpoints)
	} else {
		fmt.Fprintf(w, "Checkpoints: FAILED, %d of %d do not match the log\n", r.Failed, r.Checkpoints)
		listed := 0
		for _, c := range r.Results {
			if c.Status == audit.CheckpointOK {
				continue
			}
			if listed == maxListedRows {
				fmt.Fprintf(w, "  ... and %d more (use --json for all)\n", r.Failed-maxListedRows)
				break
			}
			listed++
			fmt.Fprintf(w, "  checkpoint #%d (seq %d, tree size %d, %s): %s\n", c.Index, c.Seq, c.TreeSize, c.Time, checkpointStatusText[c.Status])
			if c.Status == audit.CheckpointRewritten {
				fmt.Fprintf(w, "    changed: an event after seq %d, up to seq %d\n", c.ChangedAfterSeq, c.ChangedThroughSeq)
			}
			if c.Detail != "" {
				fmt.Fprintf(w, "    %s\n", c.Detail)
			}
		}
	}
	if r.LastProvenSeq > 0 {
		fmt.Fprintf(w, "Last proven event: seq %d (tree size %d); %d event(s) after it are not yet covered by a checkpoint\n",
			r.LastProvenSeq, r.LastProvenTreeSize, r.Unproven)
	} else {
		fmt.Fprintln(w, "Last proven event: none — no checkpoint matches the log")
	}
}

// loadCheckpoints reads a checkpoint JSONL file or URL. URLs follow the JWKS
// rules: https, or http to localhost.
func loadCheckpoints(src string) ([]audit.Checkpoint, error) {
	var raw []byte
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		u, err := url.Parse(src)
		if err != nil {
			return nil, fmt.Errorf("checkpoints URL: %w", err)
		}
		if u.Scheme == "http" && !isLoopback(u.Hostname()) {
			return nil, fmt.Errorf("checkpoints URL %s: plain http is accepted only for localhost; use https", src)
		}
		client := &http.Client{Timeout: jwksTimeout}
		resp, err := client.Get(src)
		if err != nil {
			return nil, fmt.Errorf("fetch checkpoints: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch checkpoints %s: HTTP %d", src, resp.StatusCode)
		}
		if raw, err = readBounded(resp.Body, maxCheckpointBytes, "checkpoints response"); err != nil {
			return nil, err
		}
	} else {
		f, err := os.Open(src)
		if err != nil {
			return nil, fmt.Errorf("read checkpoints: %w", err)
		}
		defer f.Close()
		if raw, err = readBounded(f, maxCheckpointBytes, "checkpoints file"); err != nil {
			return nil, err
		}
	}
	cps, err := audit.ParseCheckpoints(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", src, err)
	}
	if len(cps) == 0 {
		return nil, fmt.Errorf("%s: no checkpoints", src)
	}
	return cps, nil
}

// parseInterleaved parses flags that may come before or after one positional
// argument, like runAuditVerify. It returns the positionals, or an exit code.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, int, bool) {
	var positional []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, exitVerified, false
			}
			return nil, exitUsage, false
		}
		if fs.NArg() == 0 {
			return positional, 0, true
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
}

func runAuditProve(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit prove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, auditUsage) }
	seq := fs.Uint64("seq", 0, "")
	cpSrc := fs.String("checkpoints", "", "")
	treeSize := fs.Uint64("tree-size", 0, "")
	jwksSrc := fs.String("jwks", "", "")
	out := fs.String("out", "", "")
	positional, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(positional) != 1 || *seq == 0 || *cpSrc == "" {
		fmt.Fprintf(stderr, "audit prove: needs one log file, --seq N and --checkpoints\n\n%s", auditUsage)
		return exitUsage
	}
	cps, err := loadCheckpoints(*cpSrc)
	if err != nil {
		fmt.Fprintf(stderr, "audit prove: %v\n", err)
		return exitUsage
	}
	var keys audit.KeySet
	if *jwksSrc != "" {
		raw, err := loadJWKS(*jwksSrc)
		if err == nil {
			keys, err = audit.ParseJWKS(raw)
		}
		if err != nil {
			fmt.Fprintf(stderr, "audit prove: %v\n", err)
			return exitUsage
		}
	}
	parsed, err := readAuditLog(positional[0])
	if err != nil {
		fmt.Fprintf(stderr, "audit prove: %v\n", err)
		return exitUsage
	}

	// Candidates: the checkpoint with --tree-size, or every checkpoint whose
	// range covers the event, newest first.
	var cands []audit.Checkpoint
	for i := len(cps) - 1; i >= 0; i-- {
		c := cps[i]
		if *treeSize != 0 && c.TreeSize != *treeSize {
			continue
		}
		if *treeSize == 0 && (*seq < c.FirstSeq || *seq > c.Seq) {
			continue
		}
		if keys != nil {
			if err := audit.VerifyCheckpointSignature(c, keys); err != nil {
				continue
			}
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		fmt.Fprintf(stderr, "audit prove: no checkpoint covers seq %d\n", *seq)
		return exitFailed
	}
	var proof audit.InclusionProof
	var lastErr error
	for _, c := range cands {
		if proof, lastErr = audit.ProveInclusion(parsed.events, c, *seq); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		fmt.Fprintf(stderr, "audit prove: %v\n", lastErr)
		return exitFailed
	}

	w := stdout
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			fmt.Fprintf(stderr, "audit prove: %v\n", err)
			return exitUsage
		}
		defer f.Close()
		w = f
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(proof); err != nil {
		fmt.Fprintf(stderr, "audit prove: write proof: %v\n", err)
		return exitUsage
	}
	if *out != "" {
		fmt.Fprintf(stderr, "audit prove: seq %d is leaf %d of %d under the checkpoint at seq %d; proof written to %s\n",
			*seq, proof.LeafIndex, proof.TreeSize, proof.Checkpoint.Seq, *out)
	}
	return exitVerified
}

func runAuditVerifyProof(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit verify-proof", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, auditUsage) }
	jwksSrc := fs.String("jwks", "", "")
	cpSrc := fs.String("checkpoints", "", "")
	positional, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(positional) != 1 || *jwksSrc == "" {
		fmt.Fprintf(stderr, "audit verify-proof: needs one proof file and --jwks\n\n%s", auditUsage)
		return exitUsage
	}
	raw, err := loadJWKS(*jwksSrc)
	if err != nil {
		fmt.Fprintf(stderr, "audit verify-proof: %v\n", err)
		return exitUsage
	}
	keys, err := audit.ParseJWKS(raw)
	if err != nil {
		fmt.Fprintf(stderr, "audit verify-proof: %s: %v\n", *jwksSrc, err)
		return exitUsage
	}
	var r io.Reader = os.Stdin
	if positional[0] != "-" {
		f, err := os.Open(positional[0])
		if err != nil {
			fmt.Fprintf(stderr, "audit verify-proof: %v\n", err)
			return exitUsage
		}
		defer f.Close()
		r = f
	}
	b, err := readBounded(r, maxProofBytes, "proof")
	if err != nil {
		fmt.Fprintf(stderr, "audit verify-proof: %v\n", err)
		return exitUsage
	}
	var p audit.InclusionProof
	if err := json.Unmarshal(b, &p); err != nil {
		fmt.Fprintf(stderr, "audit verify-proof: not an inclusion proof: %v\n", err)
		return exitUsage
	}

	if err := audit.VerifyInclusionProof(p, keys); err != nil {
		fmt.Fprintf(stdout, "Proof: FAILED: %v\n", err)
		return exitFailed
	}
	if *cpSrc != "" {
		cps, err := loadCheckpoints(*cpSrc)
		if err != nil {
			fmt.Fprintf(stderr, "audit verify-proof: %v\n", err)
			return exitUsage
		}
		found := false
		for _, c := range cps {
			if c.TreeSize == p.Checkpoint.TreeSize && c.MerkleRoot == p.Checkpoint.MerkleRoot &&
				c.FirstSeq == p.Checkpoint.FirstSeq && audit.VerifyCheckpointSignature(c, keys) == nil {
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(stdout, "Proof: FAILED: the proof's checkpoint (tree size %d) is not among the checkpoints in %s\n", p.TreeSize, *cpSrc)
			return exitFailed
		}
	}
	e := p.Event
	fmt.Fprintf(stdout, "Proof: VERIFIED\n")
	fmt.Fprintf(stdout, "  event:      seq %d, %s %s by %s at %s (trace %s)\n", e.Seq, e.Decision, e.Action, e.Actor, e.Timestamp.UTC().Format("2006-01-02T15:04:05Z"), e.TraceID)
	fmt.Fprintf(stdout, "  included:   leaf %d of %d\n", p.LeafIndex, p.TreeSize)
	fmt.Fprintf(stdout, "  checkpoint: seq %d, root %s, signed %s (kid %s)\n", p.Checkpoint.Seq, p.Checkpoint.MerkleRoot, p.Checkpoint.Time.UTC().Format("2006-01-02T15:04:05Z"), p.Checkpoint.KeyID)
	if *cpSrc == "" {
		fmt.Fprintln(stdout, "  note:       the checkpoint came with the proof; pass --checkpoints with a copy you hold to rule out one made for the occasion")
	}
	return exitVerified
}
