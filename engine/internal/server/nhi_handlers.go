package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/nhi"
)

// ─── NHI Discovery + ISPM ────────────────────────────────────────────────────

func (h *Handler) handleNHIList(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	entries, err := h.nhiInventory.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list NHIs: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nhis":  entries,
		"count": len(entries),
	})
}

func (h *Handler) handleNHIGet(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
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
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleNHITopRisks(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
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
	tenantID := r.URL.Query().Get("tenant_id")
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
	tenantID := r.URL.Query().Get("tenant_id")
	stats, err := h.nhiInventory.Stats(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("stats: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
