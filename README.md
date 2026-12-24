# Parley

A self-hostable discussion mailing list for small non-profit groups: members email a list address, everyone subscribed receives it, replies go back to the group. One Go binary, SQLite, and a transactional email provider (Resend) carrying the mail.

> **Status: v0.8, feature-complete for v1 and not yet run live.** Everything in the spec is built: mail pipeline, joining, sign-in, admin, moderation, digests, archive, bounce suppression and a DNS check. It has had no live run against real inboxes: see [`docs/LIVE-RUN.md`](docs/LIVE-RUN.md) before trusting it with a real list.

## What it does today

- Receives mail through Resend's signed (Svix) webhooks and checks the sender really is who they claim to be before relaying anything.
- Holds posts it cannot vouch for (a member whose sender fails the check, a post over the rate limits, a blocked attachment type) for moderation instead of bouncing them, so a forged sender never gets backscatter. Posts from people who are not members are discarded by default; each list can instead hold them for a moderator, or accept them when the sender is verified.
- Rewrites every message so nothing about the poster leaks unless they chose to show it: `From: "Name via List"`, sanitised HTML, stripped metadata on images embedded in the message, list headers, threading against each recipient's own copy. A member with no name appears as "A member", never as their address or part of it, and names that present as a role (Moderator, Admin, Owner and similar) are refused.
- Delivers through a durable outbox with one idempotency key per recipient, so a crash or retry cannot double-send.
- Suppresses delivery to addresses that hard-bounce or complain.
- **A public homepage on the root of the deployment** (the subdomain you host it on): one indexable page saying what the place is, with the title, search description, heading and intro editable in admin settings. Every other public page stays `noindex`.
- **Joining from a website.** A plain HTML form posts to Parley, the visitor confirms by email (double opt-in), and every join leaves a consent record. Nothing about a person is stored until they press Confirm. Every message footer carries a signed unsubscribe link, and the mail client's one-click unsubscribe works.

- **Sign-in** by emailed link (one press, single use, 15 minutes; an owner's or moderator's link also needs the browser that asked for it), or by **passkey**: fingerprint, face or device PIN, added from My account. The email link always still works, so a lost device never locks anyone out. Passkeys need an https address and are the only thing that runs a script (one small file, on the sign-in pages and My account only).
- **Optional two-step sign-in.** An authenticator app (QR code), a hardware security key, or both; ten recovery codes so a lost phone is never a lockout; an owner can reset someone who has lost everything.
- **Admin** (server-rendered, no JavaScript): members, approvals, roles, held-post moderation (approve, reject, block sender), settings, CSV import and export, a per-person data download and erasure, and an email-setup check that reads your DNS and asks Resend whether the API key works, the domain is verified and receiving, and the webhook has been called.
- **A modern look that is yours.** One design system across the web app: avatars, previews in the archive, a two-level menu, cards and sticky save bars. It follows each visitor's device into **dark mode** automatically (they can also pick Auto, Light or Dark from the footer), and an owner makes it match their brand under **Settings**: choose a brand colour and the buttons, links, highlights, avatars and dark palette are all derived from it with AA-checked contrast, plus corner style, typeface (system fonts only), top-bar style and background tone. Everything reaches the browser as a stylesheet, so there is still no JavaScript and the CSP stays strict.
- **Delivery modes.** Each member chooses: every message, a daily digest, a weekly digest, or web only. Digests list the threads first, hide quoted replies and link to the archive. New members start on the daily digest.
- **Archive** with threads, search and folded quoted text. Members-only by default (`noindex`); a list can make it public. Message bodies show as plain text and attachments only ever download.
- **Organisers are told.** Moderators are emailed when posts are held and when people wait for approval (each at most hourly); owners are emailed when list mail fails for good. Email setup shows how delivery is going and can retry a failed post. Held posts are deleted after 30 days (per list); nobody is bounced.
- **Looks after your data.** Daily checked backups, a `parley backup` command, and numbered database upgrades that keep a copy of the database first. See [`docs/OPERATIONS.md`](docs/OPERATIONS.md).

