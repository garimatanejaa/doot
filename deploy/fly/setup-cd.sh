#!/usr/bin/env bash
# One-time setup so GitHub Actions deploys to Fly whenever the main branch changes.
# Run it yourself, from anywhere:  bash deploy/fly/setup-cd.sh
#
# It shows each step and asks first. It needs `gh` (logged in as the repository owner) and
# `fly` (logged in), and the files written by setup.sh: deploy/fly/fly.local.toml and
# deploy/fly/topics.yaml. The Fly token goes straight from Fly into GitHub's secret store;
# it is never printed or written to disk.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
CFG="$HERE/fly.local.toml"
TOPICS="$HERE/topics.yaml"

need() { command -v "$1" >/dev/null 2>&1 || { echo "Missing: $1. $2" >&2; exit 1; }; }
need gh "Install GitHub's tool: brew install gh, then gh auth login"
need fly "Install Fly's tool: brew install flyctl, then fly auth login"
[ -f "$CFG" ] || { echo "Missing $CFG (setup.sh writes it)." >&2; exit 1; }
[ -f "$TOPICS" ] || { echo "Missing $TOPICS." >&2; exit 1; }
fly auth whoami >/dev/null 2>&1 || { echo "Not logged in to Fly. Run: fly auth login" >&2; exit 1; }
gh auth status >/dev/null 2>&1 || { echo "Not logged in to GitHub. Run: gh auth login" >&2; exit 1; }

REPO="$(cd "$HERE" && gh repo view --json nameWithOwner --jq .nameWithOwner)"
APP="$(sed -n 's/^app = "\(.*\)"$/\1/p' "$CFG")"
printf '%s' "$APP" | grep -Eq '^[a-z][a-z0-9-]{2,29}$' || { echo "Could not read the app name from $CFG." >&2; exit 1; }

cat <<MSG
This will set up automatic deploys of the main branch:

  GitHub repository:  $REPO
  Fly app:            $APP

  1. Create a GitHub environment "production" that only the main branch can deploy to.
  2. Create an app-scoped Fly deploy token (this app only, valid one year) and store it as the
     environment secret FLY_API_TOKEN. It is never shown.
  3. Store your settings as environment secrets too, because a public repository's logs are public
     and would show your topics and notes address:
       FLY_TOML         <- $CFG
       FLY_TOPICS_YAML  <- $TOPICS
     and delete the repository variables of the same names that older versions of this script made.
  4. Turn automatic deploys on: repository variable FLY_DEPLOY = on.

MSG
read -r -p "Go ahead? [y/N] " go
[ "$go" = "y" ] || { echo "Stopped. Nothing was changed."; exit 1; }

echo
echo "1. Environment 'production', limited to the main branch..."
gh api -X PUT "repos/$REPO/environments/production" \
  -F "deployment_branch_policy[protected_branches]=false" \
  -F "deployment_branch_policy[custom_branch_policies]=true" >/dev/null
if ! gh api -X POST "repos/$REPO/environments/production/deployment-branch-policies" \
     -f name=main -f type=branch >/dev/null 2>&1; then
  echo "   (the main-only rule may already exist; continuing)"
fi

echo "2. Fly deploy token -> GitHub secret FLY_API_TOKEN..."
TOKEN="$(fly tokens create deploy -a "$APP" -x 8760h)"
case "$TOKEN" in
  "FlyV1 "*) ;;
  *) unset TOKEN; echo "Fly did not return a token in the expected form. Stopped; nothing was stored." >&2; exit 1 ;;
esac
printf '%s' "$TOKEN" | gh secret set FLY_API_TOKEN --env production --repo "$REPO"
unset TOKEN

echo "3. Settings -> GitHub secrets FLY_TOML and FLY_TOPICS_YAML..."
gh secret set FLY_TOML --env production --repo "$REPO" < "$CFG"
gh secret set FLY_TOPICS_YAML --env production --repo "$REPO" < "$TOPICS"
for old in FLY_TOML FLY_TOPICS_YAML; do gh variable delete "$old" --repo "$REPO" >/dev/null 2>&1 || true; done

echo "4. Automatic deploys on..."
gh variable set FLY_DEPLOY --repo "$REPO" --body on

cat <<MSG

Done. From now on, every push to main that passes the tests and image checks deploys to $APP.

  To deploy now without a new commit:  GitHub, Actions, CI, Run workflow, branch main.
  To see what is set:                  gh secret list --env production --repo $REPO ; gh variable list --repo $REPO
  If you change topics or settings:    run this script again so GitHub gets the new copies.
  To pause automatic deploys:          gh variable set FLY_DEPLOY --body off --repo $REPO
  The token expires in a year:         run this script again to replace it.
MSG
