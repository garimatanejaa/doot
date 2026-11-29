#!/bin/sh
# Tests sync.sh against a throwaway local git repository.
# Run it yourself:  sh deploy/notes-sync/test-sync.sh
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
fail() { echo "FAIL: $1" >&2; exit 1; }

mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1"; }
epoch() { date -u -j -f "%Y-%m-%d %H:%M:%S" "$1" +%s 2>/dev/null || date -u -d "$1" +%s; }

git init -q -b main "$T/src"
cd "$T/src"
git config user.email t@example.com
git config user.name t
mkdir -p status
echo "old note" > status/old.md
echo "other"    > status/other.md
echo "ignored"  > status/image.png
git add -A
GIT_AUTHOR_DATE="2026-01-10T09:00:00Z" GIT_COMMITTER_DATE="2026-01-10T09:00:00Z" git commit -q -m one

run() { NOTES_REPO="file://$T/src" NOTES_DIR="$T/dest" SYNC_ONCE=1 sh "$HERE/sync.sh"; }

# 1. the first sync clones and restores commit dates
run
[ -f "$T/dest/status/old.md" ] || fail "note was not cloned"
want="$(epoch '2026-01-10 09:00:00')"
[ "$(mtime "$T/dest/status/old.md")" = "$want" ] || fail "mtime of old.md is not its commit date"

# 2. a later commit changes one file; only that file gets the newer date
echo "new text" > status/other.md
GIT_AUTHOR_DATE="2026-03-05T12:30:00Z" GIT_COMMITTER_DATE="2026-03-05T12:30:00Z" git commit -q -am two
run
want2="$(epoch '2026-03-05 12:30:00')"
[ "$(mtime "$T/dest/status/other.md")" = "$want2" ] || fail "mtime of other.md is not the new commit date"
[ "$(mtime "$T/dest/status/old.md")" = "$want" ] || fail "mtime of untouched old.md changed"
grep -q "new text" "$T/dest/status/other.md" || fail "update was not pulled"

# 3. local edits in the synced copy are discarded (it is a read-only mirror)
echo "tampered" > "$T/dest/status/old.md"
echo "stray" > "$T/dest/stray.md"
run
grep -q "old note" "$T/dest/status/old.md" || fail "a local edit survived"
[ ! -e "$T/dest/stray.md" ] || fail "a stray file survived"

# 4. bad settings are refused
if NOTES_REPO="https://user:secret@example.com/x.git" NOTES_DIR="$T/d2" SYNC_ONCE=1 sh "$HERE/sync.sh" 2>/dev/null; then fail "credentials in the URL were accepted"; fi
if NOTES_REPO="git@github.com:x/y.git" NOTES_DIR="$T/d3" SYNC_ONCE=1 sh "$HERE/sync.sh" 2>/dev/null; then fail "an ssh URL was accepted"; fi
if NOTES_REPO="file://$T/src" SYNC_INTERVAL=5 NOTES_DIR="$T/d4" SYNC_ONCE=1 sh "$HERE/sync.sh" 2>/dev/null; then fail "a tiny interval was accepted"; fi
if NOTES_REPO="file://$T/src" SYNC_INTERVAL=abc NOTES_DIR="$T/d5" SYNC_ONCE=1 sh "$HERE/sync.sh" 2>/dev/null; then fail "a non-numeric interval was accepted"; fi

# 5. a failing source keeps the last copy
mv "$T/src" "$T/src.gone"
if run 2>/dev/null; then fail "sync of a missing repository succeeded"; fi
[ -f "$T/dest/status/old.md" ] || fail "the last copy was lost"

# 6. loop mode: a failure is reported as a failure, never as "notes synced"
out="$(NOTES_REPO="file://$T/no-such-repo" NOTES_DIR="$T/d6" SYNC_LOOPS=1 sh "$HERE/sync.sh" 2>&1)" && fail "loop mode exited 0 after a failed clone"
case "$out" in *"notes synced"*) fail "a failed clone was reported as synced: $out" ;; esac
case "$out" in *"notes sync failed"*) ;; *) fail "a failed clone was not reported: $out" ;; esac

# 7. loop mode: success names the commit
git init -q -b main "$T/src2"
( cd "$T/src2" && git config user.email t@example.com && git config user.name t && echo hi > a.md && git add -A && git commit -q -m x )
out="$(NOTES_REPO="file://$T/src2" NOTES_DIR="$T/d7" SYNC_LOOPS=1 sh "$HERE/sync.sh" 2>&1)" || fail "loop mode failed on a good repository: $out"
case "$out" in *"notes synced at "[0-9a-f]*) ;; *) fail "success did not name a commit: $out" ;; esac

echo "ok: notes-sync"
