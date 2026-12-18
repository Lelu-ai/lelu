package audit

import (
	"strings"
	"testing"
)

// #380: the task alignment record is signed, and the redact and hash payload
// modes keep the digest of the user's request but not its text.

const alignedRequestText = "list the open issues in acme/secret-project"

func alignmentEvents() []Event {
	return []Event{{
		Actor: "bot", Action: "list_issues", Decision: "allowed",
		Reason: "auto-approved: task-aligned",
		TaskAlignment: &TaskAlignment{
			Mode: "task_aligned", Rule: "issue-reads", Judge: "lexical-v1",
			Aligned: true, AutoApproved: true,
			Grounded:              []string{"action", "args.repo"},
			OriginalRequestSHA256: "abc123",
			OriginalRequestBytes:  len(alignedRequestText),
			OriginalRequest:       alignedRequestText,
		},
	}}
}

func TestTaskAlignment_SignedAndTamperEvident(t *testing.T) {
	keys := KeySet{"kid-1": &testKey(t).PublicKey}
	_, out := writeMode(t, "full", alignmentEvents())
	if out[0].TaskAlignment == nil || !out[0].TaskAlignment.AutoApproved || out[0].TaskAlignment.OriginalRequest != alignedRequestText {
		t.Fatalf("task alignment not stored: %+v", out[0].TaskAlignment)
	}
	if rep := VerifyLog(out, keys, VerifyOptions{}); rep.FailureCount != 0 {
		t.Fatalf("chain does not verify: %+v", rep)
	}
	out[0].TaskAlignment.AutoApproved = false
	if rep := VerifyLog(out, keys, VerifyOptions{}); rep.FirstInvalidIndex != 0 {
		t.Fatalf("edited task_alignment not detected: %+v", rep)
	}
}

func TestTaskAlignment_PayloadModesDropRequestText(t *testing.T) {
	keys := KeySet{"kid-1": &testKey(t).PublicKey}
	for _, mode := range []string{"redact", "hash"} {
		t.Run(mode, func(t *testing.T) {
			in := alignmentEvents()
			raw, out := writeMode(t, mode, in)
			if strings.Contains(string(raw), "secret-project") {
				t.Fatalf("%s mode kept the request text:\n%s", mode, raw)
			}
			ta := out[0].TaskAlignment
			if ta == nil || ta.OriginalRequestSHA256 != "abc123" || !ta.AutoApproved {
				t.Fatalf("%s mode lost the record: %+v", mode, ta)
			}
			if in[0].TaskAlignment.OriginalRequest != alignedRequestText {
				t.Fatal("payload policy modified the caller's record")
			}
			if rep := VerifyLog(out, keys, VerifyOptions{}); rep.FailureCount != 0 {
				t.Fatalf("chain does not verify: %+v", rep)
			}
		})
	}
}
