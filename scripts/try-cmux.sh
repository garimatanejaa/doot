#!/usr/bin/env bash
# Tries Doot inside cmux, without a colleague and without an AI key. Run it in a cmux terminal:
#
#   bash scripts/try-cmux.sh
#
# It starts a real Doot on this computer with the sample notes and a stand-in model, opens the
# Doot pane, and lets you play both sides of one question. Everything lives in a temporary
# folder that is removed at the end. It does not touch ~/.doot or your Claude Code settings.
#
# It ends with a short report of every cmux command Doot ran and whether cmux accepted it.
set -uo pipefail # no -e: a step that fails is a finding, not a reason to stop

repo="$(cd "$(dirname "$0")/.." && pwd)"
public=18080 owner=18081 model=19100
password="doot-trial-password-0123456789abcdef" # for this trial only
pids=""

say() { printf '%s\n' "$*"; }
stop() { say "$*"; exit 1; }

[ -n "${CMUX_SURFACE_ID:-}${CMUX_WORKSPACE_ID:-}" ] || stop "This is not a cmux terminal. Open cmux and run it there."
real="$(command -v cmux || true)"
[ -n "$real" ] || real="${CMUX_BUNDLED_CLI_PATH:-}"
[ -x "$real" ] || stop "The cmux command was not found."
command -v go > /dev/null || stop "This needs Go. Install it with: brew install go"
for port in $public $owner $model; do
  curl -s -o /dev/null "http://127.0.0.1:$port/" && stop "Port $port is in use. Close what uses it and try again."
done

work="${DOOT_TRY_DIR:-$(mktemp -d)}"
report="$work/report.txt"
cleanup() {
  for p in $pids; do kill "$p" 2> /dev/null; done
  "$real" clear-status doot > /dev/null 2>&1
  [ -n "${DOOT_TRY_DIR:-}" ] || rm -rf "$work"
}
trap cleanup EXIT
mkdir -p "$work/bin"

say "Building Doot. The first time can take a few minutes."
(cd "$repo" && go build -o "$work/doot" ./cmd/doot && go build -o "$work/fakemodel" ./deploy/preview/fakemodel) || stop "The build failed."

# A cmux in front of the real one: it passes everything on and writes down the result.
printf '%s' "$real" > "$work/real"
cat > "$work/bin/cmux" <<'SH'
#!/usr/bin/env bash
here="$(cd "$(dirname "$0")/.." && pwd)"
shown="$(printf '%s ' "$@" | cut -c1-100)"
if [ "${1:-} ${2:-}" = "agent message" ]; then
  # Not sent: it would wait for the next agent you start in this terminal.
  set -- agent message --help
fi
args=() last=""
for a in "$@"; do
  # The pane starts in a fresh shell, so it is told to use this cmux too.
  if [ "$last" = "--command" ]; then a="env 'PATH=$PATH' $a"; fi
  args+=("$a")
  last="$a"
done
out="$("$(cat "$here/real")" "${args[@]}" 2>&1)"
code=$?
if [ $code = 0 ]; then result="ok"; else result="FAILED ($code) $(printf '%s' "$out" | tr '\n' ' ' | cut -c1-300)"; fi
printf '%s\n    %s\n' "$shown" "$result" >> "$here/report.txt"
printf '%s\n' "$out"
exit $code
SH
# Claude Code is left alone: this one says it already has the tools.
cat > "$work/bin/claude" <<SH
#!/bin/sh
printf 'doot:\n  Command: $work/doot\n  Args: ask-mcp\n'
SH
chmod +x "$work/bin/cmux" "$work/bin/claude"
export PATH="$work/bin:$PATH" DOOT_HOME="$work/home"

{
  say "cmux: $("$real" version 2>&1 | head -1)"
  say "system: $(uname -sm) $(sw_vers -productVersion 2> /dev/null)"
} > "$report"

# Sam's Doot, on this computer. You are about to be Sam as well.
cp -r "$repo/testdata/notes" "$work/notes"
cat > "$work/topics.yaml" <<YAML
topics:
  - name: project-status
    description: How the project is going (sample notes)
    folder: $work/notes/status
    mode: auto
  - name: decisions
    description: Why things were decided (sample notes)
    folder: $work/notes/decisions
    mode: ask