Privacy-first defaults throughout: addresses hidden, remote images blocked, members-only archive, invite-only joining.

## Run it

The image is published to GitHub Container Registry when a version tag is pushed (the latest is `v0.8.0`):

```
docker pull ghcr.io/grantstephens/parley:0.8.0
```

Each release also moves the `0.7` and `latest` tags; pin a full version in production. The step-by-step guide, from an empty server to a working list, is at <https://parley.hub13.xyz/self-hosting/>.

[`deploy/compose.example.yml`](deploy/compose.example.yml) is an example stack for Portainer or `docker compose`, for a single instance behind a reverse proxy and Cloudflare. Configuration is by environment variable:

| Variable | Meaning |
| --- | --- |
| `PARLEY_BASE_URL` | Public HTTPS address of the service (required) |
| `RESEND_API_KEY` | Resend API key (required). In Resend: **API Keys**, Create API Key, permission **Full access** (Parley reads the mail Resend receives as well as sending; a Sending-access key is not enough). Starts `re_` and is shown once |
| `RESEND_WEBHOOK_SECRET` | The `whsec_…` signing secret of your Resend webhook (required). In Resend: **Webhooks**, open your webhook, copy its **Signing secret** |
| `PARLEY_LINK_KEY` | Signs the unsubscribe, manage and confirm links: base64, at least 32 bytes (`openssl rand -base64 32`). Required. Keep it: changing it breaks links already in inboxes |
| `PARLEY_LINK_KEY_PREVIOUS` | The old key while rotating; it verifies old links but never signs |
| `PARLEY_TRUST_PROXY_HEADER` | Header your one trusted proxy sets to the visitor's address, e.g. `CF-Connecting-IP`. Without it every visitor looks like the proxy and the per-visitor sign-up limit becomes one global limit (the server warns at start) |
| `PARLEY_TURNSTILE_SECRET` | Optional. The secret key of a [Cloudflare Turnstile](https://developers.cloudflare.com/turnstile/) widget. When set, the public sign-up form is refused unless it carries a token Cloudflare accepts, which stops bots filling it with other people's addresses. See "The sign-up form" below |
| `PARLEY_TURNSTILE_SITEKEY` | Optional. The widget's public site key. Only used to fill in the copy-paste form in the admin; the check works without it |
| `PARLEY_TURNSTILE_VERIFY_URL`, `PARLEY_TURNSTILE_SCRIPT_URL` | Optional. Use a Turnstile-compatible service instead of Cloudflare: where Parley checks tokens, and the script the copy-paste form loads. Defaults are Cloudflare's |
| `PARLEY_SHADOW_URL`, `PARLEY_SHADOW_SITEKEY`, `PARLEY_SHADOW_SECRET` | Optional, all three or none. A second checker tried out beside Turnstile, which never changes what a visitor sees. See "The sign-up form" below |
| `*_FILE` variants | `RESEND_API_KEY_FILE`, `RESEND_WEBHOOK_SECRET_FILE`, `PARLEY_LINK_KEY_FILE`, `PARLEY_LINK_KEY_PREVIOUS_FILE`, `PARLEY_TURNSTILE_SECRET_FILE`, `PARLEY_SHADOW_SECRET_FILE` read the secret from a file (Docker/Portainer secrets) |
| `PARLEY_DB` | SQLite path (`/data/parley.db` in the image) |
| `PARLEY_ADDR` | Listen address (`0.0.0.0:8080` in the image) |
| `PARLEY_OWNER_EMAIL` | Who owns the first list. On first start, when the database has no list, Parley creates one (slug `parley`, named "Parley", with the address `list@` plus the host of `PARLEY_BASE_URL`) and makes this address its owner, so you can sign in at once. Recommended; without it nobody can sign in until you add an owner. The list's name, subject prefix and address are then edited under **Settings** |
| `PARLEY_ACCENT` | Optional starting brand colour as a hex value like `#c8402a` (the default). Everything else (surfaces, links, avatars, dark mode) is derived from it. It is the fallback: a colour chosen under **Settings** in the admin wins. The theme reaches the browser as a generated stylesheet, since the CSP forbids inline styles |
| `PARLEY_BACKUP_DIR` | Where the server keeps a daily, checked backup of the database (`/data/backups` in the image; empty turns it off) |
| `PARLEY_BACKUP_KEEP` | How many daily backups to keep (default 14) |

### Setting up Resend

Parley sends and receives all mail through [Resend](https://resend.com), so it needs four things there. The step-by-step version, with the DNS details, is at <https://parley.hub13.xyz/self-hosting/>.

1. **A verified domain.** **Domains**, Add Domain, using the host of `PARLEY_BASE_URL` (for `https://lists.example.org` that is `lists.example.org`: the first list's address is `list@` that host). Add the DNS records Resend shows and wait for the domain to read Verified. If you later change the list's address under **Settings**, its domain needs to be a verified Resend domain too.
2. **Receiving turned on** for that domain: its details page has a Receiving switch, and a dialog shows the MX record to add. If the name already has MX records for real mailboxes, use a subdomain for the list instead.
3. **An API key** with Full access (`RESEND_API_KEY`).
4. **A webhook** pointing at `https://<your host>/webhooks/resend` with the events `email.received`, `email.sent`, `email.delivered`, `email.bounced` and `email.complained`; its signing secret is `RESEND_WEBHOOK_SECRET`.

Once Parley is running, the admin's **Email setup** page checks each of these against Resend and tells you what is missing.

### Running a list

The web app manages **one list** per installation for now: there is no list picker and no "create a list" screen. The data model can hold several lists and the command line can create more, but that is not a supported way to run Parley yet; multiple lists will come as a feature later.

A fresh installation creates its list on first start, owned by `PARLEY_OWNER_EMAIL`. Open `https://<your host>/signin`, enter the owner address and follow the emailed link. The **Members** page then lists what is left to do: give the list its own name and subject prefix, check its address, all under **Settings**, and add your own name under **My account**. If you started without `PARLEY_OWNER_EMAIL`, add an owner from the command line (in the container: `docker exec parley /parley ...`):

```
parley member add parley you@example.org --role owner
```

`parley setup` still exists for a database with no list (it is what first start does, with your own name and slug: `parley setup "The Club" club@lists.example.org you@example.org`; leave out the slug and it is made from the name), and it refuses if the installation already has one. Everything else is in the admin: write the privacy notice and choose how people join under **Settings**, check your DNS and your Resend connection under **Email setup**, add or import people under **Members** and **Import**. New lists are invite-only and need a privacy notice before they take public sign-ups.

The command line stays for scripting and for when you can't sign in:

```
parley list set parley --notice-file notice.txt --join open     # open | approval | invite
parley list show parley
parley member add parley dave@example.org --name Dave --role moderator
parley member list parley                                       # people waiting for approval come first
parley member approve parley priya@example.org
parley member remove parley dave@example.org
```

Background jobs run inside the server: the outbox every 5 seconds, digests and moderator notices every minute (a digest missed while the server was down goes out when it starts again), and clean-up of expired held posts and sessions every hour.

**Upgrading.** The schema is version 1 and there are no migrations yet: back up the database, then run the new image. A database made by a different schema version is refused rather than half-used; a release that needs a migration will say so in its notes.

### The sign-up form

Put this on any static site. It works without JavaScript unless you turn on the Turnstile check below; `website` is a honeypot that real visitors never fill in, so keep it hidden.

```html
<form method="post" action="https://lists.example.org/lists/parley/subscribe">
  <label>Email <input type="email" name="email" required></label>
  <label>Name (optional) <input type="text" name="name"></label>
  <label><input type="checkbox" name="consent" value="1" required>
    I agree to receive this list's email and have read how my address is used.</label>
  <input type="text" name="website" tabindex="-1" autocomplete="off" hidden>
  <button type="submit">Join</button>
</form>
```

The visitor is sent to a "check your email" page, whether or not the address is already on the list.

**Stopping bots.** A bot can post straight to this address, so a defence has to live here, not on your site. Parley's built-in limits cap the damage (see "Sign-up form abuse" in [`docs/OPERATIONS.md`](docs/OPERATIONS.md)); to stop it at the door, turn on Cloudflare Turnstile:

1. In the Cloudflare dashboard, **Turnstile**, add a widget for the site that holds the form (its hostname, not Parley's). Copy the site key and the secret key.
2. Set `PARLEY_TURNSTILE_SECRET` on Parley (and, optionally, `PARLEY_TURNSTILE_SITEKEY`), then restart. The admin's copy-paste form now includes the widget.
3. Add the widget to the form on your site, inside the `<form>`, and load Cloudflare's script. The form needs JavaScript from then on:

```html
<div class="cf-turnstile" data-sitekey="YOUR_SITE_KEY"></div>
<script src="https://challenges.cloudflare.com/turnstile/v0/api.js" async defer></script>
```

If your site sends a content security policy, allow `https://challenges.cloudflare.com` in `script-src` and `frame-src`. A request without a valid token gets "We couldn't check that you're a person" and nothing is sent. A request that fills the hidden `website` field still gets the usual "check your email" answer without Cloudflare being asked. If Cloudflare cannot be reached, sign-ups are refused rather than let through.

**Trying another checker in shadow.** To see how detomate would have judged your sign-ups without trusting it yet, set `PARLEY_SHADOW_URL` (the service's base address), `PARLEY_SHADOW_SITEKEY` and `PARLEY_SHADOW_SECRET`, and add the two lines the admin's copy-paste form now shows (a `<div class="detomate">` inside the form and its script after it; allow the service's origin in your content security policy's `script-src` and `frame-src`). Parley sends it each sign-up's token, waits at most 1.5 seconds, and ignores whatever it answers: nothing is refused or changed by it. When someone confirms, Parley tells it that sign-up was a real person. No email address, name or visitor IP address is sent.

### Cloudflare

Behind Cloudflare, exempt `POST /webhooks/resend` and `POST /u/*` from bot protection and managed challenges (mail providers and mail clients cannot solve a challenge), bypass the cache for `/c/`, `/u/`, `/m/`, `/r/`, `/a/`, `/signin`, `/me`, `/admin` and `/lists/`, and turn off Email Address Obfuscation and Rocket Loader for the host.

## Try it with demo data

`cmd/demoseed` builds a demonstration database: a made-up allotment society with 13 members, a few weeks of threaded posts, two held posts and a logo, all through the real pipeline. Every name and address is fictional.

```
go run ./cmd/demoseed -db demo.db
```

It prints the command to run Parley on that database and a cookie to paste into the browser console to be signed in as the owner (a demo list cannot send the usual emailed sign-in link). Nothing in it sends real mail. The same data produced the screenshots on the website.

## Website

The public site at <https://parley.hub13.xyz> (what it is, who it is for, a self-hosting guide, FAQ) is static HTML in [`website/`](website/), ready for Cloudflare Pages. See [`website/README.md`](website/README.md) for how to deploy and edit it.

## Develop

```
go vet ./... && go test ./... -race
go build ./cmd/parley
```

Go 1.27 or newer. The core rules live in `listcore`, which imports no database driver, provider or web framework; `store/sqlite` and `provider/resend` implement its interfaces. See [`CONTRIBUTING.md`](CONTRIBUTING.md) for the rules of the road, [`docs/OPERATIONS.md`](docs/OPERATIONS.md) for running a server, [`docs/HANDOFF.md`](docs/HANDOFF.md) for the current state, known gaps and how to run the experiments, and [`SECURITY.md`](SECURITY.md) to report a vulnerability. [`CHANGELOG.md`](CHANGELOG.md) lists what changed in each release.

**Never commit keys.** `.env` is ignored; real values belong in your environment or in Docker secrets.

## Licence

[AGPL-3.0](LICENSE).
