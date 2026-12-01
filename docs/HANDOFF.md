# Parley: handoff notes

Read this first if you are a Claude session (or a person) picking the project up on another machine. Everything decided is in the spec and the plans; this file holds the context that lived only in conversations.

## State (1 Dec 2026)

- **M1 (core pipeline), M1b (Resend adapter) and M2a (joining through a website) are built.** M1 and M1b are merged to `main` and pushed to the public repo `grantstephens/parley`; M2a is on branch `m2a-joining` until merged. `.git` is deliberately not synced between machines (Syncthing excludes it): the history lives on the machine that made it.
- **Spec:** `Discussion list app — spec (draft).md`. Decision 1 is **Resend**; the "Results: Resend" and "Resend decoder rules" sections hold what was measured. Mailgun is the documented fallback.
- **Designs and plans:** `docs/superpowers/specs/` (M2a joining; site design: the Noticeboard look, the calm rule, tokens) and `docs/superpowers/plans/` (M1, M1b, M2a, and `m2a-live-run.md`, the manual acceptance run that has NOT been done yet). Future ideas live in `docs/future-ideas.md`.
- **Next, in the spec's order:** M2b (magic-link sign-in, admin identity, CSV import/export), then M3 (permissions, moderation queue, delivery modes, digests), then M4 (archive). M3 and M4 both need sign-in, so M2b comes first.
- Product name is **Parley**. Scope: discussion list first; minutes, agendas and meetings come later.

## Running it

`cmd/parley` serves `POST /webhooks/resend` and runs the outbox loop every 5 s. Environment: `RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET` (`whsec_…`), `PARLEY_BASE_URL`, and optionally `PARLEY_DB` (default `parley.db`) and `PARLEY_ADDR` (default `127.0.0.1:8080`). It refuses to start without those and without `PARLEY_LINK_KEY` (base64, 32+ bytes; signs every link). Set `PARLEY_TRUST_PROXY_HEADER` (e.g. `CF-Connecting-IP`) behind a proxy or the per-visitor sign-up limit is global; the server warns if you forget. Lists and members are managed with the CLI (`parley list ...`, `parley member ...`; see the README); there is no admin UI yet.

To receive real mail locally, expose the port (`tailscale funnel --bg 8080`, needs the `funnel` node attribute in the ACL) and create a Resend webhook for that URL with the events `email.received`, `email.sent`, `email.delivered`, `email.bounced`, `email.complained`. Delete the webhook and stop the tunnel afterwards: the URL is public and scanners find it within seconds.

**Container and release.** `Dockerfile` builds a static non-root image (distroless, amd64 and arm64 in CI); `deploy/compose.example.yml` is the Portainer/Compose example. `.github/workflows/ci.yml` vets, tests and builds on every push and PR; `release.yml` runs the same checks on a `vX.Y.Z` tag and publishes `ghcr.io/<owner>/parley` with the workflow's own token (no personal token anywhere). Actions are pinned to commit SHAs; bump them deliberately. The first published package may be private: set it to public in the package's settings if wanted. This machine's Docker has no buildx and no bridge networking, so the multi-arch build is only exercised in CI; a single-platform build was run and hardened-run locally. Image extras: `parley version`, `parley healthcheck` (the container's HEALTHCHECK) and `GET /healthz`, plus `*_FILE` variants for the secrets.

