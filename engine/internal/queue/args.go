package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/lelu-ai/lelu/engine/internal/exactjson"
)

// The review item's copy of the call arguments.
//
// A reviewer approves an effect, and the fingerprint binds the approval to
// the exact payload, but a fingerprint is a hash: a reviewer who sees only
// actor, action and resource cannot tell a mail to one customer from a mail
// to the whole customer list when the two differ only in args. So the item
// stores the args the fingerprint was computed over, subject to two limits:
//
//   - Size. Args whose JSON exceeds MaxReviewArgsBytes are stored as a
//     preview (valid JSON, long strings cut, long arrays and objects
//     shortened) with ArgsTruncated set and ArgsBytes giving the full size.
//     The fingerprint still covers the full args, so the item stays
//     approvable; every rendering says the view is partial.
//   - Privacy. Under LELU_AUDIT_PAYLOAD_MODE=redact or hash the server sets
//     an ArgsPrivacy: values of keys on the redact list and secret shapes are
//     replaced in the stored copy (ArgsRedacted), and the copy is dropped
//     once the item is resolved or expired (ArgsCleared), since from then on
//     only the audit log needs it and the audit log follows its own mode.

// MaxReviewArgsBytes caps the JSON size of the args stored on a review item.
const MaxReviewArgsBytes = 64 << 10

// TruncatedMarker prefixes every value the preview shortened or replaced.
const TruncatedMarker = "[truncated"

// MCPToolRef identifies the pinned MCP tool definition a review binds.
type MCPToolRef struct {
	Server string `json:"server"`
	Name   string `json:"name"`
	Hash   string `json:"hash"`
}

// ArgsPrivacy controls the review item's copy of the call arguments. The
// zero value keeps the full args for the item's whole life (full mode).
type ArgsPrivacy struct {
	// Redact returns a redacted copy of args and whether any value was
	// replaced. It must not modify args. Nil keeps args as they are.
	Redact func(args map[string]any) (map[string]any, bool)
	// ClearOnResolve drops the args copy once the item is approved, denied
	// or expired.
	ClearOnResolve bool
}

// SetArgsPrivacy installs p for items enqueued from now on, and for
// clearing args when items resolve. Items already resolved or expired in
// the in-memory/SQLite store are cleared now when p.ClearOnResolve is set;
// on Redis they are cleared as they are read (see Get).
func (q *Queue) SetArgsPrivacy(p ArgsPrivacy) {
	q.privacy.Store(&p)
	if q.inmem != nil {
		q.inmem.setClearOnResolve(p.ClearOnResolve)
	}
}

func (q *Queue) argsPrivacy() ArgsPrivacy {
	if p := q.privacy.Load(); p != nil {
		return *p
	}
	return ArgsPrivacy{}
}

// prepareArgs replaces req.Args with the copy the item stores: a deep copy
// (so later changes to the caller's map do not reach the item), redacted
// under a privacy mode, then capped at MaxReviewArgsBytes.
func prepareArgs(req *ReviewRequest, p ArgsPrivacy) {
	req.ArgsTruncated, req.ArgsBytes, req.ArgsRedacted, req.ArgsCleared = false, 0, false, false
	req.ArgsExact = ""
	if req.Args == nil {
		return
	}
	full, err := json.Marshal(req.Args)
	if err != nil {
		// Unencodable args (NaN, channels) cannot come from a decoded JSON
		// request. Store a marker rather than nothing, so the reviewer
		// sees that there were args.
		req.Args = map[string]any{"_lelu_preview": fmt.Sprintf("%s: args could not be encoded: %v]", TruncatedMarker, err)}
		req.ArgsTruncated = true
		return
	}
	// UseNumber: the copy re-encodes to exactly the bytes the fingerprint
	// was computed over, whatever the numbers were.
	var cp map[string]any
	dec := json.NewDecoder(bytes.NewReader(full))
	dec.UseNumber()
	if err := dec.Decode(&cp); err != nil {
		req.Args = map[string]any{"_lelu_preview": TruncatedMarker + ": args could not be copied]"}
		req.ArgsTruncated = true
		return
	}
	if p.Redact != nil {
		cp, req.ArgsRedacted = p.Redact(cp)
	}
	preview, truncated := PreviewArgs(cp, MaxReviewArgsBytes)
	req.Args = preview
	if exactjson.HasInexact(preview) {
		if b, err := json.Marshal(preview); err == nil {
			req.ArgsExact = string(b)
		}
	}
	if truncated {
		req.ArgsTruncated = true
		req.ArgsBytes = len(full)
	}
}

// clearResolvedArgs drops the args copy from a resolved or expired item
// when the privacy mode asks for it. Reports whether anything changed.
func clearResolvedArgs(req *ReviewRequest, drop bool) bool {
	if !drop || req.Args == nil || req.expiredIfStale() == StatusPending {
		return false
	}
	req.Args, req.ArgsExact = nil, ""
	req.ArgsCleared = true
	return true
}

