package server

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// ─── Policy Management ────────────────────────────────────────────────────────

func (h *Handler) handlePolicyGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"digest":      h.eval.PolicyDigest(),
		"policy_path": h.policyPath,
		"source":      "engine",
	})
}

func (h *Handler) handlePolicyValidate(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out := map[string]any{
		"valid":  true,
		"digest": probe.PolicyDigest(),
	}
	if warnings := probe.PolicyWarnings(); len(warnings) > 0 {
		out["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handlePolicyPut(w http.ResponseWriter, r *http.Request) {
	// Policy is one shared Rego file for the whole engine process — there is
	// no per-tenant policy to scope this to, so only the operator's static
	// admin credential may touch it, in every auth mode. The previous check
	// only ran `if h.apiKey != ""`, which meant it silently did nothing in
	// PLATFORM_URL mode: any account-bound lelu_sk_ key, from any customer,
	// could overwrite the global policy for every tenant on the engine. See
	// Nate Howard's review.
	principal, ok := principalFromContext(r.Context())
	if !ok || principal.EffectiveClass() != ClassAdmin {
		writeError(w, http.StatusForbidden, "policy mutation requires the admin API key")
		return
	}

	// PUT takes a YAML policy. With a Cedar policy active it would be stored
	// over the .cedar file, or loaded and then ignored (#376).
	if h.eval.PolicyFormat() == "cedar" {
		writeError(w, http.StatusConflict, "the engine is running a Cedar policy (POLICY_PATH ends in .cedar); PUT /v1/policy takes YAML only. Change the .cedar file through your deployment pipeline and restart the engine.")
		return
	}

	// Optimistic concurrency — If-Match must equal active digest when provided.
	if im := r.Header.Get("If-Match"); im != "" && im != h.eval.PolicyDigest() {
		writeError(w, http.StatusPreconditionFailed, "policy changed since last read; GET /v1/policy for the current digest and retry")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}

	h.policyMu.Lock()
	defer h.policyMu.Unlock()

	// Validate into a throwaway evaluator — never touch the live one on error.
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Persist first (atomic rename). If the write fails, the live policy is
	// untouched and the new policy won't survive a restart if we were to swap it.
	if h.policyPath != "" {
		if !h.policyWritable {
			// Reported up front rather than as a filesystem error after the
			// fact. The stock compose mounts the policy directory read-only,
			// so this endpoint could never succeed there — an operator
			// deserves to be told that's a deployment choice, not a
			// transient failure.
			writeError(w, http.StatusNotImplemented,
				"policy updates are disabled in this deployment: the policy directory is mounted read-only. Mount it writable, or manage policy through your deployment pipeline.")
			return
		}
		if err := atomicWritePolicy(h.policyPath, body); err != nil {
			// Deliberately does not echo err: it names the internal temp path.
			log.Printf("policy persist failed for %s: %v", h.policyPath, err)
			writeError(w, http.StatusInsufficientStorage, "persist failed; policy unchanged")
			return
		}
	}

	// Swap — cannot fail: identical bytes were just parsed successfully.
	prev := h.eval.PolicyDigest()
	_ = h.eval.LoadPolicyBytes(body)
	for _, warning := range h.eval.PolicyWarnings() {
		log.Printf("policy warning: %s", warning)
	}

	h.audit.Log(audit.Event{
		Actor:     principal.AuditActor(),
		Action:    "policy:update",
		Origin:    audit.OriginEngine,
		Decision:  "allowed",
		Reason:    fmt.Sprintf("replaced %s → %s", shortDigest(prev), shortDigest(h.eval.PolicyDigest())),
		TraceID:   audit.NewTraceID(),
		Timestamp: time.Now().UTC(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"digest":          h.eval.PolicyDigest(),
		"previous_digest": prev,
		"loaded_at":       time.Now().UTC().Format(time.RFC3339),
	})
}

// atomicWritePolicy writes data to path using a temp-file + rename to avoid
// partial writes. Creates parent directories if needed.
func atomicWritePolicy(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".policy-*.yaml.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	tmp.Close()
	return os.Rename(name, path)
}

func shortDigest(d string) string {
	if len(d) > 8 {
		return d[:8]
	}
	return d
}
