package shadow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

const (
	// announceEvery is how often one unregistered agent is announced. Every
	// call it makes still counts in shadow_agents and has its own decision
	// record; repeating the finding on each of them only doubled the audit log
	// and sent an alert per call (#418).
	announceEvery = 24 * time.Hour

	// maxAnnounced caps the findings remembered. The caller picks the actor
	// name, so without a cap it could grow memory without bound.
	maxAnnounced = 10000
)

// Detector orchestrates shadow detection: fingerprinting, registry diff, and reporting.
type Detector struct {
	mu       sync.RWMutex
	registry map[string]bool
	reporter *Reporter
	db       *sql.DB

	announceMu sync.Mutex
	announced  map[[sha256.Size]byte]time.Time // tenant and fingerprint → last announced
	nextSweep  time.Time                       // when the oldest entry of a full map lapses
}

// New returns a Detector backed by an in-memory registry (used in tests).
func New(registry map[string]bool, reporter *Reporter) *Detector {
	if reporter == nil {
		reporter = NewReporter(nil)
	}
	return &Detector{
		registry: registry,
		reporter: reporter,
	}
}

// NewWithDB returns a Detector that loads its approved-agent registry from db
// and persists new shadow findings back to db.
func NewWithDB(db *sql.DB) (*Detector, error) {
	if err := initSchema(context.Background(), db); err != nil {
		return nil, fmt.Errorf("shadow: init schema: %w", err)
	}
	s := &store{db: db}
	registry, err := s.loadApproved(context.Background())
	if err != nil {
		return nil, fmt.Errorf("shadow: load registry: %w", err)
	}
	return &Detector{
		registry: registry,
		reporter: NewReporter(db),
		db:       db,
	}, nil
}

// RefreshRegistry reloads the approved-agent set from db. Call periodically
// so newly approved agents are recognised without a restart.
func (d *Detector) RefreshRegistry(ctx context.Context) error {
	if d.db == nil {
		return nil
	}
	s := &store{db: d.db}
	registry, err := s.loadApproved(ctx)
	if err != nil {
		return fmt.Errorf("shadow: refresh registry: %w", err)
	}
	d.mu.Lock()
	d.registry = registry
	d.mu.Unlock()
	return nil
}

// DetectionResult holds the outcome of a single shadow-detection check.
type DetectionResult struct {
	Fingerprint string
	IsShadow    bool
	Reason      string
	// Announce is true when this finding should be logged and alerted on: the
	// first call from an unregistered agent in a tenant since the engine
	// started, then at most once per announceEvery.
	Announce bool
}

// Detect computes a fingerprint for req, checks whether it appears in the
// approved registry, and — if it does not — persists the finding via the
// reporter for later human review.
//
// Keys consulted in req: user_agent, api_key_prefix, actor (for fingerprint);
// tenant_id, endpoint (stored in the DB record).
func (d *Detector) Detect(req map[string]interface{}) (*DetectionResult, error) {
	fp := Fingerprint(req)

	d.mu.RLock()
	registered := IsRegistered(fp, d.registry)
	d.mu.RUnlock()

	result := &DetectionResult{
		Fingerprint: fp,
		IsShadow:    !registered,
	}

	if !registered {
		result.Reason = fmt.Sprintf("unregistered fingerprint: %s", fp)
		if err := d.reporter.Report(fp, req); err != nil {
			return result, fmt.Errorf("report shadow: %w", err)
		}
		tenantID, _ := req["tenant_id"].(string)
		result.Announce = d.shouldAnnounce(tenantID, fp, time.Now())
	} else {
		result.Reason = "fingerprint registered"
	}

	return result, nil
}

// shouldAnnounce reports whether a finding is due to be announced, and records
// that it was. When the cap is reached and nothing has lapsed, it answers true
// without remembering the finding: a caller that invents actor names gets more
// log lines, never silence.
func (d *Detector) shouldAnnounce(tenantID, fingerprint string, now time.Time) bool {
	key := sha256.Sum256([]byte(tenantID + "\x00" + fingerprint))
	d.announceMu.Lock()
	defer d.announceMu.Unlock()
	if last, ok := d.announced[key]; ok && now.Sub(last) < announceEvery {
		return false
	}
	if d.announced == nil {
		d.announced = make(map[[sha256.Size]byte]time.Time)
	}
	if _, known := d.announced[key]; !known && len(d.announced) >= maxAnnounced {
		// Nothing can lapse before nextSweep, so a full map isn't scanned on
		// every call.
		if now.Before(d.nextSweep) {
			return true
		}
		oldest := now
		for k, t := range d.announced {
			if now.Sub(t) >= announceEvery {
				delete(d.announced, k)
			} else if t.Before(oldest) {
				oldest = t
			}
		}
		d.nextSweep = oldest.Add(announceEvery)
		if len(d.announced) >= maxAnnounced {
			return true
		}
	}
	d.announced[key] = now
	return true
}
