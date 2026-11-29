#!/usr/bin/env bash
# Backs up Doot's database (callers and the audit trail) to a dated .tgz file.
# Run from anywhere:  bash deploy/backup.sh [destination-folder]
# It stops the service for a moment so the copy is consistent, then starts it again.
set -euo pipefail
cd "$(dirname "$0")"
DEST="${1:-.}"
STAMP="$(date -u +%Y%m%d-%H%M%S)"
mkdir -p "$DEST"
DEST="$(cd "$DEST" && pwd)"
FILE="$DEST/doot-data-$STAMP.tgz"

docker compose stop doot
trap 'docker compose start doot' EXIT
docker run --rm -v doot-data:/data:ro -v "$DEST":/backup alpine \
  tar czf "/backup/doot-data-$STAMP.tgz" -C /data .
chmod 600 "$FILE"
echo "Wrote $FILE (it contains questions and answers; keep it private)."
