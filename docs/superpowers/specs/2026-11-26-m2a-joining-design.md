# M2a: Joining through a website — design

Status: draft for the owner's approval. Part of M2 ("joining") in `Discussion list app — spec (draft).md`; the spec's sections "Members, joining and GDPR" and "Sign-in" are the authority, this document narrows them to the first slice.

## Intent and why

Parley can receive and relay mail, but the only way to get a member in is Go code, and every footer link is a placeholder. The owner wants **strangers to join a list from a website, confirm by email, and leave cleanly**. Everything else in M2 (admin sign-in, CSV import and export, email commands) follows, but none of it is needed for that first loop, so this slice builds only the loop. The people it serves are small non-profit groups: a member of the public typing their address into a form, and an organiser who needs to be able to say they have a consent record.

## Goals

1. A plain HTML form on any static site posts to Parley and a visitor can join with JavaScript switched off.
2. Double opt-in: an address becomes a member only when the person presses a button on a confirm page.
3. Every footer link is real and signed. Unsubscribing works from the footer link, from the mail client's one-click button, and cannot be triggered by a mail scanner.
4. Every join leaves a GDPR consent record (fields below).
5. An organiser can run a list with a small command-line tool, since there is no admin UI yet.
6. The join policy (open, approval, invite-only) is enforced.
7. It runs as a container: a release builds and publishes a Docker image, and an example Compose file deploys it as a Portainer stack behind a reverse proxy and Cloudflare (see "Deployment and release").

## Non-goals (this slice)

Magic-link sign-in sessions and any admin identity; the admin UI and member area (Preact, later); CSV import and export; email commands (`list+join@`, `+unsubscribe`); alternate addresses; delivery modes, digests and the manage-page delivery choice (M3); bounce suppression UI (M5); Turnstile or any CAPTCHA; erasure and per-member data export; passkeys; localisation.

## Anti-goals

Any design that stores personal data about someone who has not confirmed (a pending table of typed-in addresses). Any link that changes state on GET. A signup response that differs depending on whether the address is already known. A confirmation or unsubscribe action a mail scanner or link preview could trigger. Reaching for session cookies or accounts to solve something a signed link solves.

## Constraints

- Spec: privacy-first defaults; the confirm page shows a button that acts on POST; the signup response is identical whether or not the address exists; signup is rate-limited per IP and per address; IP storage is optional and off by default; one-click unsubscribe already advertised by every outbound mail (`List-Unsubscribe-Post: List-Unsubscribe=One-Click`).
- Code today: `listcore.Pipeline.Links func(Subscriber) (unsubscribe, manage string)` produces the footer URLs; `cmd/parley` supplies unsigned placeholders `{base}/u/{memberID}` and `{base}/m/{memberID}`. `Subscription` has only `Active`, `Suppressed`, role, mode. `List.JoinPolicy` exists (`open`, `approval`, `invite_only`, default invite-only). Sending goes through `listcore.Sender`; Resend's free tier is 100 messages a day shared by posts and these emails. `listcore` imports no web framework or database driver. The server runs behind a public HTTPS tunnel or host named by `PARLEY_BASE_URL`.
- Resend is the only real provider, so mail from this slice goes through `Sender`, with its Idempotency-Key rules.

## Approaches considered

- **A. Join-first slice (chosen).** Signed links, consent schema, the public routes, confirmation mail, real footer links, a small CLI. Delivers the owner's first use soonest and leaves sign-in for when there is something behind it.
- **B. All of M2 in spec order.** Sign-in and admin identity first. More coherent foundation but the first thing wanted lands last and sign-in has nothing to protect yet.
- **C. Everything server-rendered including member area.** Pulls the Preact app early; M3/M4 scope.
- **Inside A, how to hold "pending".** *Chosen: stateless.* The confirm link is a signed token carrying list, address and request time; a member row is created only when the button is pressed. Rejected: a pending table, because it stores personal data for people who never consented and gives an attacker something to fill. The owner approved this explicitly.

## Design

### Signed links (`listcore/links`)

Token = `base64url(payload) "." base64url(HMAC-SHA256(key, purpose "|" payload))`. Payload is JSON: `{"v":1,"p":purpose,"l":listID, "e":email | "m":memberID, "iat":unix, "exp":unix?}`. Purposes and rules:

