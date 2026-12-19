#!/usr/bin/env bash
# Runs the processor's end-to-end test against a real Lelu engine built from
# this repository. Usage, from integrations/agentgateway:
#   scripts/e2e.sh [path-to-engine-binary]
# Without an argument the engine is built into a temporary directory.
set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'kill "${engine_pid:-}" 2>/dev/null || true; rm -rf "$work"' EXIT

engine="${1:-}"
if [[ -z "$engine" ]]; then
  (cd "$here/../../engine" && go build -o "$work/engine" ./cmd/engine)
  engine="$work/engine"
fi

cat > "$work/policy.yaml" <<'POLICY'
version: "1.0"
rules:
  - id: deny-delete
    match: "delete_*"
    decision: deny
    reason: "no deletes"
  - id: review-push
    match: "git_push"
    decision: human_review
  - id: allow-read
    match: "read_*"
    decision: allow
POLICY

port="${LELU_E2E_PORT:-18971}"
api_key="e2e-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
reviewer_key="rev-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"

CONFIDENCE_ALLOW_UNVERIFIED=true \
CONFIDENCE_MISSING_MODE=review \
JWT_SIGNING_KEY="$(head -c 24 /dev/urandom | base64)" \
VAULT_KEY="$(head -c 32 /dev/urandom | base64)" \
LELU_REVIEWER_KEYS="human:$reviewer_key" \
LISTEN_ADDR="127.0.0.1:$port" \
POLICY_PATH="$work/policy.yaml" \
API_KEY="$api_key" \
DATABASE_PATH="$work/lelu.db" \
LELU_RSA_KEY_PATH="$work/signing.key.pem" \
BEHAVIORAL_ANALYTICS_ENABLED=false \
  "$engine" > "$work/engine.log" 2>&1 &
engine_pid=$!

for _ in $(seq 1 100); do
  curl -sf "http://127.0.0.1:$port/healthz" > /dev/null && break
  sleep 0.1
done
if ! curl -sf "http://127.0.0.1:$port/healthz" > /dev/null; then
  echo "the engine did not start:" >&2
  cat "$work/engine.log" >&2
  exit 1
fi

cd "$here"
LELU_E2E_ENGINE_URL="http://127.0.0.1:$port" \
LELU_E2E_API_KEY="$api_key" \
LELU_E2E_REVIEWER_KEY="$reviewer_key" \
  go test -count=1 -run TestAgainstEngine -v ./internal/processor/
