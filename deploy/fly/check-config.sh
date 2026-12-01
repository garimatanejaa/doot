#!/usr/bin/env bash
# Checks a Fly deployment's settings before they are deployed, so a setting Doot
# would refuse at startup fails here instead of taking the live site down.
#
#   bash deploy/fly/check-config.sh FLY_TOML TOPICS_YAML
#
# It builds doot from this checkout, reads the [env] block of FLY_TOML, asks Fly
# for the NAMES of the app's secrets (never their values), gives each secret a
# placeholder value of the right shape, and runs `doot config check --no-folders`
# with that environment and TOPICS_YAML. Needs go, python3 and flyctl (logged in,
# or FLY_API_TOKEN set). Nothing it prints holds a secret.
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: $0 FLY_TOML TOPICS_YAML" >&2
  exit 2
fi
toml="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
topics="$(cd "$(dirname "$2")" && pwd)/$(basename "$2")"
root="$(cd "$(dirname "$0")/../.." && pwd)"
fly="$(command -v flyctl || command -v fly || true)"
[ -n "$fly" ] || { echo "flyctl is not installed" >&2; exit 1; }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

app="$(python3 -I -c 'import sys, tomllib; print(tomllib.load(open(sys.argv[1], "rb"))["app"])' "$toml")"
printf '%s' "$app" | grep -Eq '^[a-z][a-z0-9-]{2,29}$' || { echo "no valid app name in $1" >&2; exit 1; }

# Secret names only. A secret that is staged but not yet deployed counts too,
# because the next deploy applies it.
"$fly" secrets list -a "$app" --json > "$tmp/secrets.json"

(cd "$root" && CGO_ENABLED=0 go build -o "$tmp/doot" ./cmd/doot)

python3 -I - "$toml" "$topics" "$tmp/secrets.json" "$tmp/doot" <<'PY'
import json, os, subprocess, sys, tomllib

toml_path, topics_path, secrets_path, doot = sys.argv[1:5]
cfg = tomllib.load(open(toml_path, "rb"))
env = {k: str(v) for k, v in cfg.get("env", {}).items()}

names = []
for s in json.load(open(secrets_path)):
    name = s.get("name") or s.get("Name")
    if name:
        names.append(name)

def placeholder(name):
    # Shaped so that Doot's checks on the real value would pass: URLs are https,
    # everything else is long enough for the owner token's minimum length.
    if name.endswith("_URL"):
        return "https://placeholder.invalid/check"
    return "placeholder-not-a-real-secret-0123456789abcdef"

for name in names:
    if name in env:
        print(f"{name} is set both in [env] and as a secret; the secret wins on Fly", file=sys.stderr)
    env[name] = placeholder(name)

# The topics file is read from here, not from where it will be inside the machine.
env["DOOT_TOPICS"] = topics_path
env["PATH"] = os.environ.get("PATH", "/usr/bin:/bin")
env["HOME"] = os.path.dirname(doot)

print("secrets set on Fly (names only):", ", ".join(sorted(names)) or "none", flush=True)
r = subprocess.run([doot, "config", "check", "--no-folders"], env=env)
sys.exit(r.returncode)
PY
