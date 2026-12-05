# Parley: handoff notes

Read this first if you are a Claude session (or a person) picking the project up on another machine. Everything decided is in the spec and the plans; this file holds the context that lived only in conversations.

## State (5 Dec 2026)

- **Everything in the spec is built** and on `main` of the public repo `grantstephens/parley`; the latest release is **v0.4.0** (image `ghcr.io/grantstephens/parley`, linux/amd64 and arm64). `CHANGELOG.md` lists what each version changed. `.git` is deliberately not synced between machines (Syncthing excludes it): the history lives on the machine that made it.
- **A first instance is up (`mail.pkcycleforum.org.uk`) but Parley has not yet carried a real group's mail.** Everything is tested against fakes and a real SQLite, and parts have been run against real Resend. Work through `docs/LIVE-RUN.md` before moving a real group over; it is the acceptance checklist for v1. Operating it (upgrades, backups, restore, logs): `docs/OPERATIONS.md`.
- **Spec:** `Discussion list app — spec (draft).md`. Decision 1 is **Resend**; the "Results: Resend" and "Resend decoder rules" sections hold what was measured. Mailgun is the documented fallback.
- **Designs and plans:** `docs/superpowers/specs/` (M2a joining; site design: the Noticeboard look, the calm rule, tokens) and `docs/superpowers/plans/` (M1, M1b, M2a, M2b to M6, and `m2a-live-run.md`). Future ideas live in `docs/future-ideas.md`.
- Product name is **Parley**. Scope: discussion list first; minutes, agendas and meetings come later.

### Rulings made while building M2b to M6 (the owner was away)

1. **No Preact/Node.** The admin, member area and archive are server-rendered Go templates in the Noticeboard look with no JavaScript and the same strict CSP. Spec decision 2 asked for a Preact admin. Cost if wrong: rewrite the views; `listcore` underneath is unchanged.
2. **Archive bodies are plain text** (quotes folded in `<details>`), never HTML, so no sandboxed frame or second origin is needed. Inline images and formatting are not shown in the archive; attachments download only (fixed type, `nosniff`, sandbox CSP).
3. **Default delivery mode is the daily digest again** (spec decision 6), now digests exist. The manage page and `/me` let members choose.
4. **No first-run web wizard**: `parley setup` creates the first list and owner. **No email commands** (`+join`, `+digest-*`): not built. Superseded in part: on first start the server creates the first list from `PARLEY_BASE_URL` (address `list@<host>`) and `PARLEY_OWNER_EMAIL`.
5. **Owner and moderator sign-in links are bound to the requesting browser** (cookie hash in the token); member links are not, because people open mail on another device. Consequence: a member sign-in is open to "login CSRF" (an attacker lures them into signing in as the attacker); judged low risk, no data is entered on that session that matters.
6. **Sessions**: 256-bit random id, only its SHA-256 stored, 14 days, `HttpOnly`, `SameSite=Lax`, `__Host-` prefixed over HTTPS; every POST needs the session CSRF token and a same-origin request.
7. **Live quote trimming** (per list, off by default) trims the text and rebuilds the HTML part from it, because the original HTML would still carry the quotes. Every list post and digest goes out as text plus HTML, so footer links show as link text; the text part keeps the full addresses.
8. **Erasure** is org-wide and available to a list's owner for anyone with a row on that list; an owner must be demoted first. A suppressed address stays in `suppressions` after erasure (needed to keep not mailing it).
9. **Reconfirmation of imported members** uses a separate status (`pending_confirmation`) and `/r/{token}` links (14 days).
10. **Held-post notices** go to every active owner and moderator, at most hourly per list.
12. **Two-step sign-in (v0.6)** is per person and optional, and only after the emailed link: `Auth.UseLoginLink` consumes the link without a session, `TwoFactor` holds the half-signed-in member in memory (cookie `parley_2fa`, ten minutes, five tries, ten an hour per member) until `VerifyCode` (TOTP or recovery code) or `FinishSecurityKey` succeeds. Security keys are `passkeys` rows with `kind='security_key'`: cross-platform, user verification discouraged, never usable for passkey sign-in. TOTP is RFC 6238 written in `listcore/totp.go` against the RFC's vectors (no dependency); the QR is drawn as inline SVG from `skip2/go-qrcode`'s bitmap, because the CSP allows neither images from elsewhere nor script. Recovery codes are 80 bits, hashed. Secrets sit in the database unencrypted on purpose: encrypting with the link key would break on key rotation. Passkeys skip the second step. Owners can reset another member's.
11. **Passkeys (v0.6)** are discoverable credentials checked by `go-webauthn`, always beside the emailed link, never instead of it. They are the one exception to "no JavaScript": `static/passkeys.js`, loaded only by the sign-in page and My account, whose CSP alone adds `script-src 'self'` and `connect-src 'self'` (`withOwnScript`). The relying-party id is the host of `PARLEY_BASE_URL`; on http (other than localhost) passkeys switch themselves off with a log line. The challenge between begin and finish lives in memory (single instance, five minutes, used once). The user handle is `m` + the member id. Registration emails the account owner. Tests use `virtualwebauthn`; the browser path was checked once against Chromium's virtual authenticator.

