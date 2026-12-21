#!/usr/bin/env bash
# Deploys Doot to Fly from your computer, the safe way:
#   1. checks deploy/fly/fly.local.toml and deploy/fly/topics.yaml with check-config.sh
#      (stops here if Doot would refuse to start),
#   2. copies both files into the GitHub secrets FLY_TOML and FLY_TOPICS_YAML
#      (environment "production"), so the automatic deploy from main uses the same
#      settings and they never show in a public log,
#   3. runs fly deploy from this folder, where fly looks for topics.yaml.
#
#   bash deploy/fly/deploy.sh            asks before changing anything
#   bash deploy/fly/deploy.sh --yes      does not ask
#   bash deploy/fly/deploy.sh --no-sync  skips step 2 (no gh needed)
# Any other arguments go to fly deploy, for example --image ghcr.io/you/doot-fly:sha-abc1234.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE"

yes=0
sync=1
pass=()
for a in "$@"; do
  case "$a" in
    --yes) yes=1 ;;
    --no-sync) sync=0 ;;
    *) pass+=("$a") ;;
  esac
done

for f in fly.local.toml topics.yaml; do
  [ -f "$f" ] || { echo "Missing deploy/fly/$f. Run setup.sh first (see docs/DEPLOY-FLY.md)." >&2; exit 1; }
done
fly="$(command -v flyctl || command -v fly || true)"
[ -n "$fly" ] || { echo "Missing flyctl: brew install flyctl" >&2; exit 1; }
if [ "$sync" = 1 ]; then
  command -v gh >/dev/null 2>&1 || { echo "Missing gh (GitHub CLI). Install it, or use --no-sync." >&2; exit 1; }
fi
app="$(python3 -I -c 'import tomllib; print(tomllib.load(open("fly.local.toml", "rb"))["app"])')"

echo "1/3 Checking the settings for $app"
bash "$HERE/check-config.sh" fly.local.toml topics.yaml

if [ "$yes" != 1 ]; then
  echo
  [ "$sync" = 1 ] && echo "Next: update GitHub secrets FLY_TOML and FLY_TOPICS_YAML, then deploy $app." \
                  || echo "Next: deploy $app (the copies on GitHub are left as they are)."
  read -r -p "Go ahead? [y/N] " go
  [ "$go" = "y" ] || { echo "Stopped. Nothing was changed."; exit 1; }
fi

if [ "$sync" = 1 ]; then
  echo "2/3 Updating the copies on GitHub"
  gh secret set FLY_TOML --env production < fly.local.toml
  gh secret set FLY_TOPICS_YAML --env production < topics.yaml
else
  echo "2/3 Skipped: the copies on GitHub were not updated"
fi

echo "3/3 Deploying"
"$fly" deploy -c fly.local.toml -a "$app" --ha=false ${pass[@]+"${pass[@]}"}
