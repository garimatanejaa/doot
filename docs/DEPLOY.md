# Deploying Doot on an always-on machine

> On a free Oracle Cloud server, follow [`DEPLOY-ORACLE.md`](DEPLOY-ORACLE.md): one command does sections 5 to 7 here. Using Fly.io? See [`DEPLOY-FLY.md`](DEPLOY-FLY.md).

This guide puts Doot on a Linux machine that stays on, so a colleague's agent can reach it any time without your own computer running. It uses Docker Compose and Tailscale, and works on any host that can run Docker.

Read `INTEGRATION.md` for how the two sides then use it, and `NOTES-GUIDE.md` for what to put in the notes.

## 0. What you get, and what is not tested

```mermaid
flowchart LR
    Asker["Colleague's agent"] -- "https, bearer token" --> TS
    Me["You (your devices on Tailscale)"] -- "https :8443, owner password" --> TS
    subgraph Host["Your always-on machine (Docker)"]
        TS["tailscale<br/>public: Funnel on :443<br/>private: tailnet only on :8443"]
        Doot["doot<br/>agent :8080, owner page :8081<br/>no ports published on the host"]
        Sync["notes-sync<br/>read-only git pull every 5 min"]
        TS --> Doot
        Sync -- "notes volume (read-only for doot)" --> Doot
        Doot --> DB[("doot-data volume<br/>SQLite")]
    end
    Sync -- "https, read-only token" --> Git["Your private notes repo"]
    Doot -- "questions + note text" --> LLM["Model provider"]
```

- **Public:** only the agent endpoint (`/invoke` and the agent card), over https, through Tailscale Funnel.
- **Private:** the owner page, reachable only from devices signed in to your Tailscale account, also over https. This removes the plain-HTTP weakness the owner page has when run by itself.
- **No ports are opened on the host.** Nothing needs a domain name or a certificate you manage.

What has and has not been tested (be honest with yourself about this before relying on it):

| Part | Status |
| --- | --- |
| `doot healthcheck`, configuration checks, everything inside Doot | Tested (automated tests) |
| `docker-compose.yml` is valid and refuses to start with missing settings | Checked |
| The notes-sync script | Syntax checked. Its own test (`sh deploy/notes-sync/test-sync.sh`) makes a temporary git repository, so run it yourself once |
| Building the image and starting it as a container | Checked by GitHub Actions on every push (section 3). The workflow itself has not run yet, so the first run may need a fix |
| Running the full stack on a real machine, Tailscale Funnel | **Not run.** Expect to fix small things on first use. Section 9 lists the likely ones |

## 1. Choose a machine

You need an **always-on Linux machine with Docker**, about 1 GB of memory, and a normal internet connection. Doot itself is small.

| Option | Cost | Notes |
| --- | --- | --- |
| A spare computer or Raspberry Pi at home or work, left on | Free | Always on, but not your daily computer. Needs reliable power and Wi-Fi. No card or account needed |
| A small VPS (any provider) | Roughly $4 to $6 a month | Simplest to keep running. Needs a payment method |
| Oracle Cloud "Always Free" server | $0, but a card is needed to sign up | Step by step, with one setup command: [`DEPLOY-ORACLE.md`](DEPLOY-ORACLE.md). Idle free servers are stopped unless the account is Pay As You Go |
| Fly.io | $0 in practice with a card on file ($5 monthly allowance covers about $3 of use); only a 7-day $1 credit without one | Does not use these Compose files. Has its own guide and image: [`DEPLOY-FLY.md`](DEPLOY-FLY.md) |
| Free "sleeping" web hosts | Free | Not suitable: they stop when idle and lose waiting approvals and the database |

**If you will not give a payment card to anyone,** the realistic free option is a spare always-on machine. Say which you choose and, if it is not a plain Docker host, the files here will need adapting.

## 2. Accounts and keys you need

1. **Tailscale** (free personal plan): sign up at tailscale.com. In the admin console:
   - under **DNS**, turn on **MagicDNS** and **HTTPS certificates**;
   - allow Funnel: **Access controls** needs a node attribute `funnel` (the console offers to add it when you first enable Funnel; the policy line is `"nodeAttrs": [{"target": ["autogroup:member"], "attr": ["funnel"]}]`);
   - create an **auth key** (Settings, Keys): one-off, not reusable, with a short expiry. Note your **tailnet name** (shown like `tail1234.ts.net`).
   - Install Tailscale on **your own devices** too, so you can open the owner page.