### Opus review of M2b to M6 (1 Dec 2026): fixed and deferred

Fixed, each with a regression test: a moderator could download a member's data from every list (now owner-only and scoped to the list); quote splitting was quadratic and one 4 MB reply could stall the jobs loop (now linear); posts approved from the queue after a digest were never digested (digest cursors now count `messages.seq`, assigned when a post is accepted); one failing moderator address made the others get a notice every minute (stable send IDs, one success closes the hour); an alternate address could become another member's primary (joins and admin-adds now resolve alternates); an import asking for confirmation resurrected people who had left (a file never does); a 5,001-row file imported 5,000 first (now nothing); reconfirmation mails died with the HTTP request (now outlive it, with a resend button); the only owner could leave via `/me` or the footer link; a moderator could undo a spam-complaint suppression (owner-only, never for complaints); switching from a digest to live mail dropped the waiting posts (now queued); "send now" and the scheduled run could overlap (mutex); "reject and block" on an unverified post could block a real member whose address was forged (refused).

Deferred minors: the last-owner check and write are not one transaction (two owners demoting each other at the same instant); archive redirects to sign-in for a real members-only slug but 404s for an unknown one; erasure rewrites `original_message_id`, so a provider redelivery of an erased person's mail is not deduped; sign-in is limited to 3 per address per hour from anywhere, so a flood can lock a known address out for an hour; `MessagesAfter` has no cap, so someone back after months gets one huge digest; alternate-address links can be re-used within 48 hours; non-ASCII attachment filenames in `Content-Disposition` are written with `%q`; there is no unblock action for the deny list; the signature exception promised in a `SplitQuotes` comment is not implemented.

## Running it

`cmd/parley` serves `POST /webhooks/resend` and runs the outbox loop every 5 s. Environment: `RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET` (`whsec_…`), `PARLEY_BASE_URL`, and optionally `PARLEY_DB` (default `parley.db`) and `PARLEY_ADDR` (default `127.0.0.1:8080`). It refuses to start without those and without `PARLEY_LINK_KEY` (base64, 32+ bytes; signs every link). Set `PARLEY_TRUST_PROXY_HEADER` (e.g. `CF-Connecting-IP`) behind a proxy or the per-visitor sign-up limit is global; the server warns if you forget. Lists are created with `parley setup`; after that the owner signs in at `/signin` and runs everything from the admin (the CLI remains for scripting).

Database upgrades are automatic and numbered (`store/sqlite/migrate.go`); a copy of the database as it was is kept beside it before each upgrade. `parley backup [file]` makes a checked copy while the server runs, and the Docker image makes one daily into `/data/backups` (`PARLEY_BACKUP_DIR`, `PARLEY_BACKUP_KEEP`). List-email delivery has its own check on the Email setup page, and the owners are emailed when copies fail for good; organisers are emailed when people wait for approval.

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

