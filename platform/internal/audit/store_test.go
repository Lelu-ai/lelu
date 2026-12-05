package audit

import (
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func eventCols() []string {
	return []string{"id", "tenant_id", "trace_id", "timestamp", "actor", "action", "resource",
		"confidence_score", "decision", "reason", "downgraded_scope",
		"latency_ms", "engine_version", "policy_version", "created_at"}
}

// A read without a tenant must fail before touching the database, never
// return every tenant's rows.
func TestQueryAndGetByTraceID_RequireTenant(t *testing.T) {
	s := New(nil) // a DB call would panic on the nil *sql.DB
	if _, err := s.Query(QueryFilter{TraceID: "6f1c2a8e-0000-4000-8000-000000000001"}); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("Query without tenant: want ErrTenantRequired, got %v", err)
	}
	if _, err := s.GetByTraceID("", "6f1c2a8e-0000-4000-8000-000000000001"); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("GetByTraceID without tenant: want ErrTenantRequired, got %v", err)
	}
	if _, err := s.GetByTraceID("acme", ""); err == nil {
		t.Fatal("GetByTraceID without trace id: want an error")
	}
}

// GetByTraceID must put the tenant in the WHERE clause, so another tenant's
// trace ID returns nothing.
func TestGetByTraceID_FiltersByTenant(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	trace := "6f1c2a8e-0000-4000-8000-000000000001"
	now := time.Now()

	mock.ExpectQuery(`FROM audit_events WHERE tenant_id = \$1 AND trace_id = \$2 ORDER BY id DESC LIMIT \$3 OFFSET \$4`).
		WithArgs("acme", trace, int64(500), int64(0)).
		WillReturnRows(sqlmock.NewRows(eventCols()).
			AddRow(int64(1), "acme", trace, now, "bot", "read", `{"k":"v"}`, 0.9, "allowed", nil, nil, 1.5, nil, nil, now))

	events, err := s.GetByTraceID("acme", trace)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].TenantID != "acme" || events[0].Resource["k"] != "v" {
		t.Fatalf("unexpected events %+v", events)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
