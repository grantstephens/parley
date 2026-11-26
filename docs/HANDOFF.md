# Parley: handoff notes

Read this first if you are a Claude session (or a person) picking the project up on another machine. Everything decided is in the spec and the plans; this file holds the context that lived only in conversations.

## State (26 Nov 2026)

- **M1 (core pipeline) and M1b (Resend adapter) are built**, on branch `m1b-resend-adapter` (branched from `m1-core-pipeline`). Neither branch is merged or pushed. `.git` is deliberately not synced between machines (Syncthing excludes it): the history lives on the machine that made it.
- **Spec:** `Discussion list app — spec (draft).md`. Decision 1 is **Resend**; the "Results: Resend" and "Resend decoder rules" sections hold what was measured. Mailgun is the documented fallback.
- **Plans:** `docs/superpowers/plans/2026-11-26-m1-core-pipeline.md` and `...-m1b-resend-adapter.md`. Future ideas live in `docs/future-ideas.md`.
- Product name is **Parley**. Scope: discussion list first; minutes, agendas and meetings come later.

## Running it

`cmd/parley` serves `POST /webhooks/resend` and runs the outbox loop every 5 s. Environment: `RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET` (`whsec_…`), `PARLEY_BASE_URL`, and optionally `PARLEY_DB` (default `parley.db`) and `PARLEY_ADDR` (default `127.0.0.1:8080`). It refuses to start without the first three. There is no way yet to create lists or members except in code: lists and members are added by hand through `store/sqlite`.

To receive real mail locally, expose the port (`tailscale funnel --bg 8080`, needs the `funnel` node attribute in the ACL) and create a Resend webhook for that URL with the events `email.received`, `email.sent`, `email.delivered`, `email.bounced`, `email.complained`. Delete the webhook and stop the tunnel afterwards: the URL is public and scanners find it within seconds.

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

- Whether the free tier's 100-a-day cap pauses receiving (we went past 100 and nothing stopped). Ask Resend or read the usage page. A paid plan is needed for any real list.
- `?html_format=cid` is requested on inbound mail but its effect is unverified: the spike mails had no HTML. Inline images may arrive as `data:` URIs.
- Real complaint events could not be triggered; suppression is built from permanent bounces and complaints but only the bounce path was exercised.
- Outlook, Yahoo and Apple Mail inbound and outbound threading; Gmail and Google Workspace were checked.
- Mail to `list+anything@domain` (subaddress commands such as `+join`) is delivered by Resend intact but dropped by `Ingest` as an unknown list. Commands are a later milestone.
- Resend does not report the envelope sender, so a bounce with an ordinary From and no DSN markers is not recognised as one.
- **The unsubscribe and manage links `cmd/parley` puts in footers are placeholders**: the pages do not exist and the URLs are unsigned member ids. Do not deploy before magic-link signing exists (M2).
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