2. **A git repository for your notes**, ideally private. If private, create a **fine-grained personal access token** on GitHub limited to that one repository, with **Contents: Read-only** and an expiry. Doot only ever reads; the token cannot write.
3. **A model key**: `ANTHROPIC_API_KEY`, or `GEMINI_API_KEY` with `DOOT_MODEL_PROVIDER=gemini`. For real notes use a **paid** key (Google's free Gemini tier may use and review what is sent).

Never paste keys into chat, issues or commits.

## 3. The image, built by GitHub Actions

You do not build Doot on the server. The workflow in `.github/workflows/ci.yml` does it:

| When | What runs |
| --- | --- |
| Every push and pull request | formatting, `go vet`, all tests with the race detector, the notes-sync test (which needs git), the compose file check, then builds the image and **starts it** with the same hardening as production, waiting for Docker's health check to pass and checking that the public card lists no topics and `/invoke` refuses without a token |
| A push to `main`, or a tag like `v0.2.0` | the same checks, then publishes the image to GitHub's container registry at `ghcr.io/garimatanejaa/doot` for amd64 and arm64 (so it runs on a Raspberry Pi too), tagged `latest`, the commit (`sha-xxxxxxx`) and, for tags, the version |

Pull requests never publish and never see secrets. The workflow cannot deploy: your server pulls the image itself (`docker compose pull`).

**After the first publish:** open the package on GitHub (your profile, then Packages, then `doot`). If the server cannot pull it (`pull access denied`), either set the package to **public** (Package settings, Change visibility), or log the server in once with a token that has `read:packages`: `docker login ghcr.io -u <your-github-username>`. The code is already public, so a public image reveals nothing new, and it contains no secrets.

## 4. Prepare the notes repository

Create a repository with one folder per topic, matching `deploy/topics.yaml`:

```
project-status/atlas.md
oncall/handoff-2026-11-28.md
decisions/2026-03-go-backend.md
```
Follow `NOTES-GUIDE.md`. The sync step sets each note's date to its last commit date, so answers show real edit dates.

## 5. Set up the machine

1. Install Docker Engine and the Compose plugin (see docs.docker.com/engine/install). Check `docker compose version`.
2. Get the code:
   ```
   git clone https://github.com/garimatanejaa/doot.git
   cd doot/deploy
   ```
3. Create your settings and topics (both are ignored by git):
   ```
   cp env.example .env
   chmod 600 .env
   cp topics.example.yaml topics.yaml
   ```
4. Edit `.env`: set `DOOT_OWNER_NAME`, `DOOT_OWNER_TOKEN` (`openssl rand -base64 32`), the model provider and key, `NOTES_REPO` (and `NOTES_GIT_TOKEN` if private), `TS_AUTHKEY`, and `TS_HOSTNAME` if you want a name other than `doot`. Leave `DOOT_PUBLIC_URL` as a placeholder for now.
5. Edit `topics.yaml`: topic names, descriptions and modes, with folders under `/notes/repo/`.

## 6. First start

```
docker compose up -d
docker compose ps
```
This pulls the published image (section 3). To build it on the machine instead, run `docker compose up -d --build` (this can take several minutes and may need around 1 GB of memory). Then check each part:

| Check | Command | You should see |
| --- | --- | --- |
| Notes cloned | `docker compose logs notes-sync` | `notes synced at <commit>` |
| Tailscale up | `docker compose logs tailscale` | the machine joined, and a `https://doot.<tailnet>.ts.net` address |
| Doot healthy | `docker compose ps` | `doot` shows `healthy` |

Doot will not start until the first notes sync has finished and `DOOT_PUBLIC_URL` is set, which is deliberate. If it cannot start, `docker compose logs doot` says which setting is wrong.

## 7. Set the real addresses

Find your address in the Tailscale admin console (the machine's name ends in `.ts.net`). Put it in `.env`:

```
DOOT_PUBLIC_URL=https://doot.<tailnet>.ts.net
DOOT_OWNER_URL=https://doot.<tailnet>.ts.net:8443
```
Remove `TS_AUTHKEY` (the machine is now enrolled), then apply:
```
docker compose up -d
```

## 8. Verify, then hand over

1. **Public check from somewhere else** (a phone on mobile data is perfect):
   ```
   curl https://doot.<tailnet>.ts.net/.well-known/agent-card.json
   ```
   You should see the agent card, with an `https://` interface URL and no topics.
2. **Owner page** from a device signed in to Tailscale: `https://doot.<tailnet>.ts.net:8443`, user `owner`, password = `DOOT_OWNER_TOKEN`. It must **not** open from a device outside your tailnet.
3. **Create a colleague's token** (printed once):
   ```
   docker compose exec doot /doot caller add --name "Colleague Name" --topics project-status,oncall
   ```
4. **Test a question** yourself using `INTEGRATION.md` section 3, then send your colleague the hand-off pack (section 2.6 there): the base URL, their token, the topic ids.
5. Optionally set `DOOT_NOTIFY_URL` in `.env` so you get pinged for `ask` requests, then `docker compose up -d`.

## 9. If something goes wrong

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `doot` never starts | Notes not cloned yet, or a bad setting | `docker compose logs notes-sync doot` |
| `notes-sync` says `Authentication failed` or `not found` | Wrong repo URL, or the token lacks access or expired | Check `NOTES_REPO`; recreate the read-only token |
| `doot` exits with `topics ... folder does not exist` | `topics.yaml` folder is not in the repo | Folders must exist in the repo under `/notes/repo/` |
| Tailscale logs say Funnel or HTTPS is not enabled | Admin console settings in section 2 | Enable HTTPS certificates and the `funnel` attribute |
| Card works on your network but not outside | Funnel is not on for port 443 | `docker compose exec tailscale tailscale serve status` |
| Owner page shows a certificate warning | HTTPS certificates not enabled for the tailnet | Section 2, DNS |
| `pull access denied` or `not found` for the image | The image is not published yet, or the package is private | Wait for the CI run on `main` to finish; make the package public or `docker login ghcr.io` (section 3); or build locally with `--build` |
| A local build fails or is killed | Not enough memory | Add swap, or use the published image |
| `permission denied` writing the database | Volume owned by the wrong user | The image creates `/data` for uid 65532; recreate the volume if it was made by another image |
| Answers show the checkout time as the date | Notes were not synced by `notes-sync` | Use the sync service, or put `Last updated:` in each note |

## 10. Running it

| Task | Command (from `deploy/`) |
| --- | --- |
| Update Doot | `git pull && docker compose pull && docker compose up -d` (the image is rebuilt by CI whenever `main` changes) |
| Logs | `docker compose logs -f doot` |
| List or revoke callers | `docker compose exec doot /doot caller list` and `... caller revoke <id>` |
| Export the audit trail | `docker compose exec doot /doot audit export --format csv > audit.csv` (private: it has questions and answers) |
| Back up the database | `bash backup.sh ~/doot-backups` (stops Doot for a moment); copy the file somewhere safe and encrypted |
| Restore a backup | `docker compose stop doot`, then `docker run --rm -v doot-data:/data -v "$PWD":/backup alpine sh -c "cd /data && tar xzf /backup/<file>.tgz && chown -R 65532:65532 /data"`, then `docker compose start doot` |
| Rotate the owner password | change `DOOT_OWNER_TOKEN`, then `docker compose up -d` |
| Renew the notes token | edit `NOTES_GIT_TOKEN`, then `docker compose up -d`. Fine-grained tokens expire: put the date in your calendar |
| Stop everything | `docker compose down` (data survives; add `-v` only to delete it) |

Waiting approvals and tasks are in memory, so restarting Doot drops them. The audit trail and callers survive. Run one instance only.

Set up an uptime check if you want to know when it is down: any free monitor pointed at `https://doot.<tailnet>.ts.net/.well-known/agent-card.json` will do.

## 11. Security notes

- `.env` holds every secret. Keep it `chmod 600`, off git, and off backups you share. The notes token and the Tailscale key are the most sensitive after the model key.
- The containers run read-only with all Linux capabilities dropped and no new privileges; Doot runs as a non-root user and publishes no host ports.
- The owner page is reachable only through your tailnet. Do not add an `AllowFunnel` entry for port 8443.
- The model provider receives questions and the notes Doot reads. See `HLD.md` section 9 for the Gemini free-tier warning.
- Review `docker compose exec doot /doot audit export` now and then. Everything asked is there.
- To stop sharing instantly: `docker compose stop tailscale` takes the public address offline; `caller revoke` removes one person.
