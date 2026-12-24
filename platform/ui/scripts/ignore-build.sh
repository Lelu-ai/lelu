#!/usr/bin/env bash
# Vercel's "ignoreCommand": exit 1 builds, exit 0 skips. Runs in platform/ui.
# (A script because vercel.json allows only 256 characters for the command.)
prev="${VERCEL_GIT_PREVIOUS_SHA:-}"

# No previous deployment to compare with, or it is not in this clone: build.
[ -n "$prev" ] && git cat-file -e "$prev^{commit}" 2>/dev/null || exit 1

# A redeploy of the same commit is how a changed environment variable is
# applied: build.
[ "$prev" != "$(git rev-parse HEAD)" ] || exit 1

# Skip only when nothing under platform/ui changed.
git diff --quiet "$prev" HEAD -- . && exit 0
exit 1
