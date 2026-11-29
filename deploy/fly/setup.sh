#!/usr/bin/env bash
# Guided first-time setup of Doot on Fly.io. Run it yourself:  bash deploy/fly/setup.sh
#
# It asks a few questions, writes deploy/fly/fly.local.toml (git ignores it), then runs
# these commands in order and shows each one before it runs:
#   fly apps create  /  fly volumes create  /  fly secrets import --stage  /  fly deploy
# Secrets are typed silently, sent to Fly on standard input (never on a command line),
# and never written to disk. Read docs/DEPLOY-FLY.md first.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE"

need() { command -v "$1" >/dev/null 2>&1 || { echo "Missing: $1. $2" >&2; exit 1; }; }
need fly "Install Fly's tool:  brew install flyctl   (other systems: https://fly.io/docs/flyctl/install/)"
need python3 "Install Python 3."
need openssl "Install openssl."

if ! fly auth whoami >/dev/null 2>&1; then
  echo "You are not logged in to Fly. Run:  fly auth login   then run this script again." >&2
  exit 1
fi
if [ ! -f topics.yaml ]; then
  cp topics.example.yaml topics.yaml
  echo "I created deploy/fly/topics.yaml from the example. Edit it (topic names, folders, modes)"
  echo "to match your notes repository, then run this script again."
  exit 1
fi

echo "Logged in to Fly as: $(fly auth whoami)"
echo

read -r -p "App name (lowercase letters, digits, dashes; must be unique on Fly), e.g. doot-yourname: " APP
if ! printf '%s' "$APP" | grep -Eq '^[a-z][a-z0-9-]{2,29}$'; then
  echo "Use 3 to 30 characters: lowercase letters, digits and dashes, starting with a letter." >&2; exit 1
fi
read -r -p "Region code [sin] (run 'fly platform regions' to list): " REGION
REGION="${REGION:-sin}"
printf '%s' "$REGION" | grep -Eq '^[a-z]{3}$' || { echo "A region code is three letters, like sin." >&2; exit 1; }

read -r -p "Your name, shown in every answer label: " OWNER_NAME
if [ -z "$OWNER_NAME" ] || [ "${#OWNER_NAME}" -gt 64 ] || printf '%s' "$OWNER_NAME" | grep -q '[[:cntrl:]]'; then
  echo "The name must be 1 to 64 characters, on one line." >&2; exit 1
fi

read -r -p "Model provider, anthropic or gemini [anthropic]: " PROVIDER
PROVIDER="${PROVIDER:-anthropic}"
case "$PROVIDER" in
  anthropic) KEYVAR=ANTHROPIC_API_KEY ;;
  gemini)
    KEYVAR=GEMINI_API_KEY
    echo "Note: on Google's free Gemini tier, what is sent may be used to improve Google products and reviewed by people. Use sample notes only, or a paid key."
    ;;
  *) echo "Choose anthropic or gemini." >&2; exit 1 ;;
esac

read -r -p "Notes repository URL (https://github.com/you/notes.git): " NOTES_REPO
case "$NOTES_REPO" in
  https://*) ;;
  *) echo "Use an https:// URL." >&2; exit 1 ;;
esac
case "$NOTES_REPO" in
  *@*) echo "Leave credentials out of the URL; the token is asked for next." >&2; exit 1 ;;
esac
read -r -p "Notes branch [main]: " NOTES_BRANCH
NOTES_BRANCH="${NOTES_BRANCH:-main}"
printf '%s' "$NOTES_BRANCH" | grep -Eq '^[A-Za-z0-9._/-]{1,100}$' || { echo "That is not a valid branch name." >&2; exit 1; }

read -r -s -p "Read-only token for the notes repository (Enter to skip if the repo is public): " NOTES_GIT_TOKEN
echo
read -r -s -p "Paste your $KEYVAR (nothing will show): " KEY
echo
if [ "${#KEY}" -lt 20 ]; then echo "That is too short to be a key." >&2; exit 1; fi

OWNER_TOKEN="$(openssl rand -base64 32)"
PUBLIC_URL="https://$APP.fly.dev"
CFG="$HERE/fly.local.toml"

# Fill the template. Values travel in the environment (not on a command line) and are
# written as safe TOML strings. No secret goes through this step.
APP="$APP" REGION="$REGION" PUBLIC_URL="$PUBLIC_URL" OWNER_NAME="$OWNER_NAME" PROVIDER="$PROVIDER" \
NOTES_REPO="$NOTES_REPO" NOTES_BRANCH="$NOTES_BRANCH" OUT="$CFG" python3 -I - <<'PY'
import json, os
text = open("fly.toml", encoding="utf-8").read()
for key in ["APP", "REGION", "PUBLIC_URL", "OWNER_NAME", "PROVIDER", "NOTES_REPO", "NOTES_BRANCH"]:
    text = text.replace('"__%s__"' % key, json.dumps(os.environ[key]))
open(os.environ["OUT"], "w", encoding="utf-8").write(text)
PY
echo
echo "Wrote $CFG"

echo
echo "About to run, for app '$APP' in region '$REGION':"
echo "  fly apps create $APP"
echo "  fly volumes create doot_data --size 1 --region $REGION --yes -a $APP"
echo "  fly secrets import --stage -a $APP        (reads DOOT_OWNER_TOKEN, $KEYVAR${NOTES_GIT_TOKEN:+, NOTES_GIT_TOKEN} from standard input)"
echo "  fly deploy -c $CFG -a $APP --ha=false"
echo
echo "Fly's free plan covers about \$5 of use a month with a card on file; this app should cost about \$3. See docs/DEPLOY-FLY.md."
read -r -p "Go ahead? [y/N] " go
[ "$go" = "y" ] || { echo "Stopped. Nothing was created."; exit 1; }

fly apps create "$APP"
fly volumes create doot_data --size 1 --region "$REGION" --yes -a "$APP"

{
  printf 'DOOT_OWNER_TOKEN=%s\n' "$OWNER_TOKEN"
  printf '%s=%s\n' "$KEYVAR" "$KEY"
  if [ -n "$NOTES_GIT_TOKEN" ]; then printf 'NOTES_GIT_TOKEN=%s\n' "$NOTES_GIT_TOKEN"; fi
} | fly secrets import --stage -a "$APP"

fly deploy -c "$CFG" -a "$APP" --ha=false

cat <<MSG

Doot is deployed.

  Public address (give this to your colleague):  $PUBLIC_URL
  Agent card:                                    $PUBLIC_URL/.well-known/agent-card.json

  Owner page (private): run this in a terminal and leave it open, then open http://127.0.0.1:8081
      fly proxy 8081:8081 -a $APP
  Owner login:      user  owner
  Owner password:   $OWNER_TOKEN
  ^ Save that password in a password manager now. It is not stored anywhere else, and you will
    not be shown it again. (To change it later, see docs/DEPLOY-FLY.md.)

  Next: add your colleague, then check the logs:
      fly ssh console -a $APP -C "doot-admin caller add --name 'Colleague' --topics project-status"
      fly logs -a $APP
MSG
