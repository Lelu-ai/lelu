package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/nhi"
)

const maxInventoryReportBytes = 512 * 1024 // 512 KiB

// ─── NHI Discovery + ISPM ────────────────────────────────────────────────────

// nhiTenant returns the tenant an inventory request covers. Only the operator
// may name one, or leave it empty for all; anyone else gets their own account.
// The routes are admin-only (route_auth.go); this keeps the handlers safe on
// their own. When ok is false the response has been written.
func nhiTenant(w http.ResponseWriter, r *http.Request) (tenantID string, ok bool) {
	p, ok := principalFromContext(r.Context())
	if !ok || (!p.IsStaticAdminKey && p.UserID == "") {
		writeError(w, http.StatusForbidden, "unauthorized")
		return "", false
	}
	if p.IsStaticAdminKey {
		return r.URL.Query().Get("tenant_id"), true
	}
	return p.UserID, true
}

func (h *Handler) handleNHIList(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID, ok := nhiTenant(w, r)
	if !ok {
		return
	}
	entries, err := h.nhiInventory.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list NHIs: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nhis":    entries,
		"count":   len(entries),
		"by_host": nhi.HostCounts(entries),
	})
}

func (h *Handler) handleNHIReport(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID, ok := nhiTenant(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxInventoryReportBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var report nhi.LocalToolReport
	if err := dec.Decode(&report); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "inventory report payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid inventory report: %v", err))
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid inventory report: unexpected trailing data")
		return
	}

	summary, err := h.nhiInventory.UpsertLocalTools(r.Context(), tenantID, &report)
	if err != nil {
		if errors.Is(err, nhi.ErrInvalidReport) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("upsert local inventory: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *Handler) handleNHIGet(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	id := r.PathValue("id")
	entry, err := h.nhiInventory.Get(r.Context(), id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("NHI %q not found", id))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	// Same answer as for an unknown ID, so IDs can't be probed.
	if !principalMayActAs(principal, entry.TenantID) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("NHI %q not found", id))
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleNHITopRisks(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID, ok := nhiTenant(w, r)
	if !ok {
		return
	}
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	entries, err := h.nhiInventory.TopRisks(r.Context(), tenantID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("top risks: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"top_risks": entries,
		"count":     len(entries),
	})
}

func (h *Handler) handleNHIScan(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID, ok := nhiTenant(w, r)
	if !ok {
		return
	}
	result, err := h.nhiInventory.Scan(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("scan: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleNHIStats(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID, ok := nhiTenant(w, r)
	if !ok {
		return
	}
	stats, err := h.nhiInventory.Stats(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("stats: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
