#!/usr/bin/env bash
# Compresses the engine binaries in DIR and writes DIR/SHA256SUMS.txt for them.
# The macOS binaries are published separately from the others, so the lines
# release TAG already lists for files not in DIR are kept.
#
#   scripts/engine-checksums.sh DIR TAG     (needs gh, GH_TOKEN and GH_REPO)
set -euo pipefail

cd "$1"
tag="$2"

# lelu-mcp downloads the .gz when SHA256SUMS.txt lists it; install.sh and
# older lelu-mcp versions use the uncompressed file. -n leaves the name and
# timestamp out, so the same binary always gzips to the same bytes.
for f in lelu-engine-*; do gzip -9 -k -n "$f"; done

# No release yet is fine. A checksums file that is listed but can't be
# downloaded is not: publishing without its lines would break its files.
published="$(mktemp)"
if ! assets="$(gh release view "$tag" --json assets --jq '.assets[].name' 2>&1)"; then
  if [ "$assets" != "release not found" ]; then echo "error: could not read release $tag: $assets" >&2; exit 1; fi
  assets=""
fi
if grep -qxF SHA256SUMS.txt <<<"$assets"; then
  gh release download "$tag" --pattern SHA256SUMS.txt --output "$published" --clobber
fi

new="$(mktemp)"
sha256sum lelu-engine-* lelu-cli-* > "$new"
awk 'NR == FNR { mine[$2] = 1; next } !($2 in mine)' "$new" "$published" | cat - "$new" | sort -k2 > SHA256SUMS.txt
rm -f "$published" "$new"
cat SHA256SUMS.txt
