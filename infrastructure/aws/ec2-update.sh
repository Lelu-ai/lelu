#!/bin/bash
# ec2-update.sh — updates Lelu on a server that is already running.
#
# deploy-ec2.sh runs this on the instance through SSM. It gets, as variables:
#   RELEASE                              name for this update's folders
#   ENGINE_URL, PLATFORM_URL, MCP_URL    where to download each bundle
#   ENGINE_SHA, PLATFORM_SHA, MCP_SHA    their SHA-256 checksums
#
# Everything is downloaded and verified before anything running is touched.
# Then, one service at a time: back up, replace, restart, wait until it is
# healthy, and put the old files back if it isn't. Exits non-zero on failure.
# systemd units and their settings are never changed, and nothing is deleted.
set -eu

LELU_DIR="${LELU_DIR:-/opt/lelu}"
new="$LELU_DIR/releases/$RELEASE"
backup="$LELU_DIR/backups/before-$RELEASE"
WAIT_TRIES="${WAIT_TRIES:-20}"

has_unit() { systemctl cat "lelu-$1" >/dev/null 2>&1; }
healthy()  { curl -fsS -m 3 -o /dev/null "http://127.0.0.1:$1/healthz" 2>/dev/null; }
wait_healthy() {
  for _ in $(seq "$WAIT_TRIES"); do
    sleep 2
    if healthy "$1"; then return 0; fi
  done
  return 1
}

fetch() { # name url sha256
  mkdir -p "$new/$1"
  curl -fsSL --retry 3 -o "$new/$1.tar.gz" "$2"
  echo "$3  $new/$1.tar.gz" | sha256sum -c --quiet -
  tar xzf "$new/$1.tar.gz" -C "$new/$1"
}

update() { # name port
  local name=$1 port=$2 live="$LELU_DIR/$1" was_healthy=no
  if ! has_unit "$name"; then
    echo "$name: skipped, this server has no lelu-$name service"
    return 0
  fi
  if healthy "$port"; then was_healthy=yes; fi
  mkdir -p "$backup" "$live"
  cp -a "$live" "$backup/$name"
  # Files are replaced, not overwritten: the running binary can't be written to.
  cp -a --remove-destination "$new/$name/." "$live/"
  systemctl restart "lelu-$name" || true
  if wait_healthy "$port"; then
    echo "$name: updated and healthy"
    return 0
  fi
  if [ "$was_healthy" = no ] && [ "$name" != engine ]; then
    echo "$name: updated, but not healthy. It wasn't before the update either"
    return 0
  fi
  echo "$name: NOT HEALTHY after the update. Its last log lines:"
  journalctl -u "lelu-$name" -n 15 --no-pager -o cat || true
  cp -a --remove-destination "$backup/$name/." "$live/"
  systemctl restart "lelu-$name" || true
  if wait_healthy "$port"; then
    echo "$name: ROLLED BACK, the previous version is running"
  else
    echo "$name: ROLLED BACK, but the previous version is NOT HEALTHY either"
  fi
  return 1
}

fetch engine   "$ENGINE_URL"   "$ENGINE_SHA"
fetch platform "$PLATFORM_URL" "$PLATFORM_SHA"
fetch mcp      "$MCP_URL"      "$MCP_SHA"
chmod 755 "$new/engine/engine" "$new/platform/platform"
if has_unit mcp; then
  (cd "$new/mcp" && npm install --omit=dev --silent)
fi

update engine   8080
update platform 9090
update mcp      3001
echo "policy: $(sha256sum "$LELU_DIR/engine/auth.yaml" | cut -d' ' -f1)"
echo "previous version kept in $backup"
