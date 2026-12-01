# Parley

A self-hostable discussion mailing list for small non-profit groups: members email a list address, everyone subscribed receives it, replies go back to the group. One Go binary, SQLite, and a transactional email provider (Resend) carrying the mail.

> **Status: pre-release.** The mail pipeline works (inbound, authorisation, rewrite, durable delivery, delivery events) and people can join from a website, confirm by email and leave with one click. There is no admin UI yet (lists and members are managed with the `parley` command), no moderation queue, no digests and no archive. It has not had a live run against real inboxes: see [`docs/superpowers/plans/m2a-live-run.md`](docs/superpowers/plans/m2a-live-run.md) before trusting it with a real list.

## What it does today

- Receives mail through Resend's signed (Svix) webhooks and checks the sender really is who they claim to be before relaying anything.
- Holds unauthorised posts for moderation instead of bouncing them (no backscatter).
- Rewrites every message so nothing about the poster leaks unless they chose to show it: `From: "Name via List"`, sanitised HTML, stripped image metadata, list headers, threading against each recipient's own copy.
- Delivers through a durable outbox with one idempotency key per recipient, so a crash or retry cannot double-send.
- Suppresses delivery to addresses that hard-bounce or complain.
- **Joining from a website.** A plain HTML form posts to Parley, the visitor confirms by email (double opt-in), and every join leaves a consent record. Nothing about a person is stored until they press Confirm. Every message footer carries a signed unsubscribe link, and the mail client's one-click unsubscribe works.

Privacy-first defaults throughout: addresses hidden, remote images blocked, members-only archive, invite-only joining.

## Run it

The image is published to GitHub Container Registry from tagged releases:

```
ghcr.io/grantstephens/parley:<version>
```

[`deploy/compose.example.yml`](deploy/compose.example.yml) is an example stack for Portainer or `docker compose`, for a single instance behind a reverse proxy and Cloudflare. Configuration is by environment variable:

| Variable | Meaning |
| --- | --- |
| `PARLEY_BASE_URL` | Public HTTPS address of the service (required) |
| `RESEND_API_KEY` | Resend API key (required) |
| `RESEND_WEBHOOK_SECRET` | The `whsec_…` signing secret of your Resend webhook (required) |
| `PARLEY_LINK_KEY` | Signs the unsubscribe, manage and confirm links: base64, at least 32 bytes (`openssl rand -base64 32`). Required. Keep it: changing it breaks links already in inboxes |
| `PARLEY_LINK_KEY_PREVIOUS` | The old key while rotating; it verifies old links but never signs |
| `PARLEY_TRUST_PROXY_HEADER` | Header your one trusted proxy sets to the visitor's address, e.g. `CF-Connecting-IP`. Without it every visitor looks like the proxy and the per-visitor sign-up limit becomes one global limit (the server warns at start) |
| `*_FILE` variants | `RESEND_API_KEY_FILE`, `RESEND_WEBHOOK_SECRET_FILE`, `PARLEY_LINK_KEY_FILE`, `PARLEY_LINK_KEY_PREVIOUS_FILE` read the secret from a file (Docker/Portainer secrets) |
| `PARLEY_DB` | SQLite path (`/data/parley.db` in the image) |
| `PARLEY_ADDR` | Listen address (`0.0.0.0:8080` in the image) |

Create a Resend webhook pointing at `https://<your host>/webhooks/resend` with the events `email.received`, `email.sent`, `email.delivered`, `email.bounced` and `email.complained`, and set the domain's MX records as Resend instructs.

### Running a list

There is no admin UI yet, so lists are managed with the same binary (in the container: `docker exec parley /parley ...`):

```
parley list create club "The Club" club@lists.example.org
parley list set club --notice-file notice.txt --join open     # open | approval | invite
parley list show club
parley member add club dave@example.org --name Dave --role moderator
parley member list club                                       # people waiting for approval come first
parley member approve club priya@example.org
parley member remove club dave@example.org
```

A list takes public sign-ups only with a privacy notice (`--notice-file`): it is shown on the confirm page and its version is recorded with every consent. New lists are invite-only.

### The sign-up form

Put this on any static site. It works without JavaScript; `website` is a honeypot that real visitors never fill in, so keep it hidden.

```html
<form method="post" action="https://lists.example.org/lists/club/subscribe">
  <label>Email <input type="email" name="email" required></label>
  <label>Name (optional) <input type="text" name="name"></label>
  <label><input type="checkbox" name="consent" value="1" required>
    I agree to receive this list's email and have read how my address is used.</label>
  <input type="text" name="website" tabindex="-1" autocomplete="off" style="position:absolute;left:-9999px" aria-hidden="true">
  <button type="submit">Join</button>
</form>
```

The visitor is sent to a "check your email" page, whether or not the address is already on the list.

### Cloudflare

Behind Cloudflare, exempt `POST /webhooks/resend` and `POST /u/*` from bot protection and managed challenges (mail providers and mail clients cannot solve a challenge), bypass the cache for `/c/`, `/u/`, `/m/` and `/lists/`, and turn off Email Address Obfuscation and Rocket Loader for the host.

## Develop

```
go vet ./... && go test ./... -race
go build ./cmd/parley
```

Go 1.27 or newer. The core rules live in `listcore`, which imports no database driver, provider or web framework; `store/sqlite` and `provider/resend` implement its interfaces. See [`docs/HANDOFF.md`](docs/HANDOFF.md) for the current state, known gaps and how to run the experiments, and the specification for the intent.

**Never commit keys.** `.env` is ignored; real values belong in your environment or in Docker secrets.

## Licence

[AGPL-3.0](LICENSE).