Live smoke test (sends 2 real messages to Resend's `delivered@resend.dev` sink, which count against the daily quota): `set -a; . ./.env; set +a; LIVE_FROM=list@yourdomain go test -tags live ./provider/resend -run Live -v`.

Experiment tools in `spike/`: `recv` (capture-only webhook receiver with a `mode` control file to provoke retries), `smtp` (raw SMTP sender for forged headers, long References, big attachments), `send` (one message through Resend or Mailgun). Captures go to `~/parley-captures`, outside Syncthing. Never save captures under `spike/captures/`.

## Things learned the hard way (all in the spec or tests too)

- Resend **replaces our Message-ID**. The outbox records the real one from the `email.sent` event and replies are threaded against each recipient's own copy (`Store.MailboxMessageIDs`).
- Resend's raw inbound mail has **no Return-Path**, so there is no envelope sender; the decoder falls back to the header From, otherwise `IsLoop` drops every post.
- Resend's `headers` object encodes repeated headers as a JSON string a sender can imitate, so headers come from the raw message's header block, and auth only from the `authentication` object (`dmarc == pass`).
- `Idempotency-Key` on `/emails/batch` covers the whole request, so the sender uses one `POST /emails` per outbox item instead (8 requests a second).
- Resend answers `403` to requests without a `User-Agent`.
- A batch with one invalid address fails whole. Not an issue while sends are per item.

## Not verified, or known gaps

- **Interim default delivery mode is `all`, not the spec's daily digest** (spec decision 6). Digests are M3 and only `all`-mode members are sent posts, so a daily default would have members who join (web form or CLI) confirm and then silently receive nothing. `listcore.NewList` carries a comment; switch it back to `ModeDaily` when M3 ships digests, and make the join/manage pages offer a choice then.
- Whether the free tier's 100-a-day cap pauses receiving (we went past 100 and nothing stopped). Ask Resend or read the usage page. A paid plan is needed for any real list.
- Inline images: verified. The decoder requests `?html_format=cid`; Resend then returns `<img src="cid:logo1">` and the attachment with `content_id: "<logo1>"` (brackets stripped by the decoder). Without the parameter the HTML embeds `data:` URIs.
- Real complaint events could not be triggered; suppression is built from permanent bounces and complaints but only the bounce path was exercised.
- **Suppression has no undo and no admin view.** A hard bounce or complaint stops delivery to that address (they keep membership and can still post) until someone deletes the row in `suppressions`. Nothing tells the member or a moderator.
- **Retries:** an outbox item gets 7 attempts with waits of 30s, 2m, 10m, 1h, 4h, 8h (13h12m, inside Resend's 24 h idempotency window), then goes terminal `failed`. Account-level errors (401, 403: revoked key, lapsed domain) are retried, not abandoned, and stop the rest of the batch. Daily or monthly quota errors count as attempts, so a quota that stays exhausted for 13 hours loses the post: watch the logs, send failures are logged at Warn (`send failed`, with the outbox id).
- **Webhook work is synchronous.** `email.received` fetches the mail, downloads attachments and ingests before answering, on a context that survives Svix hanging up (Svix's endpoint timeout is believed to be about 15 s, unverified) and is capped at 5 minutes, 25 MB per attachment and 40 MB in total. Retries are idempotent. A queue-backed worker would be the proper fix for big attachments over a slow uplink.
- Copy IDs: outbox rows are acknowledged per chunk of 8 sends so `email.sent` events find their row; if a `CompleteOutbox` is ever lost, the replayed send fires no new event and that recipient's copy ID is never recorded (replies from them then start a new thread). Backfill with `GET /emails/{id}` is not built.
- Smaller known gaps from the M1b review: a `409 invalid_idempotent_request` (mail already sent, body differs on retry) marks the row failed; a malformed header line truncates the parsed header set; non-ASCII display names in `From` are untested against Resend; attachments are re-encoded per recipient; shutdown closes the store before in-flight work finishes; signed CDN URLs can appear in error logs; the attachments listing is read as one page.
- Outlook, Yahoo and Apple Mail inbound and outbound threading; Gmail and Google Workspace were checked.
- Mail to `list+anything@domain` (subaddress commands such as `+join`) is delivered by Resend intact but dropped by `Ingest` as an unknown list. Commands are a later milestone.
- Resend does not report the envelope sender, so a bounce with an ordinary From and no DSN markers is not recognised as one.
- **Joining (M2a) has had no live run.** All of it is tested against fakes and a real SQLite, and the binary was smoke-tested, but no real confirmation mail has gone through Resend to a real inbox. Do `docs/superpowers/plans/m2a-live-run.md` first. Known gaps: no admin alert when someone waits for approval; no welcome mail; no erasure or per-member export; the rate limiter is in-process (single replica); confirmation mails count against Resend's 100-a-day free cap (a 100-a-day per-list budget limits the damage); an address on a list that has since been closed to joining can still unsubscribe but not rejoin.
- The Mailgun adapter is not built (the M1 decoder under `provider/mailgun` still works for fixtures). Its account is gated to 9 recipients per call and has no send idempotency.
- Secrets: the old Mailgun and Resend keys were exposed in a session transcript; confirm they are revoked. Keys live only in a gitignored `.env`.

## Review findings deliberately deferred (so they are not lost)

From the M1 Opus review; each is outside M1/M1b:
- Link and token signing for unsubscribe and manage pages, and what those pages may reveal (M2). The pipeline takes a `Links` function.
- Alternate (confirmed) addresses per member (M2).
- Inline images in digests when the archive is members-only (decide in M3).
- Archive retention policy (none defined; held messages auto-delete after 30 days).
- Private replies to a poster are not designed (From and Reply-To are both the list).
- The Mailgun decoder parses the body before checking the signature (temp files are cleaned up); it needs an IP allowlist or rate limit if Mailgun is ever served directly.

## Working preferences

The owner's global instructions ask for short, punchy replies, swearing and sass, and no narrating diffs. The project `AGENTS.md` at `~/sync/Code` says: Syncthing may deliver edits from another machine, so ask before reverting uncommitted diffs you did not make, and flag `*.sync-conflict-*` files instead of deleting them.
