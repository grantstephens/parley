# Parley

A self-hostable discussion mailing list for small non-profit groups: members email a list address, everyone subscribed receives it, replies go back to the group. One Go binary, SQLite, and a transactional email provider (Resend) carrying the mail.

> **Status: pre-release, not ready for real use.** The mail pipeline works (inbound, authorisation, rewrite, durable delivery, delivery events). **Joining and unsubscribing do not exist yet**: the links in message footers are placeholders and members can only be added from code. Do not point a real list at it. The design for the joining work is in [`docs/superpowers/specs/2026-11-26-m2a-joining-design.md`](docs/superpowers/specs/2026-11-26-m2a-joining-design.md).

## What it does today

- Receives mail through Resend's signed (Svix) webhooks and checks the sender really is who they claim to be before relaying anything.
- Holds unauthorised posts for moderation instead of bouncing them (no backscatter).
- Rewrites every message so nothing about the poster leaks unless they chose to show it: `From: "Name via List"`, sanitised HTML, stripped image metadata, list headers, threading against each recipient's own copy.
- Delivers through a durable outbox with one idempotency key per recipient, so a crash or retry cannot double-send.
- Suppresses delivery to addresses that hard-bounce or complain.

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
| `RESEND_API_KEY_FILE`, `RESEND_WEBHOOK_SECRET_FILE` | Read the secret from a file instead (Docker/Portainer secrets) |
| `PARLEY_DB` | SQLite path (`/data/parley.db` in the image) |
| `PARLEY_ADDR` | Listen address (`0.0.0.0:8080` in the image) |

Create a Resend webhook pointing at `https://<your host>/webhooks/resend` with the events `email.received`, `email.sent`, `email.delivered`, `email.bounced` and `email.complained`, and set the domain's MX records as Resend instructs.

Behind Cloudflare, exempt `POST /webhooks/resend` (and later `POST /u/*`) from bot protection and managed challenges, bypass the cache for the token pages, and turn off Email Address Obfuscation and Rocket Loader for the host.

## Develop

```
go vet ./... && go test ./... -race
go build ./cmd/parley
```

Go 1.27 or newer. The core rules live in `listcore`, which imports no database driver, provider or web framework; `store/sqlite` and `provider/resend` implement its interfaces. See [`docs/HANDOFF.md`](docs/HANDOFF.md) for the current state, known gaps and how to run the experiments, and the specification for the intent.

**Never commit keys.** `.env` is ignored; real values belong in your environment or in Docker secrets.

## Licence

[AGPL-3.0](LICENSE).
