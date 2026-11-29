#!/bin/sh
# Starts as root only to prepare the volume, then runs the notes sync and Doot as the
# unprivileged user 65532. If either one stops, the container stops and Fly restarts it.
set -eu

UID_GID=65532:65532
export NOTES_DIR="${NOTES_DIR:-/data/notes/repo}"

# A volume must be mounted at /data, or the database and notes vanish on every restart.
if ! grep -q ' /data ' /proc/mounts 2>/dev/null; then
  echo "WARNING: nothing is mounted at /data; the database will not survive a restart" >&2
fi

# Fly mounts new volumes owned by root.
mkdir -p "$(dirname "$NOTES_DIR")"
chown -R "$UID_GID" /data
# A file injected by fly.toml may not be readable by the service user.
chmod 644 /config/topics.yaml 2>/dev/null || true

# 1. Keep the notes in step with the git repository (read-only), as the service user.
su-exec "$UID_GID" /sync.sh &
SYNC_PID=$!

# Doot refuses to start without its notes folders, so wait for the first sync.
waited=0
while [ ! -d "$NOTES_DIR/.git" ]; do
  if ! kill -0 "$SYNC_PID" 2>/dev/null; then
    echo "the notes sync stopped before its first sync finished; check NOTES_REPO and NOTES_GIT_TOKEN" >&2
    exit 1
  fi
  waited=$((waited + 1))
  if [ "$waited" -gt 180 ]; then
    echo "the first notes sync took longer than 3 minutes" >&2
    exit 1
  fi
  sleep 1
done

# 2. Doot, as the service user.
su-exec "$UID_GID" /doot &
DOOT_PID=$!

# Pass Fly's stop signal on, so Doot shuts down cleanly.
trap 'kill -TERM "$DOOT_PID" "$SYNC_PID" 2>/dev/null || true' TERM INT

while kill -0 "$SYNC_PID" 2>/dev/null && kill -0 "$DOOT_PID" 2>/dev/null; do
  sleep 1
done

kill -TERM "$DOOT_PID" "$SYNC_PID" 2>/dev/null || true
status=0
wait "$DOOT_PID" 2>/dev/null || status=$?
exit "$status"
