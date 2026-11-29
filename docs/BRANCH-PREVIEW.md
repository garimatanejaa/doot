# Trying a branch before it reaches `main`

A **preview** lets you see a branch running, in a browser, without deploying anything to Fly. Only `main` is the real service; previews are temporary and disposable.

## How to run one

1. Push your branch to GitHub.
2. Open the repository's **Actions** tab, choose **Preview branch** on the left, press **Run workflow**, pick your branch in "Use workflow from", and set how many minutes (1 to 60, default 20). Press the green button.
3. Open the run that appears. When the `preview` job reaches **Run the preview**, the run's **Summary** page shows the temporary address, the checks it made, and a throwaway token.
4. Open the address. The home page's status badge should say the agent is online.

From a terminal instead: `gh workflow run "Preview branch" --ref <your-branch> -f minutes=20`.

The preview ends when the time is up. **Cancel the run** to stop it sooner.

The workflow file has to exist on the branch you run it from. Once it is on `main`, any branch created from `main` has it.

## What you get

- Doot **built from your branch** (including the home page), running on a GitHub machine.
- A temporary public `https://<random>.trycloudflare.com` address (a free Cloudflare quick tunnel; no account).
- **Sample notes** (`testdata/notes`) with two topics: `project-status` (answers at once) and `decisions` (waits for the owner's approval).
- A **stand-in model** (`deploy/preview/fakemodel`) instead of a real AI: it lists the notes, reads the first, and replies with a short canned sentence that quotes it. The answer says plainly that it is a stand-in. This still exercises the real answering loop, the policy gate, the label and the audit trail.
- A set of **automatic checks through the public address**, shown on the summary: the home page is the real site, the agent card lists no topics, `/invoke` refuses without a token, an auto topic answers with a label, an approval topic waits for the owner, and an unknown topic is refused. If any fails, the run fails.
- A **throwaway token** for a test caller, so you can ask questions yourself, for example with the helper script: `DOOT_BASE_URL=<address> bash /tmp/ask-fly.sh project-status "How is the project going?"`.

## What it is not

- **Not deployed to Fly.** Nothing here touches your real service, volume or secrets.
- **No real model and no real notes.** Do not expect real answers.
- **No owner page.** It is not exposed through the tunnel, so approving the waiting `decisions` request is not possible in a preview (the check only confirms it waits).

## Safety notes

- This repository is public, so **the run's logs and summary are public**, including the address and the token. They only work against the preview while it is up, and the preview holds no secrets and no real data, which is why it is built that way. **Never add a real key, token or private note to the preview workflow.**
- The workflow has read-only access to the repository and uses **no secrets**.
- Only people with write access to the repository can run it. Pull requests from forks cannot.
- The tunnel is run by Cloudflare, which sees the preview's traffic. The `cloudflared` program is downloaded when the job runs (the latest release, not pinned). That is acceptable for a throwaway job with no secrets; it is not something to copy into a job that has any.
- While it is up, anyone who has the address can reach the home page and agent card, and anyone with the token can ask the sample notes questions. Rate limits and the usual checks apply.

## Real deploys

`main` is the only branch that becomes the real service. Once the automatic deploy is set up (`DEPLOY-FLY.md`, section 7), every push to `main` deploys to Fly after the tests and image checks pass; branches and pull requests never do. Until then, deploy by hand from `deploy/fly`: `fly deploy -c fly.local.toml -a <app> --ha=false`.

## If something goes wrong

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| "Preview branch" is not in the Actions list | The workflow is not on the default branch yet | Merge it to `main` first |
| `no tunnel address appeared` | Cloudflare's free tunnel was unavailable or slow | Run it again in a few minutes |
| A check says FAILED | The branch broke something | The summary names the check; the job log ends with the end of `doot.log` |
| The address does not load for a minute | The new address takes a moment to spread | Wait and refresh; the job waits for it before checking |
| The run stops early | Doot crashed, or you cancelled | Read the end of the job log |
