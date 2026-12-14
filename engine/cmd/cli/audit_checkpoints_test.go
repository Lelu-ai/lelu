package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// checkpointFixture writes a signed 10-event log, its checkpoints (every 4
// events, plus the final one at Close) and the JWKS to a temp dir.
type checkpointFixture struct {
	dir, log, cps, jwks string
	lines               []string
	key                 *rsa.PrivateKey
	kid                 string
}

func newCheckpointFixture(t *testing.T) checkpointFixture {
	t.Helper()
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	kid, _ := audit.DeriveKeyID(&key.PublicKey)
	f := checkpointFixture{dir: dir, log: filepath.Join(dir, "audit.jsonl"), cps: filepath.Join(dir, "checkpoints.jsonl"),
		jwks: filepath.Join(dir, "jwks.json"), key: key, kid: kid}

	logBuf, cpBuf := &bytes.Buffer{}, &bytes.Buffer{}
	w := audit.New(audit.Config{BatchSize: 100, FlushEvery: time.Hour, Sink: logBuf,
		CheckpointSinks: []audit.CheckpointSink{audit.CheckpointLineSink{W: cpBuf}}, CheckpointEvery: 4})
	w.SetSigner(key, kid)
	for i := 0; i < 10; i++ {
		w.Log(audit.Event{TenantID: "t", Actor: "billing-agent", Action: "refund_payment", Decision: "denied", Reason: "over limit"})
	}
	w.Close()
	f.lines = strings.Split(strings.TrimSpace(logBuf.String()), "\n")

	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
	}}})
	write(t, f.jwks, string(jwks))
	write(t, f.log, logBuf.String())
	write(t, f.cps, cpBuf.String())
	return f
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// resignTail rewrites lines from index from on with the engine's own key, as
// someone holding the key would.
func (f checkpointFixture) resignTail(t *testing.T, lines []string, from int, edit func(*audit.Event)) []string {
	t.Helper()
	out := append([]string(nil), lines...)
	var prev string
	if from > 0 {
		var e audit.Event
		_ = json.Unmarshal([]byte(out[from-1]), &e)
		d, _ := audit.EventDigest(e)
		prev = base64.RawURLEncoding.EncodeToString(d[:])
	}
	buf := &bytes.Buffer{}
	for i := from; i < len(out); i++ {
		var e audit.Event
		if err := json.Unmarshal([]byte(out[i]), &e); err != nil {
			t.Fatal(err)
		}
		if i == from && edit != nil {
			edit(&e)
		}
		// Re-sign through a writer seeded at prev, so the test uses only the
		// package's public API.
		state := filepath.Join(t.TempDir(), "s.json")
		write(t, state, `{"chain_hash":"`+prev+`","next_seq":`+strconv.FormatUint(e.Seq-1, 10)+`}`)
		buf.Reset()
		w := audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: buf, StatePath: state})
		w.SetSigner(f.key, f.kid)
		e.PrevHash, e.Signature, e.KeyID = "", "", ""
		w.Log(e)
		w.Close()
		out[i] = strings.TrimSpace(buf.String())
		var ne audit.Event
		_ = json.Unmarshal([]byte(out[i]), &ne)
		d, _ := audit.EventDigest(ne)
		prev = base64.RawURLEncoding.EncodeToString(d[:])
	}
	return out
}

