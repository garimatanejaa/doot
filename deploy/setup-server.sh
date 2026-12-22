#!/usr/bin/env bash
# Sets Doot up on a Linux server, such as a free Oracle Cloud machine. Run it on the server:
#
#   git clone https://github.com/garimatanejaa/doot && bash doot/deploy/setup-server.sh
#
# It installs Docker if it is missing, asks for your settings, writes deploy/.env (only you can
# read it), makes one topic for each folder in your notes, starts Doot with Tailscale, and fills
# in Doot's public address by itself. Running it again keeps your settings and fixes what is left.
#
# Each answer can also be given as an environment variable of the same name, for scripts.
# Step-by-step guide: docs/DEPLOY-ORACLE.md. What runs, and how to look after it: docs/DEPLOY.md.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
cd "$here"
env_file="$here/.env"
placeholder="https://doot.pending.invalid"

say() { printf '%s\n' "$*"; }
stop() {
  printf '\nStopped: %s\n' "$1" >&2
  [ -z "${2:-}" ] || printf '%s\n' "$2" >&2
  exit 1
}

[ "$(uname -s)" = Linux ] || stop "run this on the Linux server, not on your own computer."
command -v python3 > /dev/null || stop "python3 is missing." "Install it (sudo apt-get install -y python3) and run this again."

# ---------- Docker ----------
docker_cmd=(docker)
if [ "$(id -u)" != 0 ] && ! docker info > /dev/null 2>&1; then docker_cmd=(sudo docker); fi
if ! command -v docker > /dev/null 2>&1 || ! "${docker_cmd[@]}" compose version > /dev/null 2>&1; then
  command -v apt-get > /dev/null || stop "Docker is missing." \
    "Install Docker Engine with the Compose plugin (docs.docker.com/engine/install), then run this again."
  say "Installing Docker. This takes a minute or two."
  sudo apt-get update -qq
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq docker.io docker-compose-v2 > /dev/null
  sudo systemctl enable --now docker > /dev/null
  if [ "$(id -u)" = 0 ]; then docker_cmd=(docker); else docker_cmd=(sudo docker); fi
fi
compose() { "${docker_cmd[@]}" compose "$@"; }
container() { compose ps -q "$1"; }
health() { "${docker_cmd[@]}" inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(container "$1")" 2> /dev/null || echo missing; }

# ---------- settings, kept in deploy/.env ----------
# Values are written in single quotes, so Docker Compose reads them exactly as typed.
if [ ! -e "$env_file" ]; then (umask 077 && : > "$env_file"); fi
chmod 600 "$env_file"

has() { grep -qE "^$1=" "$env_file"; }
get() {
  local v
  v="$(grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-)" || true
  v="${v#\'}"
  printf '%s' "${v%\'}"
}
put() {
  local tmp
  case "$2" in *"'"* | *$'\n'*) stop "$1 cannot contain a ' or a line break." ;; esac
  tmp="$(mktemp "$env_file.XXXXXX")" # readable only by you
  { grep -vE "^$1=" "$env_file" || true; printf "%s='%s'\n" "$1" "$2"; } > "$tmp"
  mv "$tmp" "$env_file"
}

# ask NAME QUESTION [secret] [default]: asks once. An answer already in .env, or a variable
# of the same name in the environment, even an empty one, is used instead.
ask() {
  local name="$1" question="$2" secret="${3:-}" default="${4:-}" value=""
  has "$name" && return 0
  if [ -n "${!name+set}" ]; then
    value="${!name}"
  else
    [ -t 0 ] || stop "$name is not set, and there is no one to ask." "Give it as an environment variable."
    if [ -n "$secret" ]; then
      read -r -s -p "$question: " value
      echo
    else
      read -r -p "$question${default:+ [$default]}: " value
    fi
    value="${value:-$default}"
  fi
  put "$name" "$value"
}

forget() { sed -i "/^$1=/d" "$env_file"; } # asked again next time

