#!/usr/bin/env bash
# Safe atomic deploy of coopenomics/conveyor (linux/amd64) to international.
# Preserves /home/admin/.kandev/data/kandev.db and rolls back automatically if /health fails.

set -euo pipefail

REPO="${CONVEYOR_REPO:-coopenomics/conveyor}"
TAG="${CONVEYOR_TAG:-latest-main}"
TARGET_DIR="/home/admin/.local/kandev"
HEALTH_URL="http://127.0.0.1:38431/health"
BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"

TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT

echo "[conveyor-deploy] Downloading ${REPO}@${TAG}..."
curl -fsSL "$BASE_URL/conveyor-linux-amd64.tar.gz" -o "$TMPDIR/conveyor-linux-amd64.tar.gz"
curl -fsSL "$BASE_URL/conveyor-linux-amd64.tar.gz.sha256" -o "$TMPDIR/conveyor-linux-amd64.tar.gz.sha256"

echo "[conveyor-deploy] Verifying sha256..."
(cd "$TMPDIR" && sed -i 's|dist/||' conveyor-linux-amd64.tar.gz.sha256 && sha256sum -c conveyor-linux-amd64.tar.gz.sha256)

tar -xzf "$TMPDIR/conveyor-linux-amd64.tar.gz" -C "$TMPDIR"
NEW_BIN="$TMPDIR/conveyor/bin/kandev"
NEW_AGENTCTL="$TMPDIR/conveyor/bin/agentctl"

chmod +x "$NEW_BIN" "$NEW_AGENTCTL"
echo "[conveyor-deploy] New binary version: $("$NEW_BIN" --version)"

# Backup current binaries & manifest
[ -f "$TARGET_DIR/bin/kandev" ] && cp -f "$TARGET_DIR/bin/kandev" "$TARGET_DIR/bin/kandev.prev"
[ -f "$TARGET_DIR/bin/agentctl" ] && cp -f "$TARGET_DIR/bin/agentctl" "$TARGET_DIR/bin/agentctl.prev"
[ -f "$TARGET_DIR/remote-helpers.json" ] && cp -f "$TARGET_DIR/remote-helpers.json" "$TARGET_DIR/remote-helpers.json.prev"

# Atomic swap
install -m 0755 "$NEW_BIN" "$TARGET_DIR/bin/kandev.new"
install -m 0755 "$NEW_AGENTCTL" "$TARGET_DIR/bin/agentctl.new"
install -m 0644 "$TMPDIR/conveyor/remote-helpers.json" "$TARGET_DIR/remote-helpers.json.new"
mv -f "$TARGET_DIR/bin/kandev.new" "$TARGET_DIR/bin/kandev"
mv -f "$TARGET_DIR/bin/agentctl.new" "$TARGET_DIR/bin/agentctl"
mv -f "$TARGET_DIR/remote-helpers.json.new" "$TARGET_DIR/remote-helpers.json"

echo "[conveyor-deploy] Restarting kandev.service..."
sudo systemctl restart kandev.service

for i in $(seq 1 15); do
  if curl -fsS "$HEALTH_URL" >/dev/null 2>&1; then
    echo "[conveyor-deploy] Health check OK after ${i}s: $(curl -sS "$HEALTH_URL")"
    exit 0
  fi
  sleep 1
done

echo "[conveyor-deploy] ERROR: Health check failed! Rolling back to previous binary..." >&2
[ -f "$TARGET_DIR/bin/kandev.prev" ] && mv -f "$TARGET_DIR/bin/kandev.prev" "$TARGET_DIR/bin/kandev"
[ -f "$TARGET_DIR/bin/agentctl.prev" ] && mv -f "$TARGET_DIR/bin/agentctl.prev" "$TARGET_DIR/bin/agentctl"
[ -f "$TARGET_DIR/remote-helpers.json.prev" ] && mv -f "$TARGET_DIR/remote-helpers.json.prev" "$TARGET_DIR/remote-helpers.json"
sudo systemctl restart kandev.service
exit 1
