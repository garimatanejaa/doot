# Deploying Doot on Fly.io

A step-by-step guide for running Doot as one small always-on machine on [Fly.io](https://fly.io), reachable at `https://<your-app>.fly.dev`. It is the alternative to the Docker Compose route in `DEPLOY.md` (use that one if you have your own Linux machine). After deploying, follow `INTEGRATION.md` to give your colleague access.

## 0. What you get, what it costs, what is not tested

```mermaid
flowchart LR
    Asker["Colleague's agent"] -- "https, bearer token" --> Edge["Fly edge<br/>https://APP.fly.dev"]
    Edge --> M
    subgraph M["One Fly machine (shared-cpu-1x, 256 MB)"]
        Entry["entrypoint (root, only to fix volume ownership)"]
        Sync["notes sync<br/>read-only git, every 5 min"]
        Doot["doot<br/>agent :8080 (public), owner page :8081 (private)"]
        Entry --> Sync
        Entry --> Doot
        Doot --> Vol[("1 GB volume /data<br/>SQLite + synced notes")]
        Sync --> Vol
    end
    You["You"] -- "fly proxy 8081 (encrypted tunnel)" --> Doot
    Sync -- "https, read-only token" --> Git["Your notes repo"]
    Doot -- "questions + note text" --> LLM["Model provider"]
```

- **Public:** only the agent endpoint on port 8080, through Fly's HTTPS (`force_https`). The owner page (port 8081) has no public service entry, so it can only be reached through `fly proxy`, an encrypted tunnel from your own computer. It also still needs the owner password.
- **One machine, one volume.** Doot keeps tasks and waiting approvals in memory and its database in a single SQLite file, so it must be a single machine. The volume keeps the database and the synced notes across restarts and deploys.
- **Cost.** At the time of writing Fly lists `shared-cpu-1x` with 256 MB at about $2.19 a month in its cheapest regions (more in Singapore, which is not in the price list I could read; Fly's calculator gives the exact figure), plus $0.15 a month for 1 GB of volume. Free plan: **a card on file gets $5 of usage every month; without a card you get only a one-time $1 credit that expires after 7 days**, which is not enough. So with a card the bill should be $0, and if usage ever passes $5 the account moves to pay-as-you-go automatically. If you do not want your real card on file, use a **virtual or prepaid card with a spending limit**. Check [fly.io/pricing](https://fly.io/pricing) before you sign up: the free-plan terms have changed before.

| Part | Status |
| --- | --- |
| The image (entrypoint, volume-ownership handling, notes sync, `doot-admin`, running as non-root) | Built and checked by GitHub Actions on every push, including a simulated root-owned volume |
| `fly.toml` syntax, and the setup script's filling of it | Checked here (valid TOML; awkward characters in names escaped correctly) |
| The Fly commands in `setup.sh`, Fly's HTTPS and health checks, `fly proxy` to the owner page, the injected topics file, a real Fly volume | **Not run.** They follow Fly's documentation but are untested. Section 8 lists the likely problems |

## 1. Before you start

1. A **Fly.io account** at fly.io, with a payment method as described above.
2. **flyctl**, Fly's tool: `brew install flyctl` (other systems: fly.io/docs/flyctl/install). Then `fly auth login`.
3. A **git repository for your notes** (private is best) laid out as in `NOTES-GUIDE.md`, one folder per topic. For a private repository create a **fine-grained token** limited to that one repository with **Contents: read-only** and an expiry date.
4. A **model key**: `ANTHROPIC_API_KEY`, or a Gemini key (a **paid** one for real notes; Google's free tier may use and review what is sent).
5. `python3` and `openssl` on your computer (both are normally already there).
6. The image published by CI: after a push to `main`, GitHub Actions publishes `ghcr.io/garimatanejaa/doot-fly`. Make sure the package is **public** (GitHub, your profile, Packages, `doot-fly`, Package settings). Fly pulls it without a login. It contains no secrets.

## 2. Choose topics

```
cp deploy/fly/topics.example.yaml deploy/fly/topics.yaml
```
Edit `deploy/fly/topics.yaml`: topic names, descriptions and modes. Folders are paths inside your notes repository under `/data/notes/repo/`. Nothing about this file is secret, but git ignores it so your setup stays yours.

## 3. Run the setup script

```
bash deploy/fly/setup.sh
```
It asks for: an app name (it becomes `https://<name>.fly.dev`, so it must be unique), a region (default `sin`, Singapore; `fly platform regions` lists them), your name for labels, the model provider, the notes repository URL and branch, and then, typed silently, the notes token (if private) and the model key. It generates the owner password for you.

Then it shows the exact commands and asks `[y/N]` before running them:

| Step | Command it runs |
| --- | --- |
| 1 | `fly apps create <app>` |
| 2 | `fly volumes create doot_data --size 1 --region <region> --yes -a <app>` |
| 3 | `fly secrets import --stage -a <app>` (secrets are sent on standard input, never on a command line) |
| 4 | `fly deploy -c fly.local.toml -a <app> --ha=false` (one machine only), run from the `deploy/fly` folder |

When it finishes it prints the **owner password once**. Save it in a password manager straight away: it is not written anywhere else.

Everything non-secret is in `deploy/fly/fly.local.toml` (ignored by git). Secrets live only in Fly.

## 4. Check it works

```
fly status -a <app>          # one machine, state "started", checks passing
fly logs -a <app>            # "notes synced at <commit>", then "doot starting"
curl https://<app>.fly.dev/.well-known/agent-card.json
```
The card should show your `https://<app>.fly.dev/invoke` interface and no topics.

**Owner page.** In a terminal, leave this running:
```
fly proxy 8081:8081 -a <app>
```
and open `http://127.0.0.1:8081` (user `owner`, the password from the setup). The traffic between your computer and the machine is encrypted by Fly's tunnel; the local `http://` address is only on your own computer. It must **not** be reachable at `https://<app>.fly.dev:8081` or anywhere public; if it is, stop and tell me.

## 5. Add your colleague, then hand over

The image has a helper that runs Doot's commands as the service user:

```
fly ssh console -a <app> -C "doot-admin caller add --name 'Colleague Name' --topics project-status,oncall"
```
The token is printed once. Send your colleague, privately: the base URL (`https://<app>.fly.dev`), the token, the topic ids, and `INTEGRATION.md`. Then run the checks in `INTEGRATION.md` section 2.7.

Other admin commands: `doot-admin caller list`, `doot-admin caller revoke <id>`, `doot-admin audit export --format csv`. For example, to save the audit trail on your computer (it holds questions and answers; keep it private):
```
fly ssh console -a <app> -C "doot-admin audit export --format csv" > audit.csv
```

## 6. Running it

| Task | How (replace `<app>`) |
| --- | --- |
| Logs | `fly logs -a <app>` |
| Update to the latest image | **Automatic** once section 7 is set up (every push to `main` deploys). By hand: `bash deploy/fly/deploy.sh`. It checks the settings first (stops if Doot would refuse to start), copies `fly.local.toml` and `topics.yaml` into the GitHub variables so the automatic deploy stays in step, then deploys from the right folder. `--no-sync` skips the GitHub step, `--yes` skips the question |
| Check settings without deploying | `bash deploy/fly/check-config.sh deploy/fly/fly.local.toml deploy/fly/topics.yaml` (uses secret names from Fly, never values) |
| Change topics, modes or any `[env]` setting | edit `deploy/fly/topics.yaml` or `deploy/fly/fly.local.toml`, then `bash deploy/fly/deploy.sh` (it also updates the GitHub copies) |
| Rotate the owner password | `NEW="$(openssl rand -base64 32)"; echo "New owner password: $NEW"; printf 'DOOT_OWNER_TOKEN=%s\n' "$NEW" \| fly secrets import -a <app>` (restarts the machine) |
| Replace the model key | `read -rs K; printf 'ANTHROPIC_API_KEY=%s\n' "$K" \| fly secrets import -a <app>` (use `GEMINI_API_KEY` for Gemini) |
| Turn on approval pings | `read -rs U; printf 'DOOT_NOTIFY_URL=%s\n' "$U" \| fly secrets import -a <app>` (an https webhook, e.g. a hard-to-guess ntfy topic; it is a secret). The ping links to `DOOT_OWNER_URL`, `http://127.0.0.1:8081`, which works while `fly proxy 8081:8081` runs |
| Renew the notes token | the same pattern with `NOTES_GIT_TOKEN`. Fine-grained tokens expire; put the date in your calendar |
| See secrets that are set | `fly secrets list -a <app>` (names only) |
| Backups | Fly takes daily volume snapshots and keeps them 5 days by default. See Fly's volume docs to restore one. Export the audit trail now and then as shown above |
| Stop sharing instantly | `doot-admin caller revoke <id>` for one person, or `fly scale count 0 -a <app>` to take everything offline |
| Delete everything | `fly apps destroy <app>` (this deletes the volume and its data) |

Setting a secret restarts the machine. Restarts drop waiting approvals and tasks (they are in memory); the database, callers and audit trail survive on the volume.

## 7. Deploy automatically when `main` changes

Only the `main` branch deploys to Fly. Other branches never do: they get a temporary **preview** instead (`BRANCH-PREVIEW.md`).

How it works: every push to `main` runs the tests, builds and checks the images, publishes `ghcr.io/<you>/doot-fly:sha-<commit>`, and then the `deploy-fly` job deploys **that exact image** to your app and checks that the live site answers (agent card, the real home page, and 401 on `/invoke` without a token). You can also run the workflow by hand on `main` (Actions, CI, Run workflow) to redeploy without a new commit.

One-time setup, from your computer, with `fly` and `gh` logged in:

```
bash deploy/fly/setup-cd.sh
```
It does this, showing each step and asking first:
1. creates a GitHub **environment** called `production` that only the `main` branch may deploy to;
2. creates an **app-scoped Fly deploy token** (it can manage only this one app, and expires after a year) and stores it as the environment secret `FLY_API_TOKEN` without ever printing it;
3. copies your two settings files into environment secrets, `FLY_TOML` (from `deploy/fly/fly.local.toml`) and `FLY_TOPICS_YAML` (from `deploy/fly/topics.yaml`), because the workflow cannot see files that git ignores. They hold no passwords, but they name your topics and your notes repository, and a public repository's logs are public. Older versions of the script used repository variables, which did show in the logs; the script deletes those;
4. sets the repository variable `FLY_DEPLOY` to `on`.

The `deploy-fly` job is skipped unless `FLY_DEPLOY` is `on`, so nothing breaks before you set it up. To pause automatic deploys, for example while the Fly account is out of trial or has no card, run `gh variable set FLY_DEPLOY --body off`. Set it back to `on` to resume.

Things to know:
- Before deploying, the job runs `deploy/fly/check-config.sh`: Doot's own startup checks (`doot config check --no-folders`) on `FLY_TOML` and `FLY_TOPICS_YAML`, with the names of the secrets set on Fly given placeholder values. A setting Doot would refuse, such as a stale `FLY_TOML` without `DOOT_OWNER_URL` while `DOOT_NOTIFY_URL` is set, fails the job here and the live app is not touched. The log only says that the check failed, because the details can name topics; `deploy/fly/deploy.sh` shows them on your computer. Keep the copies in step by deploying with `deploy/fly/deploy.sh`.
- Secrets other than the deploy token (owner password, model key, notes token) stay in Fly and are not touched by a deploy.
- The token expires after a year; re-run `setup-cd.sh` to replace it. It can be revoked any time with `fly tokens list` and `fly tokens revoke`.
- A deploy replaces the single machine, so there is a short outage while it restarts, and waiting approvals (in memory) are dropped. If the new version fails to start, Fly reports the deploy as failed and the check step fails the run; the previous image can be put back with `cd deploy/fly && fly deploy -c fly.local.toml -a <app> --ha=false --image ghcr.io/<you>/doot-fly:sha-<old commit>`.
- Every action in the workflow is pinned to an exact commit. `setup-flyctl` still installs the newest `flyctl`; set its `version:` input if you want strict reproducibility.
- This path is **untested**: it follows Fly's and GitHub's documentation, but it has not run yet.

## 8. Risks to know about

- **One machine and one volume** means a short outage on each deploy, and if the physical host fails the machine can be down until Fly recovers it. Fly's own docs recommend two volumes for important apps; Doot cannot use two (one SQLite file, in-memory state).
- **The volume is tied to one region and one host.** Snapshots are your safety net; export the audit trail for anything you must keep.
- **256 MB is tight** for Doot plus git. If the machine is killed for memory (logs show it being OOM-killed), set `memory = "512mb"` in `deploy/fly/fly.local.toml` (about $1.50 more a month at Fly's cheapest prices) and deploy again.
- **Prices and free-plan terms change.** Look at your Fly dashboard's usage page the first week.
- **The model provider** receives every question and the notes it reads. See `HLD.md` section 9.

## 9. If something goes wrong

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `fly deploy` cannot pull the image | The `doot-fly` package is private, or CI has not published it yet | Check the Actions run; make the package public |
| `app name already taken` | Names are global on Fly | Choose another name and run `setup.sh` again |
| Machine keeps restarting; logs say the notes sync stopped | Wrong `NOTES_REPO`, branch, or an expired or too narrow token | Check the URL; renew the token (section 6) |
| Logs say a topic folder does not exist | `topics.yaml` folders do not match the repository | Fix `deploy/fly/topics.yaml`, deploy again |
| Health check failing | Doot did not start (see logs), or the first notes clone is slow | Read `fly logs`; the check allows 40 seconds |
| `fly proxy` connects but the page does not load | The owner listener is not on `[::]:8081` | Confirm `DOOT_OWNER_ADDR` in `fly.local.toml` is `[::]:8081` |
| `permission denied` for `/data/doot.db` | A command ran as root and created the file | Always use `doot-admin`, never `/doot` directly |
| `doot-admin: not found` | The machine is on an older image | Deploy again |
| Everything works, but sources show odd dates | Notes not synced by the sync service | Check the sync lines in `fly logs`; put `Last updated:` in each note |
| Charges appear | Usage passed the free allowance | Check the dashboard; the usual cause is a second machine, so confirm `fly status` shows one |
| You asked for Mumbai | Not in Fly's published region list | Use `fly platform regions` to see what is available; `sin` is the nearest I found |