- **Schema migrations exist** (version 6). `schema.sql` always describes the latest schema and builds new databases; existing ones move forward by numbered steps in `migrate.go`. Never edit a shipped step; add the next number and bump `schemaVersion` (a test fails if they disagree). A database from a newer Parley is refused.
- **Not built:** email commands, the first-run web wizard, a welcome mail, per-list DNS expectations beyond the Resend defaults (`DNSExpect` is in code, not in the environment), inline images in the archive, a public per-member profile, alternate-address removal by a moderator, and bounce/complaint notices to moderators.
- **Digests are sent one per member** (a single provider call each), so a list of 100 digest members costs 100 sends a period, not one. The free tier's 100 a day is the limit; a shared-BCC or batch send is a later optimisation.
- Whether the free tier's 100-a-day cap pauses receiving (we went past 100 and nothing stopped). Ask Resend or read the usage page. A paid plan is needed for any real list.
- Inline images: verified. The decoder requests `?html_format=cid`; Resend then returns `<img src="cid:logo1">` and the attachment with `content_id: "<logo1>"` (brackets stripped by the decoder). Without the parameter the HTML embeds `data:` URIs.
- Real complaint events could not be triggered; suppression is built from permanent bounces and complaints but only the bounce path was exercised.
- **Retries:** an outbox item gets 7 attempts with waits of 30s, 2m, 10m, 1h, 4h, 8h (13h12m, inside Resend's 24 h idempotency window), then goes terminal `failed`. Account-level errors (401, 403: revoked key, lapsed domain) are retried, not abandoned, and stop the rest of the batch. Daily or monthly quota errors count as attempts, so a quota that stays exhausted for 13 hours loses the post. Failed copies are listed on the Email setup page with the provider's error and a Try again button, and the owners are emailed (at most every six hours). Sign-in links, confirmations and digests are sent directly and are not in that check; their failures are only logged (Warn, `send failed`).
- **Webhook work is synchronous.** `email.received` fetches the mail, downloads attachments and ingests before answering, on a context that survives Svix hanging up (Svix's endpoint timeout is believed to be about 15 s, unverified) and is capped at 5 minutes, 25 MB per attachment and 40 MB in total. Retries are idempotent. A queue-backed worker would be the proper fix for big attachments over a slow uplink.
- Copy IDs: outbox rows are acknowledged per chunk of 8 sends so `email.sent` events find their row; if a `CompleteOutbox` is ever lost, the replayed send fires no new event and that recipient's copy ID is never recorded (replies from them then start a new thread). Backfill with `GET /emails/{id}` is not built.
- Smaller known gaps from the M1b review: a `409 invalid_idempotent_request` (mail already sent, body differs on retry) marks the row failed; a malformed header line truncates the parsed header set; non-ASCII display names in `From` are untested against Resend; attachments are re-encoded per recipient; shutdown closes the store before in-flight work finishes; signed CDN URLs can appear in error logs; the attachments listing is read as one page.
- Outlook, Yahoo and Apple Mail inbound and outbound threading; Gmail and Google Workspace were checked.
- Mail to `list+anything@domain` (subaddress commands such as `+join`) is delivered by Resend intact but dropped by `Ingest` as an unknown list. Commands are a later milestone.
- Resend does not report the envelope sender, so a bounce with an ordinary From and no DSN markers is not recognised as one.
- **Joining has had no live run on a real group.** Known gaps: no welcome mail; the rate limiter is in-process (single replica); confirmation mails count against Resend's 100-a-day free cap (a 100-a-day per-list budget limits the damage); an address on a list that has since been closed to joining can still unsubscribe but not rejoin; the held-post queue has no cap; the unsubscribe link never expires; sign-in lockout is per address; with several lists, any owner can set the instance-wide settings; the web app is single-list; Resend is the only provider.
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
