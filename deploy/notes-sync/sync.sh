#!/bin/sh
# Keeps /notes/repo in step with a git repository, read-only: it only ever clones,
# fetches and resets, and has no way to push. Runs forever, or once with SYNC_ONCE=1.
#
# After every sync it sets each note's modified time to the date of its last commit,
# so the dates Doot shows on answers are real edit dates, not the time of the checkout.
set -eu

: "${NOTES_REPO:?NOTES_REPO is not set}"
BRANCH="${NOTES_BRANCH:-main}"
DEST="${NOTES_DIR:-/notes/repo}"
INTERVAL="${SYNC_INTERVAL:-300}"
export GIT_TERMINAL_PROMPT=0 TZ=UTC

case "$NOTES_REPO" in
  https://*|file://*) ;;
  *) echo "NOTES_REPO must be an https:// URL" >&2; exit 1 ;;
esac
case "$NOTES_REPO" in
  *@*) echo "NOTES_REPO must not contain credentials; put a token in NOTES_GIT_TOKEN" >&2; exit 1 ;;
esac
case "$INTERVAL" in
  ''|*[!0-9]*) echo "SYNC_INTERVAL must be a number of seconds" >&2; exit 1 ;;
esac
if [ "$INTERVAL" -lt 30 ]; then echo "SYNC_INTERVAL must be at least 30" >&2; exit 1; fi

# The token is handed to git through a credential helper that reads the environment,
# so it is never on a command line, in the URL, in git's config, or in a log.
git_auth() {
  if [ -n "${NOTES_GIT_TOKEN:-}" ]; then
    git -c "credential.helper=!f() { echo username=x-access-token; echo password=\$NOTES_GIT_TOKEN; }; f" -c core.quotepath=off "$@"
  else
    git -c core.quotepath=off "$@"
  fi
}

restore_dates() {
  files="$(git -C "$DEST" -c core.quotepath=off ls-files)" || return 1
  printf '%s\n' "$files" | while IFS= read -r f; do
    case "$f" in
      *.md|*.txt)
        ts="$(git -C "$DEST" log -1 --format=%cd --date=format-local:%Y%m%d%H%M.%S -- "$f")" || continue
        if [ -n "$ts" ]; then touch -t "$ts" "$DEST/$f"; fi
        ;;
    esac
  done
}

# Every step reports failure explicitly with "|| return 1". The loop below calls this
# inside an `if`, where the shell's own exit-on-error is switched off, so without these
# a failed clone would fall through and still be reported as "notes synced".
sync_once() {
  if [ ! -d "$DEST/.git" ]; then
    mkdir -p "$DEST" || return 1
    git_auth clone --quiet --branch "$BRANCH" "$NOTES_REPO" "$DEST" || return 1
  else
    git_auth -C "$DEST" fetch --quiet origin "$BRANCH" || return 1
    git -C "$DEST" reset --hard --quiet "origin/$BRANCH" || return 1
    git -C "$DEST" clean -fdq || return 1
  fi
  restore_dates || return 1
}

if [ "${SYNC_ONCE:-}" = "1" ]; then
  sync_once
  exit 0
fi

# SYNC_LOOPS=n stops after n rounds (used by the tests); the exit status is that of the last round.
rounds=0
last=0
while true; do
  if sync_once; then
    last=0
    echo "notes synced at $(git -C "$DEST" rev-parse --short HEAD)"
  else
    last=1
    echo "notes sync failed; keeping the last copy" >&2
  fi
  rounds=$((rounds + 1))
  if [ -n "${SYNC_LOOPS:-}" ] && [ "$rounds" -ge "$SYNC_LOOPS" ]; then exit "$last"; fi
  sleep "$INTERVAL"
done
