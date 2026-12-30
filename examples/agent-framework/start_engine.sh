#!/usr/bin/env bash
#
# Start a local Lelu engine on :8088 with this example's policy.
#
#   ./start_engine.sh
#
# Downloads the released engine binary for your OS (checksum-verified, cached
# in ~/.lelu/bin), runs it on SQLite in a temporary directory, and stops it on
# Ctrl+C. Set LELU_ENGINE_BIN to use a binary you already have.
#
# Development settings only: fixed, public API and reviewer keys, and
# self-reported confidence accepted. Don't expose this engine.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
VERSION="${LELU_ENGINE_VERSION:-0.4.17}"
PORT="${PORT:-8088}"
KEY="${LELU_API_KEY:-lelu-dev-key}"
# A separate secret for the human reviewer. The agent's API key can't approve
# its own reviews.
REVIEWER_KEY="${LELU_REVIEWER_KEY:-lelu-dev-reviewer-key}"

if [ -n "${LELU_ENGINE_BIN:-}" ]; then
  BIN="$LELU_ENGINE_BIN"
else
  case "$(uname -s)" in
    Linux) OS=linux ;;
    Darwin) OS=darwin ;;
    *) echo "Unsupported OS $(uname -s). On Windows, download lelu-engine-windows-amd64.exe from the release page and set LELU_ENGINE_BIN." >&2; exit 1 ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    arm64|aarch64) ARCH=arm64 ;;
    *) echo "Unsupported CPU $(uname -m)" >&2; exit 1 ;;
  esac
  ASSET="lelu-engine-${OS}-${ARCH}"
  CACHE="${LELU_HOME:-$HOME/.lelu}/bin"
  BIN="$CACHE/${ASSET}-v${VERSION}"
  if [ ! -x "$BIN" ]; then
    URL="https://github.com/lelu-ai/lelu/releases/download/engine-v${VERSION}"
    echo "→ Downloading Lelu engine v${VERSION} (${OS}/${ARCH})…"
    mkdir -p "$CACHE"
    DL="$(mktemp -d)"
    fetch() { # <url> <file>
      if command -v curl >/dev/null; then curl -fsSL -o "$2" "$1"
      elif command -v wget >/dev/null; then wget -q -O "$2" "$1"
      else echo "Need curl or wget to download the engine." >&2; exit 1; fi
    }
    fetch "$URL/$ASSET" "$DL/$ASSET"
    fetch "$URL/SHA256SUMS.txt" "$DL/SHA256SUMS.txt"
    EXPECTED="$(awk -v f="$ASSET" '$2 == f || $2 == "*"f {print $1}' "$DL/SHA256SUMS.txt")"
    if command -v sha256sum >/dev/null; then ACTUAL="$(sha256sum "$DL/$ASSET" | awk '{print $1}')"
    else ACTUAL="$(shasum -a 256 "$DL/$ASSET" | awk '{print $1}')"; fi
    if [ -z "$EXPECTED" ] || [ "$EXPECTED" != "$ACTUAL" ]; then
      echo "Checksum mismatch for $ASSET; not running it." >&2; rm -rf "$DL"; exit 1
    fi
    chmod +x "$DL/$ASSET" && mv "$DL/$ASSET" "$BIN" && rm -rf "$DL"
  fi
fi

DATA="$(mktemp -d)"
trap 'rm -rf "$DATA"' EXIT

echo "→ Lelu engine on http://localhost:${PORT} (policy: policy.yaml). Ctrl+C to stop."
POLICY_PATH="$HERE/policy.yaml" \
DATABASE_PATH="$DATA/lelu.db" \
LELU_RSA_KEY_PATH="$DATA/signing.pem" \
API_KEY="$KEY" \
LELU_REVIEWER_KEYS="reviewer:${REVIEWER_KEY}" \
JWT_SIGNING_KEY="dev-only-$(date +%s)-$RANDOM" \
CONFIDENCE_ALLOW_UNVERIFIED="true" \
LISTEN_ADDR=":${PORT}" \
BEHAVIORAL_ANALYTICS_ENABLED="false" \
"$BIN"