need() { # need NAME PATTERN MESSAGE: the saved answer must match
  if ! grep -Eq "$2" <<< "$(get "$1")"; then
    forget "$1"
    stop "$3" "Run this again to answer once more."
  fi
}

start() { # start [SERVICE...]: shows Docker's own words if it fails
  local out
  out="$(compose up -d "$@" 2>&1)" || stop "Docker could not start ${1:-Doot}." "$(printf '%s\n' "$out" | tail -n 8)"
}

say "Doot server setup. Answers are saved in $env_file, which only you can read."
say ""
ask DOOT_OWNER_NAME "Your name, as colleagues will see it"
need DOOT_OWNER_NAME '^.{1,64}$' "The name must be 1 to 64 characters."

ask DOOT_MODEL_PROVIDER "AI provider that writes the answers: gemini or anthropic" "" gemini
need DOOT_MODEL_PROVIDER '^(gemini|anthropic)$' "The AI provider must be gemini or anthropic."
if [ "$(get DOOT_MODEL_PROVIDER)" = gemini ]; then
  ask GEMINI_API_KEY "Gemini API key (typing is hidden)" secret
  need GEMINI_API_KEY '.' "The Gemini key is empty."
else
  ask ANTHROPIC_API_KEY "Anthropic API key (typing is hidden)" secret
  need ANTHROPIC_API_KEY '.' "The Anthropic key is empty."
fi

ask NOTES_REPO "Your notes repository, such as https://github.com/you/notes.git"
need NOTES_REPO '^https://[^@[:space:]]+$' "The notes repository must be an https:// address with no password in it."
ask NOTES_GIT_TOKEN "Read-only token for that repository (hidden; press Enter if it is public)" secret
ask NOTES_FOLDER "Folder in the repository that holds one folder per topic (press Enter for the top)"

if ! has TS_AUTHKEY; then
  say ""
  say "Tailscale gives Doot a public https address with no domain and no open ports."
  say "Make a one-off auth key at https://login.tailscale.com/admin/settings/keys"
fi
ask TS_AUTHKEY "Tailscale auth key, tskey-auth-... (hidden)" secret
if [ -n "$(get TS_AUTHKEY)" ]; then need TS_AUTHKEY '^tskey-' "A Tailscale auth key starts with tskey-."; fi

has DOOT_OWNER_TOKEN || put DOOT_OWNER_TOKEN "$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')"
has TS_HOSTNAME || put TS_HOSTNAME doot
has DOOT_PUBLIC_URL || put DOOT_PUBLIC_URL "$placeholder"

# ---------- notes ----------
say ""
say "Getting your notes."
start notes-sync
for _ in $(seq 1 60); do
  [ "$(health notes-sync)" = healthy ] && break
  sleep 2
done
if [ "$(health notes-sync)" != healthy ]; then
  compose logs --tail 15 notes-sync >&2 || true
  stop "your notes could not be copied." \
    "Check the repository address and the token (it needs read access to Contents). To change them, delete their lines from $env_file and run this again."
fi

folder="$(get NOTES_FOLDER)"
folder="${folder#/}"
folder="${folder%/}"
case "/$folder/" in */../* | */./*) stop "NOTES_FOLDER cannot contain . or .. parts." ;; esac
base="/notes/repo${folder:+/$folder}"

if [ ! -f topics.yaml ]; then
  names="$(compose exec -T notes-sync sh -c 'cd "$1" 2>/dev/null || exit 3; for d in */; do [ -d "$d" ] && printf "%s\n" "${d%/}"; done; true' sh "$base")" ||
    stop "there is no folder $folder in your notes repository."
  NAMES="$names" BASE="$base" python3 - > topics.yaml.new << 'PY' || { rm -f topics.yaml.new; stop "your notes have no folders yet." "Put the notes for each topic in its own folder, such as on-call/ and decisions/, then run this again."; }
import json, os, re, sys
seen, lines = set(), ["# Made by setup-server.sh, one topic for each folder in your notes. Edit it freely.",
                      "# mode: ask  means you approve every answer before it is sent. Change a topic to",
                      "# mode: auto when answers can go out without you. Then: sudo docker compose up -d",
                      "topics:"]