// PreviewArgs returns args unchanged when their JSON fits in limit bytes,
// and otherwise a smaller copy that is still a valid JSON object and fits:
// long strings are cut, long arrays and objects keep their first entries,
// and deep nesting is replaced, each with a "[truncated …]" marker saying
// what was removed. The second result reports whether anything was cut.
func PreviewArgs(args map[string]any, limit int) (map[string]any, bool) {
	if args == nil {
		return nil, false
	}
	if b, err := json.Marshal(args); err == nil && len(b) <= limit {
		return args, false
	}
	// Shrink the budgets until the preview fits. Each round at least halves
	// one budget, so this ends after a few dozen rounds at most.
	b := previewBudget{str: 4096, items: 256, depth: 16}
	for {
		v, _ := b.value(args, 0).(map[string]any)
		if out, err := json.Marshal(v); err == nil && len(out) <= limit {
			return v, true
		}
		if !b.shrink() {
			break
		}
	}
	return map[string]any{"_lelu_preview": fmt.Sprintf("%s: %d top-level keys, too large to preview]", TruncatedMarker, len(args))}, true
}

type previewBudget struct{ str, items, depth int }

func (b *previewBudget) shrink() bool {
	switch {
	case b.str > 64:
		b.str /= 2
	case b.items > 8:
		b.items /= 2
	case b.depth > 2:
		b.depth /= 2
	case b.str > 16:
		b.str /= 2
	case b.items > 1:
		b.items /= 2
	default:
		return false
	}
	return true
}

func (b previewBudget) value(v any, depth int) any {
	switch t := v.(type) {
	case map[string]any:
		if depth >= b.depth {
			return fmt.Sprintf("%s: object with %d keys]", TruncatedMarker, len(t))
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// Capacity is only a hint: the truncation marker, when there is one,
		// grows the map rather than being reserved with arithmetic on b.items.
		out := make(map[string]any, min(len(keys), b.items))
		for i, k := range keys {
			if i >= b.items {
				out["_lelu_truncated_keys"] = fmt.Sprintf("%s: %d more keys]", TruncatedMarker, len(keys)-i)
				break
			}
			out[b.key(k)] = b.value(t[k], depth+1)
		}
		return out
	case []any:
		if depth >= b.depth {
			return fmt.Sprintf("%s: array of %d items]", TruncatedMarker, len(t))
		}
		n := min(len(t), b.items)
		out := make([]any, 0, n) // the truncation marker, if any, grows it by one
		for _, c := range t[:n] {
			out = append(out, b.value(c, depth+1))
		}
		if len(t) > n {
			out = append(out, fmt.Sprintf("%s: %d more items]", TruncatedMarker, len(t)-n))
		}
		return out
	case string:
		return b.str2(t)
	default:
		return v
	}
}

// key shortens an over-long object key the same way as a string value, so a
// single enormous key cannot defeat the cap.
func (b previewBudget) key(k string) string {
	if len(k) <= b.str {
		return k
	}
	return b.str2(k)
}

func (b previewBudget) str2(s string) string {
	if len(s) <= b.str {
		return s
	}
	cut := b.str
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s %s: %d of %d bytes shown]", s[:cut], TruncatedMarker, cut, len(s))
}

// ─── Clearing args on resolution ─────────────────────────────────────────────

func (s *inMemoryStore) setClearOnResolve(drop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearArgs = drop
	if !drop {
		return
	}
	for _, r := range s.items {
		prev := *r
		if clearResolvedArgs(r, true) {
			if err := s.persist(r); err != nil {
				*r = prev
			}
		}
	}
}

// clearArgsOnRead drops args from an item read from Redis that resolved or
// expired while they were still stored, and rewrites the stored copy. The
// returned item is cleared either way; the rewrite is best effort and is
// skipped when another operation holds the item lock (the next read retries).
// It never waits for the lock, because Get is also called with it held.
func (q *Queue) clearArgsOnRead(ctx context.Context, req *ReviewRequest) {
	if !clearResolvedArgs(req, q.argsPrivacy().ClearOnResolve) {
		return
	}
	key := ItemLockKey + req.ID
	token := uuid.NewString()
	won, err := q.rdb.SetNX(ctx, key, token, 5*time.Second).Result()
	if err != nil || !won {
		return
	}
	defer func() {
		if v, err := q.rdb.Get(context.Background(), key).Result(); err == nil && v == token {
			_ = q.rdb.Del(context.Background(), key).Err()
		}
	}()
	raw, err := q.rdb.Get(ctx, PendingKey+req.ID).Result()
	if err != nil {
		return
	}
	var cur ReviewRequest
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return
	}
	if clearResolvedArgs(&cur, true) {
		_ = q.putRedisItem(ctx, &cur)
	}
}
