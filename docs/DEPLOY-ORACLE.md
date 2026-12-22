# Running Doot on a free Oracle Cloud server

This puts your Doot on a server that stays on, so colleagues' agents can ask it even when your laptop is shut. It uses Oracle Cloud's "Always Free" machines, so it costs nothing as long as you stay inside the free allowance.

You do steps 1 to 4 in your browser. Step 5 is one command on the server.

**What has been tested:** the setup command runs on every change, on the same kind of machine Oracle gives you (arm64 Ubuntu), with a stand-in for Tailscale. It has not yet been run on a real Oracle server with a real Tailscale account. If a step looks different, the rest of this guide still applies.

## What you need

| | Why | Cost |
| --- | --- | --- |
| An Oracle Cloud account | The server | Free, but a card is needed to sign up |
| A Tailscale account | A public https address for Doot, with no domain and no open ports. Also keeps your approval page private | Free (personal plan) |
| A Git repository for your notes, such as a private GitHub repository | The server copies your notes from it every 5 minutes, read-only | Free |
| A Gemini or Anthropic API key | Writes the answers from your notes | Pay for what you use. For real notes use a paid key: Google's free Gemini tier may use what you send |

## 1. Make the Oracle account

1. Sign up at [oracle.com/cloud/free](https://www.oracle.com/cloud/free/). Oracle checks your card, and may hold a small amount for a few days to do so. Free use is not charged.
2. **Choose your home region carefully.** Free servers only run there, and you cannot change it later. Pick the one nearest to you and your colleagues (for India, Mumbai or Hyderabad).

## 2. Keep the server from being stopped

Oracle stops free servers that look idle for 7 days: low processor, network and memory use. Doot is idle most of the time, so it would be stopped.

Converting the account to **Pay As You Go** prevents that. The Always Free allowance stays free afterwards; you pay only for what goes beyond it.

1. In the Oracle console: **Billing & Cost Management → Upgrade and Manage Payment → Pay As You Go**.
2. Then **Billing & Cost Management → Budgets → Create budget**: a monthly budget of 1 (in your currency), with an alert at 1%. You hear about any charge at once.

Stay inside the free allowance in step 3 and the bill stays at zero.

## 3. Create the server

In the console: **Compute → Instances → Create instance**.

| Setting | Choose |
| --- | --- |
| Name | doot |
| Image | **Canonical Ubuntu 24.04** |
| Shape | **Ampere → VM.Standard.A1.Flex**, **1 OCPU, 6 GB memory**. This is well inside the free allowance and plenty for Doot |
| Networking | The defaults (a new public subnet, with a public IPv4 address) |
| SSH keys | **Generate a key pair for me**, and download the private key. Or paste your own public key |
| Boot volume | The default size (47 GB) |

Press **Create**. If it says **Out of capacity**, try another availability domain, or try again later. Free Ampere servers are popular.

When it shows **Running**, copy its **Public IP address**.

## 4. Set up Tailscale

1. Sign up at [tailscale.com](https://tailscale.com) (free).
2. In the [admin console](https://login.tailscale.com/admin):
   - **DNS** page: turn on **MagicDNS** and **HTTPS Certificates**.
   - **Access controls** page: allow Funnel. The policy needs `"nodeAttrs": [{"target": ["autogroup:member"], "attr": ["funnel"]}]` (the console offers to add it).
   - **Settings → Keys**: **Generate auth key**, one-off (not reusable), with a short expiry. Copy it; you paste it in step 5.
3. Install Tailscale on your laptop and sign in, so you can open your approval page.

Also have ready: your notes repository address, a **read-only token** for it if it is private (on GitHub, a fine-grained token for that one repository with **Contents: Read-only**), and your AI key.

Your notes repository needs **one folder per topic**, such as `on-call/` and `decisions/`. Each folder becomes a topic. See [NOTES-GUIDE.md](NOTES-GUIDE.md) for what to put in the notes.

## 5. Run the setup command on the server

On your laptop, connect to the server (use the key you downloaded, and the server's public IP):

```
chmod 600 ~/Downloads/ssh-key-*.key
ssh -i ~/Downloads/ssh-key-*.key ubuntu@<public IP>
```

Then, on the server:

```
git clone https://github.com/garimatanejaa/doot
bash doot/deploy/setup-server.sh
```

It asks for your name, your AI provider and key, your notes repository and token, and the Tailscale auth key. Keys are typed hidden and saved only in `doot/deploy/.env` on the server, which only you can read. Then it:

1. installs Docker,
2. copies your notes and makes a topic for each folder, each set so you **approve every answer** before it is sent,
3. starts Doot and Tailscale, and fills in Doot's public address by itself,
4. checks that the internet can reach Doot.

At the end it prints your public address, your approval page and the next commands. If something fails, it says what to fix. Run it again afterwards: it keeps your answers.

## 6. Use it

- **Your approval page:** `https://doot.<your tailnet>.ts.net:8443`, from a device signed in to Tailscale. User `owner`, password from `grep DOOT_OWNER_TOKEN ~/doot/deploy/.env` on the server.
- **Let a colleague ask you:** they run `doot colleague key` and send you the public key. On the server:
  ```
  cd ~/doot/deploy && sudo docker compose exec doot /doot caller add --name "Sam" --topics on-call,decisions --public-key <their key>
  ```
  It prints the command they run to add you.
- **See who is asking you, in cmux on your laptop:** `doot cmux --owner https://doot.<your tailnet>.ts.net:8443`
- **Let a topic answer without you:** on the server, change its `mode: ask` to `mode: auto` in `~/doot/deploy/topics.yaml`, then `cd ~/doot/deploy && sudo docker compose up -d`.

## 7. Looking after it

| Task | On the server |
| --- | --- |
| Update Doot | `cd ~/doot && git pull && cd deploy && sudo docker compose pull && sudo docker compose up -d` |
| See what Doot is doing | `cd ~/doot/deploy && sudo docker compose logs -f doot` |
| Take Doot off the internet at once | `cd ~/doot/deploy && sudo docker compose stop tailscale` |

Backups, revoking a colleague, the audit trail and everything else: [DEPLOY.md](DEPLOY.md), sections 10 and 11. The commands there work here as they are, with `sudo` in front of `docker`.

**Remember:** the notes token expires. Put its date in your calendar, and when you make a new one, put it in `~/doot/deploy/.env` and run `sudo docker compose up -d`.
