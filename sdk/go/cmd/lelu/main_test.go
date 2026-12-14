package main

import (
	"strings"
	"testing"
)

// An audit limit that is not a positive int is refused before any storage is
// opened: zero and negative values, and values too large for int.
func TestShowAuditLogRejectsInvalidLimit(t *testing.T) {
	t.Setenv("LELU_PLATFORM_URL", "")
	for _, limit := range []string{"0", "-5", "99999999999999999999", "ten"} {
		t.Run(limit, func(t *testing.T) {
			t.Setenv("LELU_AUDIT_LIMIT", limit)
			err := showAuditLog()
			if err == nil || !strings.Contains(err.Error(), "invalid LELU_AUDIT_LIMIT") {
				t.Fatalf("LELU_AUDIT_LIMIT=%q: got %v, want an invalid LELU_AUDIT_LIMIT error", limit, err)
			}
		})
	}
}