YAML
"$work/fakemodel" -addr "127.0.0.1:$model" > "$work/fakemodel.log" 2>&1 &
pids="$pids $!"
sams() { # runs Doot with Sam's settings
  env DOOT_TOPICS="$work/topics.yaml" DOOT_DB="$work/doot.db" DOOT_OWNER_NAME="Sam" DOOT_OWNER_TOKEN="$password" \
    DOOT_ADDR="127.0.0.1:$public" DOOT_OWNER_ADDR="127.0.0.1:$owner" DOOT_PUBLIC_URL="http://127.0.0.1:$public" \
    DOOT_MODEL_PROVIDER=anthropic ANTHROPIC_API_KEY=stand-in ANTHROPIC_BASE_URL="http://127.0.0.1:$model" "$work/doot" "$@"
}
key="$("$work/doot" colleague key | sed -n 's/^Your public key: //p')"
caller="$(sams caller add --name "You" --topics project-status,decisions --public-key "$key" | sed -n 's/^caller added: \([^ ]*\).*/\1/p')"
[ -n "$caller" ] || stop "Could not register you with the sample Doot."
sams > "$work/doot.log" 2>&1 &
pids="$pids $!"
for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$public/.well-known/agent-card.json" > /dev/null 2>&1 && break
  sleep 0.2
done
"$work/doot" colleague add sam --name "Sam" --url "http://127.0.0.1:$public" --caller "$caller" || { tail -20 "$work/doot.log"; stop "Could not add the sample colleague."; }

say ""
DOOT_OWNER_TOKEN="$password" "$work/doot" cmux --owner "http://127.0.0.1:$owner" || stop "Setup failed."
opened=no
for _ in $(seq 1 60); do
  [ -f "$DOOT_HOME/pane" ] && opened=yes && break
  sleep 0.5
done
say "pane started: $opened" >> "$report"
if [ $opened = no ]; then
  say "The pane did not open."
  cat "$report"
  exit 1
fi

# The agent's side: what Claude Code would send to the Doot tools.
call() { printf '{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":"%s","arguments":%s}}\n' "$1" "$2" "$3"; }
{
  printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"try-cmux","version":"1"}}}'
  printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  sleep 1
  call 2 ask_colleague '{"colleague":"sam","topic":"project-status","question":"How is the project going?"}'
  sleep 6
  call 3 ask_colleague '{"colleague":"sam","topic":"decisions","question":"Why was this decided?"}'
  sleep 3
} | "$work/doot" ask-mcp > "$work/agent.out" 2> "$work/agent.err"
grep '"id":2' "$work/agent.out" | grep -q "DOOT ANSWER LABEL" && first=answered || first="NOT ANSWERED"
grep '"id":3' "$work/agent.out" | grep -q "Not sent yet" && second="waits for you" || second="DID NOT WAIT"
say "agent's first question: $first" >> "$report"
say "agent's second question: $second" >> "$report"

waitfor() { # until no question has state $1, for up to ten minutes
  for _ in $(seq 1 600); do
    grep -lq "\"state\":\"$1\"" "$DOOT_HOME"/asks/*.json 2> /dev/null || return 0
    sleep 1
  done
  return 1
}
say ""
say "1. Look at the Doot pane. Under \"Your agent wants to send\", type the number and the word send,"
say "   such as: 2 send"
waitfor held || say "(gave up waiting)" >> "$report"
say ""
say "2. Now you are Sam. The question shows up in the pane under \"Waiting for your approval\"."
say "   Type its number. A page opens beside the terminal."
say "   User name: owner"
say "   Password:  $password"
say "   Open the question, then press \"Approve and send\"."
waitfor sending
waitfor waiting || say "(gave up waiting)" >> "$report"
end="$(grep -ho '"state":"[a-z]*"' "$DOOT_HOME"/asks/*.json | sort | uniq -c | tr '\n' ' ')"
say "questions at the end: $end" >> "$report"
sleep 7 # one more look by the pane, for its last alert

say ""
ask() { printf '%s (y/n) ' "$2"; read -r yn; say "$1: $yn" >> "$report"; }
ask "pane is in the Dock" "Did the Doot pane open on the right?"
ask "alerts seen" "Did cmux show alerts?"
ask "page beside the terminal" "Did the approval page open beside the terminal?"

say ""
say "---------------- report ----------------"
cat "$report"
say "----------------------------------------"
say "Type q in the Doot pane to close it. The sample Doot has stopped and its files are removed."
