#!/usr/bin/env bash
# Vercel Ignored Build Step for platform/ui.
#
# Vercel convention:
#   exit 0 -> skip / cancel the build
#   exit 1 -> proceed with the build
#
# Skips builds for:
#   1. Pull requests from forks (VERCEL_GIT_REPO_OWNER != Lelu-ai).
#   2. Commits that do not modify any files under platform/ui/.
set -euo pipefail

# 1. Skip fork PR deployments.
if [[ -n "${VERCEL_GIT_REPO_OWNER:-}" ]]; then
  owner_lower="$(printf '%s' "$VERCEL_GIT_REPO_OWNER" | tr '[:upper:]' '[:lower:]')"
  if [[ "$owner_lower" != "lelu-ai" ]]; then
    echo "Skipping Vercel build: fork repository ($VERCEL_GIT_REPO_OWNER)"
    exit 0
  fi
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

# 2. Pick a base commit to diff against.
BASE_REF=""
if [[ -n "${VERCEL_GIT_PREVIOUS_SHA:-}" ]] && git -C "$UI_DIR" cat-file -e "${VERCEL_GIT_PREVIOUS_SHA}^{commit}" 2>/dev/null; then
  BASE_REF="$VERCEL_GIT_PREVIOUS_SHA"
elif git -C "$UI_DIR" rev-parse --verify HEAD^ >/dev/null 2>&1; then
  BASE_REF="HEAD^"
else
  echo "Proceeding with Vercel build: no parent commit available to diff"
  exit 1
fi

# 3. Skip if nothing under platform/ui/ changed.
set +e
git -C "$UI_DIR" diff --quiet "$BASE_REF" HEAD -- "$UI_DIR"
diff_status=$?
set -e

if [[ "$diff_status" -eq 0 ]]; then
  echo "Skipping Vercel build: no changes under platform/ui ($BASE_REF..HEAD)"
  exit 0
fi

echo "Proceeding with Vercel build: changes detected under platform/ui ($BASE_REF..HEAD)"
exit 1
