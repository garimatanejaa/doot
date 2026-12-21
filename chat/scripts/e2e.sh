#!/usr/bin/env bash
# Runs the contract tests against the real Go Doot, not only the demo's stand-in colleague.
# It builds Doot from this checkout, starts it on this machine with the sample notes and the
# preview's stand-in model (no AI key needed), then asks it questions through the chat app's
# own client and approves one on the owner page.
#
#   npm run test:e2e        needs Go; uses ports 8080, 8081 and 9100 on 127.0.0.1
set -euo pipefail

chat="$(cd "$(dirname "$0")/.." && pwd)"
repo="$(cd "$chat/.." && pwd)"
work="$(mktemp -d)"
pids=()
cleanup() {
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  rm -rf "$work"
}
trap cleanup EXIT

(cd "$repo" && go build -o "$work/doot" ./cmd/doot && go build -o "$work/fakemodel" ./deploy/preview/fakemodel)

cp -r "$repo/testdata/notes" "$work/notes"
cat > "$work/topics.yaml" <<YAML
topics:
  - name: project-status
    description: Project status (sample notes)
    folder: $work/notes/status
    mode: auto
  - name: decisions
    description: Decisions (sample notes)
    folder: $work/notes/decisions
    mode: ask
  - name: payroll
    description: Never answered
    folder: $work/notes/status
    mode: never
YAML

"$work/fakemodel" -addr 127.0.0.1:9100 > "$work/fakemodel.log" 2>&1 &
pids+=($!)

export DOOT_TOPICS="$work/topics.yaml" DOOT_DB="$work/doot.db" DOOT_OWNER_NAME="Test Owner"
export DOOT_MODEL_PROVIDER=anthropic ANTHROPIC_API_KEY=stand-in ANTHROPIC_BASE_URL=http://127.0.0.1:9100
DOOT_OWNER_TOKEN="$(openssl rand -base64 32)"
export DOOT_OWNER_TOKEN
token="$("$work/doot" caller add --name "Chat app" --topics project-status,decisions,payroll | sed -n 's/^token: //p')"
[ -n "$token" ] || { echo "could not create a caller"; exit 1; }

"$work/doot" > "$work/doot.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 50); do
  curl -fsS http://127.0.0.1:8080/.well-known/agent-card.json > /dev/null 2>&1 && break
  sleep 0.2
done

cd "$chat"
if ! DOOT_E2E_URL=http://127.0.0.1:8080 DOOT_E2E_TOKEN="$token" \
  DOOT_E2E_OWNER_URL=http://127.0.0.1:8081 DOOT_E2E_OWNER_TOKEN="$DOOT_OWNER_TOKEN" \
  npx vitest run test/contract.test.ts; then
  echo "--- the end of Doot's log"
  tail -n 40 "$work/doot.log"
  exit 1
fi
