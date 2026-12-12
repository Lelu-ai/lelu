package server

import (
	"encoding/json"
	"net/http"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// ─── Output Scanning (indirect injection defense) ─────────────────────────────

type scanOutputRequest struct {
	Output   string            `json:"output"`
	Actor    string            `json:"actor,omitempty"`
	Action   string            `json:"action,omitempty"`
	Resource map[string]string `json:"resource,omitempty"`
}

type scanOutputResponse struct {
	Safe     bool    `json:"safe"`
	Detected bool    `json:"detected"`
	Pattern  string  `json:"pattern,omitempty"`
	Source   string  `json:"source,omitempty"`
	Method   string  `json:"method,omitempty"`
	Score    float64 `json:"score,omitempty"`
}

func (h *Handler) handleScanOutput(w http.ResponseWriter, r *http.Request) {
	var req scanOutputRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Output == "" {
		writeError(w, http.StatusBadRequest, "output is required")
		return
	}
	result := injection.Detect(req.Output, req.Resource)
	writeJSON(w, http.StatusOK, scanOutputResponse{
		Safe:     !result.Detected,
		Detected: result.Detected,
		Pattern:  result.Pattern,
		Source:   result.Source,
		Method:   result.Method,
		Score:    result.Score,
	})
}
