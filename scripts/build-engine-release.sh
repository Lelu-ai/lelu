#!/usr/bin/env bash
# Builds the engine and lelu-cli release binaries into engine/.
#
#   GOOS=darwin CGO_ENABLED=1 scripts/build-engine-release.sh VERSION GOARCH...
set -euo pipefail

version="$1"; shift
cd "$(dirname "$0")/../engine"
ext=""
[ "$GOOS" = "windows" ] && ext=".exe"

for GOARCH in "$@"; do
  export GOARCH
  # One macOS runner builds both architectures, through Apple clang's -arch.
  if [ "$GOOS" = "darwin" ]; then
    case "$GOARCH" in
      amd64) export CC="clang -arch x86_64" ;;
      arm64) export CC="clang -arch arm64" ;;
    esac
  fi
  go build -trimpath \
    -ldflags "-s -w -X github.com/lelu-ai/lelu/engine/internal/server.Version=${version}" \
    -o "lelu-engine-${GOOS}-${GOARCH}${ext}" ./cmd/engine
  # lelu-cli has no SQLite, so it needs no C compiler.
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" \
    -o "lelu-cli-${GOOS}-${GOARCH}${ext}" ./cmd/cli
done