func TestAuditVerify_Checkpoints(t *testing.T) {
	f := newCheckpointFixture(t)

	code, out, errOut := runVerify(t, f.log, "--jwks", f.jwks, "--checkpoints", f.cps)
	if code != exitVerified {
		t.Fatalf("valid log: exit %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{"Checkpoints: OK, 3 checked", "Last proven event: seq 10 (tree size 10); 0 event(s) after it"} {
		if !strings.Contains(out, want) {
			t.Errorf("valid log: output lacks %q:\n%s", want, out)
		}
	}

	truncated := filepath.Join(f.dir, "truncated.jsonl")
	write(t, truncated, strings.Join(f.lines[:6], "\n")+"\n")
	code, out, _ = runVerify(t, truncated, "--jwks", f.jwks, "--checkpoints", f.cps)
	if code != exitFailed || !strings.Contains(out, "TRUNCATED") || !strings.Contains(out, "Last proven event: seq 4") || !strings.Contains(out, "Result: FAILED") {
		t.Fatalf("truncated log: exit %d\n%s", code, out)
	}

	// Edit seq 6 and re-sign everything after it with the engine's key. The
	// chain alone cannot tell; the checkpoints can.
	rewritten := filepath.Join(f.dir, "rewritten.jsonl")
	write(t, rewritten, strings.Join(f.resignTail(t, f.lines, 5, func(e *audit.Event) { e.Decision = "allowed" }), "\n")+"\n")
	if code, out, _ := runVerify(t, rewritten, "--jwks", f.jwks, "--high-water", "10"); code != exitVerified {
		t.Fatalf("precondition: re-signed log passes without checkpoints: exit %d\n%s", code, out)
	}
	code, out, _ = runVerify(t, rewritten, "--jwks", f.jwks, "--checkpoints", f.cps, "--json")
	if code != exitFailed {
		t.Fatalf("rewritten log: exit %d\n%s", code, out)
	}
	var rep struct {
		Verified bool                   `json:"verified"`
		CP       audit.CheckpointReport `json:"checkpoint_report"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Verified || rep.CP.Failed != 2 || rep.CP.LastProvenSeq != 4 || rep.CP.Results[1].Status != audit.CheckpointRewritten ||
		rep.CP.Results[1].ChangedAfterSeq != 4 || rep.CP.Results[1].ChangedThroughSeq != 8 {
		t.Fatalf("rewritten log report: %+v", rep)
	}

	if code, _, errOut := runVerify(t, f.log, "--no-signatures", "--checkpoints", f.cps); code != exitUsage {
		t.Fatalf("--checkpoints with --no-signatures: exit %d %s", code, errOut)
	}
}

func TestAuditProveAndVerifyProof(t *testing.T) {
	f := newCheckpointFixture(t)
	proof := filepath.Join(f.dir, "proof.json")
	var out, errOut bytes.Buffer
	if code := runAudit([]string{"prove", f.log, "--seq", "3", "--checkpoints", f.cps, "--jwks", f.jwks, "--out", proof}, &out, &errOut); code != exitVerified {
		t.Fatalf("prove: exit %d %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "seq 3 is leaf 2 of 10") {
		t.Fatalf("prove picked the newest checkpoint? %s", errOut.String())
	}

	verify := func(args ...string) (int, string) {
		var o, e bytes.Buffer
		code := runAudit(append([]string{"verify-proof"}, args...), &o, &e)
		return code, o.String() + e.String()
	}
	if code, s := verify(proof, "--jwks", f.jwks, "--checkpoints", f.cps); code != exitVerified || !strings.Contains(s, "Proof: VERIFIED") || !strings.Contains(s, "leaf 2 of 10") {
		t.Fatalf("verify-proof: exit %d\n%s", code, s)
	}

	// An older checkpoint, chosen with --tree-size.
	out.Reset()
	errOut.Reset()
	if code := runAudit([]string{"prove", f.log, "--seq", "3", "--checkpoints", f.cps, "--tree-size", "4"}, &out, &errOut); code != exitVerified {
		t.Fatalf("prove --tree-size: exit %d %s", code, errOut.String())
	}
	old := filepath.Join(f.dir, "old.json")
	write(t, old, out.String())
	if code, s := verify(old, "--jwks", f.jwks); code != exitVerified || !strings.Contains(s, "leaf 2 of 4") {
		t.Fatalf("verify-proof old: exit %d\n%s", code, s)
	}

	// A proof whose event was edited does not verify.
	var p map[string]any
	b, _ := os.ReadFile(proof)
	_ = json.Unmarshal(b, &p)
	p["event"].(map[string]any)["decision"] = "allowed"
	b, _ = json.Marshal(p)
	edited := filepath.Join(f.dir, "edited.json")
	write(t, edited, string(b))
	if code, s := verify(edited, "--jwks", f.jwks); code != exitFailed || !strings.Contains(s, "Proof: FAILED") {
		t.Fatalf("edited proof: exit %d\n%s", code, s)
	}

	// The proof's checkpoint must be one the verifier holds.
	others := filepath.Join(f.dir, "others.jsonl")
	cpLines := strings.Split(strings.TrimSpace(mustRead(t, f.cps)), "\n")
	write(t, others, cpLines[0]+"\n")
	if code, s := verify(proof, "--jwks", f.jwks, "--checkpoints", others); code != exitFailed || !strings.Contains(s, "not among the checkpoints") {
		t.Fatalf("unknown checkpoint: exit %d\n%s", code, s)
	}

	// No proof from a log that no longer matches.
	rewritten := filepath.Join(f.dir, "rewritten.jsonl")
	write(t, rewritten, strings.Join(f.resignTail(t, f.lines, 1, func(e *audit.Event) { e.Reason = "x" }), "\n")+"\n")
	out.Reset()
	errOut.Reset()
	if code := runAudit([]string{"prove", rewritten, "--seq", "3", "--checkpoints", f.cps}, &out, &errOut); code != exitFailed {
		t.Fatalf("prove on rewritten log: exit %d", code)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