for folder in filter(None, os.environ["NAMES"].splitlines()):
    name = re.sub(r"[^a-z0-9_-]+", "-", folder.lower()).strip("-_")[:64]
    if not name or name in seen:
        print(f"Skipped the folder {folder!r}: it gives no new topic name.", file=sys.stderr)
        continue
    seen.add(name)
    lines += [f"  - name: {name}",
              f"    description: {json.dumps('Notes in the ' + folder + ' folder')}",
              f"    folder: {json.dumps(os.environ['BASE'] + '/' + folder)}",
              "    mode: ask"]
if not seen:
    sys.exit(1)
print("\n".join(lines))
PY
  mv topics.yaml.new topics.yaml
  say "Made a topic for each folder in your notes (deploy/topics.yaml):"
  grep -E '^  - name:' topics.yaml | sed 's/^  - name: /  - /'
fi

# ---------- start, and learn the public address ----------
say ""
say "Starting Doot and Tailscale. The first time, this downloads about 100 MB."
start

name=""
for _ in $(seq 1 60); do
  name="$(compose exec -T tailscale tailscale status --json 2> /dev/null | python3 -c '
import json, sys
s = json.load(sys.stdin)
if s.get("BackendState") == "Running":
    print(s.get("Self", {}).get("DNSName", "").rstrip("."))' 2> /dev/null)" || true
  [ -n "$name" ] && break
  sleep 2
done
if [ -z "$name" ]; then
  compose logs --tail 20 tailscale >&2 || true
  forget TS_AUTHKEY
  stop "Tailscale did not sign in." "The auth key may be wrong, used or expired. Make a new one and run this again."
fi
grep -Eq '^[a-z0-9.-]+$' <<< "$name" || stop "Tailscale gave an address that looks wrong: $name"

if [ "$(get DOOT_PUBLIC_URL)" != "https://$name" ]; then
  put DOOT_PUBLIC_URL "https://$name"
  put DOOT_OWNER_URL "https://$name:8443"
  put TS_AUTHKEY "" # the server has joined; the key is not needed again
  start
fi

for _ in $(seq 1 45); do
  [ "$(health doot)" = healthy ] && break
  sleep 2
done
if [ "$(health doot)" != healthy ]; then
  compose logs --tail 20 doot >&2 || true
  stop "Doot did not start." "The lines above say which setting is wrong. Fix it in $env_file or topics.yaml, then run this again."
fi

public=yes
if [ -z "${DOOT_SETUP_SKIP_PUBLIC_CHECK:-}" ]; then # for tests that have no real Tailscale
  say "Checking that Doot can be reached from the internet. This can take a minute the first time."
  public=no
  for _ in $(seq 1 30); do
    if curl -fsS --max-time 10 "https://$name/.well-known/agent-card.json" > /dev/null 2>&1; then
      public=yes
      break
    fi
    sleep 4
  done
fi

say ""
if [ "$public" = yes ]; then say "Doot is running."; else say "Doot is running, but the internet cannot reach it yet."; fi
say ""
say "  Colleagues' agents reach it at:  https://$name"
say "  Your approval page:              https://$name:8443"
say "    Open it from a device signed in to your Tailscale. User: owner"
say "    Password: run  grep DOOT_OWNER_TOKEN $env_file"
say ""
say "  To let a colleague ask you, with the public key they send you:"
say "    cd $here && ${docker_cmd[*]} compose exec doot /doot caller add --name \"Their name\" --topics $(grep -E '^  - name:' topics.yaml | sed 's/^  - name: //' | paste -sd, -) --public-key <their key>"
say ""
say "  To see who is asking you, in cmux on your laptop:"
say "    doot cmux --owner https://$name:8443"
if [ "$public" != yes ]; then
  say ""
  say "To fix the public address: in the Tailscale admin console, turn on HTTPS certificates (DNS page)"
  say "and allow Funnel (Access controls). Then run this again."
  exit 1
fi