| Purpose | Carries | Lifetime | Used for |
| --- | --- | --- | --- |
| `confirm` | list, email, iat, optional name | 48 hours | join confirmation |
| `unsub` | list, member | none (must work from old mail) | footer link, one-click |
| `manage` | list, member | 90 days | the small manage page |

The purpose is part of the MAC input so a token cannot be replayed for another purpose. Verification is constant-time and returns distinct errors for malformed, bad signature, wrong purpose and expired (callers show one generic page). Key from `PARLEY_LINK_KEY` (base64, at least 32 bytes, required; the binary refuses to start without it); an optional `PARLEY_LINK_KEY_PREVIOUS` is accepted for verification only, so the key can be rotated without killing old footer links. `Pipeline.Links` is replaced by a signer, and unsubscribe/manage links are `{base}/u/{token}` and `{base}/m/{token}`.

### Consent record and states

`Subscription` gains: `Status` (`active`, `pending_approval`, `unsubscribed`; `Active` stays the delivery switch derived from it), `RequestedAt`, `ConfirmedAt` (null for admin-added, meaning not confirmed by the person), `Method` (`web_form`, `admin_added`; `email_command` and `import` reserved), `SourceOrigin`, `NoticeVersion`, `UnsubscribedAt`, `UnsubscribeReason` (`member`, `one_click`, `admin`), `ApprovedAt`. `List` gains `PrivacyNotice string` and `NoticeVersion int` (bumped when the text changes). The version recorded is the one **shown on the confirm page when the button is pressed**: that page is where consent is given. A list with an empty notice cannot be set to `open` or `approval` (the CLI refuses), and `subscribe` on such a list behaves as closed. IP is not stored. An unsubscribed row is kept as history and the same address can rejoin by confirming again, which resets the state and records a new requested/confirmed pair. Existing members created by `AddMember` become `admin_added`. `display_name` and `show_address` stay on the global `members` row (the spec's member-level privacy choice, no schema change): a confirm's `name` sets `display_name` only when the member is new or has none and never overwrites; the manage page edits those two fields for the member everywhere and says so on the page. No migration is needed: there is no deployed database. Because `schema.sql` uses `CREATE TABLE IF NOT EXISTS`, which would silently skip new columns on an old file, `Open` sets and checks `PRAGMA user_version`: a database with a missing or different version is refused with a message to delete it or migrate.

### Routes (all in `internal/httpd`, server-rendered `html/template`, no JavaScript)

| Route | Behaviour |
| --- | --- |
| `POST /lists/{slug}/subscribe` | Form fields `email`, optional `name`, `consent` (must be present), `website` (honeypot, must be empty). Always answers `303` to `/lists/{slug}/check-email`, whether or not the address is known, the honeypot is filled, or a rate limit tripped. A syntactically invalid address re-shows a form-error page (this reveals nothing about membership). Invite-only lists answer a "closed" page and send nothing. Otherwise, unless the address is already an active member or is suppressed (hard bounce or complaint), a confirmation email is sent; for a suppressed address nothing is sent and nothing is logged beyond a counter-free Info line, and the confirm POST for such an address is refused with the generic invalid-link page. `source_origin` is the `Origin` header, falling back to `Referer`'s origin. |
| `GET /lists/{slug}/check-email` | Static "check your email" page. |
| `GET /c/{token}` | Verifies the token, shows list name, address, the list's privacy notice and a **Confirm subscription** button. Changes nothing. |
| `POST /c/{token}` | Verifies again, then refuses (generic invalid-link page) when the address's subscription has `UnsubscribedAt` later than the token's `iat`, so an old mail cannot silently resubscribe someone who has since left; then: open list: create member (if new) and active subscription; approval list: create the subscription as `pending_approval` (no delivery) and show "waiting for approval"; already active: show "already subscribed". Idempotent. Records the consent fields. |
| `GET /u/{token}` | Shows list name and an **Unsubscribe** button. Changes nothing. |
| `POST /u/{token}` | If the body is exactly `List-Unsubscribe=One-Click` the action is performed and `200` returned with no page; otherwise the same action then a confirmation page. Sets status `unsubscribed`, `UnsubscribedAt`, reason. Idempotent. |
| `GET /m/{token}`, `POST /m/{token}` | Minimal manage page for this member and list: display name, the "show my address" choice, and the unsubscribe button. Delivery modes are M3. |
| `GET /static/site.css` | Embedded stylesheet. |

Every response carries `Referrer-Policy: no-referrer` (tokens are in URLs), `Cache-Control: no-store` on token pages, and `Content-Security-Policy: default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'`. Token errors show one generic "this link is not valid or has expired" page with `404`/`410` and give nothing away. POST bodies are capped at 8 KiB.

### Abuse limits

In-process, per instance: per client IP 10 subscribe requests an hour, per address 3 an hour, per list 100 confirmation emails a day (a budget that protects the shared Resend cap; past it the visitor still sees the normal response and the email is not sent, with a Warn log). The client IP is `RemoteAddr` unless `PARLEY_TRUST_PROXY_HEADER` names a single-value header to read it from (for example `CF-Connecting-IP`; for a multi-hop `X-Forwarded-For` the operator must name the header their one trusted proxy sets, and the code takes the last entry). Behind any proxy `RemoteAddr` is the proxy, which would make the per-IP limit one global limit, so at startup, when `PARLEY_BASE_URL` is not a loopback address and no header is configured, the server logs a prominent warning (it does not refuse to start); the example Compose file sets it to `CF-Connecting-IP`. The per-address and per-list limits still hold either way.

### Confirmation email

Sent through `Sender`: From the list (`"{List name}" <list address>`), To the address, subject "Confirm your subscription to {list}", plain text with the `/c/{token}` link, what they are confirming, and the sentence that ignoring the mail does nothing. Headers: `Auto-Submitted: auto-generated`, no List-* headers (it is not a post). The send ID is `confirm-` plus a hash of list, address and token issue time, so it is unique per request and a retry of the same request is deduplicated. A send failure is logged and the visitor still sees the normal redirect.

### Footer links and outbound mail

Real signed `unsub` and `manage` links replace the placeholders in `cmd/parley`; `List-Unsubscribe` becomes the HTTPS URL only: the `mailto:` form is dropped until email commands exist, because a dead address that bounces or is ignored is worse than none (RFC 8058 one-click needs only the HTTPS form). `List-Unsubscribe-Post` keeps its one-click value now that `POST /u/{token}` honours it. This changes `BuildOutbound` and its tests. The outbox already skips rows for members who are no longer active.

### Command-line tool

`parley` with no arguments (or `serve`) runs the server as today. New subcommands operate on the database directly: `list create <slug> <name> <address> [--join open|approval|invite]`, `list set <slug> [--join ...] [--notice-file path]`, `list show <slug>`, `member add <slug> <email> [--name] [--role]`, `member list <slug>`, `member approve <slug> <email>`, `member remove <slug> <email>`. `member list` marks `pending_approval` rows first and prominently. `member approve` activates the subscription and, when `RESEND_API_KEY` is set, sends the person a short "you have been approved" email through `Sender` (send ID `approved-{list}-{member}`, `Auto-Submitted: auto-generated`); without the key it still approves and prints that the person was not notified. Nothing alerts an admin that someone is waiting in this slice. It exists because nothing else can create a list; it is not a substitute for the admin UI.

## Deployment and release

Target (owner, 26 Nov 2026): a **Portainer** stack on the owner's Docker host, behind a **reverse proxy** and **Cloudflare**. The public hostname is `PARLEY_BASE_URL`. TLS ends at Cloudflare and the proxy.

**Image.** A multi-stage Dockerfile: Go build with `CGO_ENABLED=0` (the SQLite driver is pure Go), a minimal non-root runtime image (distroless static or equivalent), the single `parley` binary, `ENTRYPOINT ["/parley"]`, default command `serve`. Built for `linux/amd64` and `linux/arm64` unless the owner's host rules one out. The container reads all configuration from environment variables and logs to stdout. The server listens on `0.0.0.0:8080` inside the container (`PARLEY_ADDR` default in the image), and adds `GET /healthz` (returns 200 with no body once the database is open, no secrets, no auth) for Docker and Portainer health checks. A `HEALTHCHECK` uses the binary itself (`parley healthcheck`), since the runtime image has no curl.

**Secrets.** Each secret setting (`RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET`, `PARLEY_LINK_KEY`, `PARLEY_LINK_KEY_PREVIOUS`) also accepts a `..._FILE` variant naming a file, so Docker or Portainer secrets work; a plain variable still works for Portainer's environment editor.

**Data.** SQLite lives at `PARLEY_DB` (image default `/data/parley.db`) on a named volume; the example Compose file mounts it, and documents that the database must be backed up as a unit with its `-wal` and `-shm` files (or by `sqlite3 .backup`). One replica only: the rate limiter and the outbox loop are in-process.

**Example Compose file** (`deploy/compose.example.yml`): one `parley` service from the published image, a named volume, `restart: unless-stopped`, the health check, environment and secrets wired as above, **no published host port**, and an external network shared with the reverse proxy so only the proxy can reach the container (this is what makes trusting a client-IP header safe). It carries comments for the Cloudflare and proxy settings below and a labelled place for the proxy's routing labels. The CLI runs in the container: `docker exec parley /parley member add ...`.

**Client IP.** In this deployment set `PARLEY_TRUST_PROXY_HEADER=CF-Connecting-IP`, and the reverse proxy must pass that header through unchanged. Trusting it is only safe because the container is reachable solely through the proxy network; the docs say so.

**Cloudflare settings to document** (they would otherwise break the flows): bypass cache for `/c/`, `/u/`, `/m/` and `/lists/`; exempt `POST /u/*` and `POST /webhooks/resend` from bot protection, managed challenges and rate-limit rules (mail providers and Svix cannot solve a challenge, and one-click unsubscribe is a mail-client POST); turn off Email Address Obfuscation and Rocket Loader for the host (they rewrite the pages, and the Content-Security-Policy would block their scripts).

**Release process.** A tag `vX.Y.Z` triggers a build that runs `go vet` and the full test suite, builds the multi-arch image, tags it `X.Y.Z` and `latest`, and pushes it to the registry; the owner updates the stack in Portainer by pulling the new tag. The image embeds its version (`parley version`). The pipeline definition, registry and credentials depend on where the code is hosted (open question below); a local `make release` or script that does the same steps is acceptable as the interim.

## What the builder decides

Package and file layout for the new code beyond what is named; token encoding details beyond the table; the exact wording and layout of the pages (plain, accessible, one stylesheet); the schema column names; how the in-process rate limiter is structured and swept; the shape of the CLI's output.

## Acceptance

Done when, against a real sqlite store and fake sender: a form post produces a confirmation mail whose link, followed by GET then POST, creates exactly one active member with a complete consent record; the same flow on an approval list creates a pending member who receives no posts until approved; a second identical form post, a post for an existing member, a honeypot post and a rate-limited post all return the identical redirect; a scanner doing GET on confirm and unsubscribe links changes nothing; one-click POST unsubscribes without a page; a tampered, expired or wrong-purpose token is refused identically; an unsubscribed member stops receiving queued posts but can rejoin; the real server answers these routes behind the tunnel and a live run through a real inbox works once on the owner's domain.

## Calls I made (the owner has not seen these)

Unsubscribe links never expire; confirm links last 48 hours; manage links 90 days. Admin-added members have a null `ConfirmedAt`. The confirmation email carries `Auto-Submitted`. No welcome email after confirming (saves the daily cap). Rate-limit numbers and the 100-a-day confirmation budget. The CLI exists in this slice. IP address is not recorded at all. A form is not needed from Parley: the static site owns the HTML, Parley documents the field names. The manage page is minimal (name, address-visibility, unsubscribe).

Added after the builder check (also my calls): a confirm POST is refused when the person unsubscribed after the token was issued; the consent version is the one shown on the confirm page and an empty notice blocks joining; `display_name` and `show_address` are member-level and a confirm never overwrites a name; suppressed addresses get no confirmation email; the `mailto:` unsubscribe is dropped from `List-Unsubscribe`; `member approve` emails the person when a Resend key is present; `PRAGMA user_version` guards the schema; the server warns, rather than refusing, when it runs behind a proxy with no client-IP header configured.

