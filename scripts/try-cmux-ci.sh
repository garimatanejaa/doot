#!/usr/bin/env bash
# Runs try-cmux.sh with a stand-in cmux and plays the person, so the script and the whole path
# (built program, tool server over stdio, pane, approval page) are checked on every change.
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
dir="$(mktemp -d)"
trap 'jobs -p | xargs -r kill 2> /dev/null || true; rm -rf "$dir"' EXIT
mkdir -p "$dir/fake" "$dir/work"
mkfifo "$dir/pane.in" "$dir/person.in"
exec 3<> "$dir/pane.in" 4<> "$dir/person.in"

# The stand-in runs the pane's command as cmux would, reading keys from a pipe.
cat > "$dir/fake/cmux" <<SH
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "$dir/cmux.log"
if [ "\$1" = new-pane ]; then
  while [ "\$1" != --command ]; do shift; done
  setsid sh -c "\$2" < "$dir/pane.in" > "$dir/pane.log" 2>&1 &
fi
SH
chmod +x "$dir/fake/cmux"
export PATH="$dir/fake:$PATH" CMUX_SURFACE_ID=S-1 CMUX_WORKSPACE_ID=W-1 NO_COLOR=1 DOOT_TRY_DIR="$dir/work"

fail() {
  echo "FAILED: $1"
  for f in try.log cmux.log pane.log work/report.txt work/doot.log work/agent.out work/agent.err; do echo "--- $f"; tail -n 40 "$dir/$f" 2> /dev/null || true; done
  exit 1
}
until_seen() { for _ in $(seq 1 "$3"); do grep -q "$1" "$2" 2> /dev/null && return 0; sleep 1; done; fail "never saw: $1"; }

bash "$repo/scripts/try-cmux.sh" < "$dir/person.in" > "$dir/try.log" 2>&1 &
try=$!
until_seen "Your agent wants to send" "$dir/pane.log" 300
number="$(grep -A1 "Your agent wants to send" "$dir/pane.log" | tail -1 | grep -oE '[0-9]+' | head -1)"
echo "$number send" >&3
until_seen "Waiting for your approval" "$dir/pane.log" 60
number="$(grep -A1 "Waiting for your approval" "$dir/pane.log" | tail -1 | grep -oE '[0-9]+' | head -1)"
echo "$number" >&3
until_seen "browser open http://127.0.0.1:18081/request/" "$dir/cmux.log" 20

page="$(grep -oE 'http://127.0.0.1:18081/request/[^ ]+' "$dir/cmux.log" | tail -1)"
password="$(sed -n 's/^password="\([^"]*\)".*/\1/p' "$repo/scripts/try-cmux.sh")"
csrf="$(curl -fsS -u "owner:$password" "$page" | grep -oE 'name="csrf" value="[^"]+"' | head -1 | cut -d'"' -f4)"
curl -fsS -u "owner:$password" --data-urlencode "csrf=$csrf" --data-urlencode "text=Because it was simpler." "$page/approve" > /dev/null
until_seen "Did the Doot pane open" "$dir/try.log" 60
printf 'y\ny\ny\n' >&4
wait "$try" || fail "the script ended with an error"
echo q >&3

report="$dir/work/report.txt"
cat "$dir/try.log"
! grep -q FAILED "$report" || fail "a cmux command failed"
for want in "pane started: yes" "first question: answered" "second question: waits for you" '2 "state":"answered"'; do
  grep -q "$want" "$report" || fail "the report lacks: $want"
done
for want in "notify --title=Send this to Sam?" "notify --title=You asks about decisions" "notify --title=Sam answered" "set-status doot" "agent message"; do
  grep -q -- "$want" "$dir/cmux.log" || fail "cmux was never told: $want"
done
[ ! -e "$HOME/.doot" ] || fail "the trial wrote to ~/.doot"
echo "The whole path works."
