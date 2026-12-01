# Parley — discussion list app — spec (draft)

Nov 25, 2026 · @Grant Stephens

## Goal and scope

A self-hostable, groups.io-style discussion list for small non-profit groups: members email a list address, everyone subscribed receives it, replies go back to the group, and a web archive keeps the history. It ships as one Go binary with SQLite, and Mailgun carries the email (Resend may follow as a second adapter). Target size is tens to a few hundred members and a few posts a day.

**Not in v1**

- Marketing newsletters and campaigns (a different product category)
- Large lists, paid memberships, and groups.io's files, calendar, chat and wiki
- Per-member timezones, passkeys and multi-tenant hosting
- Meetings, agendas and minutes (planned for later; v1 is the discussion list only)

## Decisions locked

The decisions below were settled early; the "Review decisions" section and the eight former open decisions record how the rest closed.

**Principle: privacy-first defaults.** Wherever a setting has a privacy dimension, it ships on its most protective value and an admin opts out deliberately. Settings with no privacy dimension (digest time, quote trimming) keep a sensible default. Defaults that follow from this: member addresses hidden; IP logging off; `remote_images` block; archive members-only with `noindex`; member roster visible to admins and moderators only; non-member posts rejected; unauthorised posts held; join policy invite-only until an admin opens it. Decided 26 Nov 2026.

| Area | Decision |
| --- | --- |
| Sign-in | Magic links for members and admins; passkeys later. Links show a button page on GET and act only on POST, so mail scanners cannot consume them. Single-use and short-lived; admin links are bound to the requesting browser. |
| Joining | Per-list policy: open, approval or invite-only. A plain HTML form on a static site posts to `/lists/{slug}/subscribe` and works without JavaScript. Double opt-in confirmation email always; the response is identical whether or not the address already exists. |
| GDPR records | Per member: requested\_at, confirmed\_at, confirmation method (web form, email command, admin-added, import), source origin, privacy-notice version, unsubscribed\_at and reason. IP address is optional and off by default. Import and export carry every field. |
| Address privacy | Hidden by default, with a per-member setting to show. Outbound From is `"Name via List" <list@domain>` and Reply-To is the list. Admins and moderators always see addresses. |
| HTML | Allowlist sanitiser: basic formatting, links, lists and quotes. No styles, scripts or forms; embedded `cid:` images are kept; remote images follow the per-list `remote_images` setting (default block); plus a generated plain-text alternative. Read as "sanitised", not "plain text only" (confirmed). |
| Quoted replies | Trimmed at render time (archive and digests); the original is always stored. |
| Licence | AGPL-3.0. The web UI footer links to the source repository (section 13). |

## Review decisions (26 Nov 2026)

Settled after an independent design review. Items marked **owner** were the project owner's calls; the rest are fixes the review required.

- **Unaligned posts are held on every list** (owner), not only restricted ones. To stop forwarders and aliases being held forever, a member can register **alternate addresses**, each confirmed by email (planned for M2).
- **The apex domain is allowed for list addresses** (owner). The first-run wizard and the DNS checklist look up the domain's existing MX records, and if any are not Mailgun's they show a clear warning naming them and require the admin to confirm.
- **Moderators and owners see real addresses in the admin UI only** (owner). Outbound mail is identical for every recipient.
- **Erasure anonymises by default** (owner). It removes name and address from the member record, consent records, alternate addresses, archived messages' sender fields, original Message-IDs that embed an address, outbox rows, the search index and attachment metadata. Backups cannot be edited, so the docs state their retention period. Text a person wrote about themselves in a message body cannot be scrubbed automatically; that is a stated limit. Delete-instead is an admin override per request.
- **Authentication results are trusted only from the topmost `Authentication-Results` header, and only if its server name is the provider's and no other header claims it.** Otherwise the post has no auth result and is held. The header is parsed with an RFC 8601 tokenizer, never by splitting on `;`.
- A message with more than one `From` header or mailbox is held.
- **Email commands** (`+join`, `+unsubscribe`, `+digest-*`) that change state require an aligned sender or a confirmation round-trip.
- **Loop and auto-reply protection:** drop anything with `Auto-Submitted` other than `no`, `X-Autoreply`/`X-Autorespond`, `Precedence` of bulk, junk or list, an empty or `mailer-daemon`/`postmaster` envelope sender, or `multipart/report`. Outbound mail carries `Precedence: list` and `X-Auto-Response-Suppress: OOF, AutoReply`.
- **Posting rate limits per list**, defaults 10 accepted posts per sender per hour and 30 per list per hour; over the limit the post is held.
- **Images:** the remote-image policy is applied when a message is sent or rendered, not frozen at ingest, so changing the setting takes effect everywhere. Inline images are re-encoded to strip EXIF and GPS; PNG, JPEG and GIF only (WebP dropped for v1).
- **Attachment blocklist** is broader (scripts, shortcuts, disk images, HTML, macro Office files), filenames are treated as hostile, and archive files are served with `nosniff` and as downloads.
- **Display names** fall back to a neutral label, never the address or its local part, and `@` and angle brackets are stripped, so a name cannot impersonate a role.
- **Archive and admin UI security:** strict Content-Security-Policy, message bodies rendered in a sandboxed frame or on a cookieless origin, and `rel="noopener noreferrer nofollow"` on links.
- **Inbound idempotency** is by Message-ID (synthesised when missing). Replay protection is signature plus a freshness window, with no token cache, because Mailgun's retries may reuse a token; the window is set once retry timing has been observed.
- **Message and its outbox rows are written in one transaction**, so a crash cannot lose a post. The outbox is at-least-once, with at most 5 attempts per item.
- **New milestone M1b, Mailgun send adapter:** sending, events, the remaining spike tests (free tier, fan-out, retry timing, whether forged `Authentication-Results` headers are stripped) and idempotent delivery.

## Open decisions

All eight decisions below were settled on 26 Nov 2026; the provider choice rests on the spike results in the next section.

| # | Decision | Proposed default | Status |
| --- | --- | --- | --- |
| 1 | Provider for the first adapter | **Resend (EU, `eu-west-1`).** Revised 26 Nov 2026 after spiking both providers (results below). Resend gives idempotent sends (`Idempotency-Key`, also on `/emails/batch`), 100 messages per batch call, our own List-\*/In-Reply-To/References/Auto-Submitted headers, and a trustworthy `authentication` verdict on inbound mail. It fails one must-have as written: it replaces our `Message-ID` with its own, so the outbox records the real one from the `email.sent` event. Mailgun stays a valid second adapter but was gated to 9 recipients per call on this account and has no send idempotency. A paid Resend plan is needed for any real list: the free tier is 100 emails a day | Decided |
| 2 | PocketBase or fresh Go | **Fresh Go** (`net/http`, `html/template`, modernc SQLite, own job runner) around the framework-free `listcore` package. **Preact** frontend, built with Vite and embedded in the binary with `go:embed`; Node is a build-time dependency only. **Hybrid rendering:** server-rendered HTML for the join form, confirm and magic-link button pages, the unsubscribe page and the archive (so a public archive can be indexed and everything works without JS); Preact SPA on a JSON API for the admin UI, member area and web compose. Archive visibility is a per-list setting: public (indexable) or members-only (`noindex`). Decided 26 Nov 2026 | Decided |
| 3 | Tenancy | One org per deployment, many lists; one member record can hold subscriptions to several lists. Decided 26 Nov 2026 | Decided |
| 4 | Attachments and images | Real attachments pass through up to a per-list cap (default 5 MB, adjustable); over the cap the post is held for moderation and the sender is told why, never silently dropped. Executable types are blocked. Posts with real attachments are sent individually until batching with attachments is tested. Embedded `cid:` images (signature logos, pasted pictures) are kept: PNG, JPEG, GIF and WebP only, no SVG, EXIF stripped, counted against a separate inline-image cap, served from the archive's own origin and sent as inline attachments. Remote images are controlled by a `remote_images` setting (`block` or `allow`), per list with an org-wide default, **default `block`**; the admin UI warns that `allow` exposes members' IP addresses and open times to the sender's server, and the privacy notice should say so. A `proxy` mode (re-host at ingest) is a possible later addition. Decided 26 Nov 2026 | Decided |
| 5 | Digest timing | Per list, in the list's timezone, stored as local clock time plus a timezone name so it survives clock changes: daily 07:00, weekly Monday. Admin "send now" button; a digest missed while the server was down goes out on recovery (the cursor makes this safe). No privacy dimension, so the privacy-first rule does not apply. Decided 26 Nov 2026 | Decided |
| 6 | Delivery-mode lock | Members choose; admins can restrict the allowed modes per list. The default mode for new members is **Daily digest** (adjustable per list). Decided 26 Nov 2026 | Decided |
| 7 | Unauthorised email posts | Hold for moderation and notify moderators; no bounce reply, to avoid backscatter. Held messages auto-delete after 30 days (adjustable per list). Moderator notifications are batched, at most one email an hour. Rejecting a held message deletes it; "block this sender" adds the address to a deny list so repeats are discarded without notification. Decided 26 Nov 2026 | Decided |
| 8 | Quote trimming on live email | Off by default for live email, on for archive and digests; a per-list setting. Every trimmed section in the archive has a "show quoted text" toggle, and the original is always stored. Decided 26 Nov 2026 | Decided |

## Provider spike (run before choosing)

Run the same eight tests against Resend and Mailgun and record the results here before either becomes the first adapter. The result decides whether restricted lists can accept email posts at all, because it shows whether each provider reports SPF/DKIM verdicts or the raw message on inbound mail. The docs read so far do not settle it.

**Setup (about half a day, plus DNS propagation)**

1. One test subdomain per provider, for example `rs.lists-test.<domain>` and `mg.lists-test.<domain>`, with the MX, SPF and DKIM records each provider asks for, and DMARC `p=none` for now.
2. A webhook.site URL per provider to capture every inbound request (headers and body); responses are set to 500 for the retry test. Payloads are exported to disk. A small Go program, `spike/`, sends test mail through each provider's API, and a verifier in `spike/` checks signatures offline against the exported payloads. No tunnel or VPS needed. Test data only, because capture URLs are public to anyone holding them. The exported payloads seed the adapter tests.
3. Test mailboxes: Gmail, Yahoo (publishes DMARC `p=reject`), Microsoft 365 or Outlook, and one custom-domain mailbox with DKIM.

**Tests**

| # | Test | Record | Why it matters |
| --- | --- | --- | --- |
| 1 | Inbound from Gmail, Yahoo, Outlook and the custom domain | Full webhook payload; whether SPF, DKIM and DMARC verdicts appear; whether raw MIME can be fetched | Whether restricted lists can accept email posts |
| 2 | Inbound with a forged From, sent from an unauthorised host | What the verdicts say; whether the provider rejects or flags it | Proves the check catches forgery |
| 3 | Inbound shape: `list+join@` subaddress, catch-all, 5 MB attachment, long References chain | Delivered or dropped; Message-ID, In-Reply-To and References kept; size limit; attachment format | Email commands, threading, attachment policy |
| 4 | Webhook mechanics | Signature scheme, replay protection, retries on a 5xx, ordering | Safe and reliable ingest |
| 5 | Outbound rewrite: `From: "Jane via List" <list@...>`, Reply-To, List-Id, List-Unsubscribe with One-Click, own Message-ID, In-Reply-To | Which headers are kept, overridden or rejected; DKIM and DMARC pass at Gmail, Yahoo and Outlook; inbox or spam; threading in Gmail, Outlook and Apple Mail | The core of the transform step |
| 6 | Fan-out to 100 and to 1,000 recipients, each with their own To, with and without a 5 MB attachment | API calls needed, per-call limits, rate-limit behaviour, idempotency keys | Speed and cost of delivering one post |
| 7 | Events: send to a nonexistent address; look for complaint and delivery events | Event types, payloads, signatures, delay | Bounce and complaint suppression |
| 8 | Free-tier behaviour | Whether inbound counts toward the daily cap; any authorised-recipients-only restriction without a card; domain, route and log-retention limits | Whether a free start is workable |

**Must-haves** (a provider that fails one is out): our own From, Reply-To, List-\* and Message-ID headers pass through unchanged; inbound webhooks are signed; bounce and complaint events exist; sending is DKIM-aligned on our own domain.

**Wanted:** an SPF/DKIM verdict or raw MIME on inbound mail; attachments in fan-out calls.

**Decision rule**

- If exactly one provider gives auth verdicts or raw MIME, choose it.
- If both do, or neither does, choose on fan-out calls per post and attachment support, then on price: [Mailgun Basic](https://www.mailgun.com/pricing) is $15/month for 10,000 emails and [Resend Pro](https://resend.com/pricing) is $20/month for 50,000, as listed in November 2026.
- If neither gives auth data, email posts on restricted lists always go to moderation, and web compose becomes their main posting path.

**Output:** a results table appended to this section, one row per test and a column per provider, with pass or fail and notes.

**Results so far (26 Nov 2026, Mailgun EU, `flashflood.xyz`, inbound only)**

| Test | Mailgun | Notes |
| --- | --- | --- |
| 1. Inbound, custom domain with DKIM (stephens.co.za via Google) | Pass | `Authentication-Results` stamped by `mxa.eu.mailgun.org`: dkim, spf, dmarc, arc all pass |
| 1. Inbound, Outlook/Hotmail | Pass | Aligned DKIM and SPF; `header.d` is uppercase |
| 1. Inbound, Yahoo and plain Gmail | Assumed, not tested | Revisit before release |
| 1. Inbound, Gmail "send as" alias | Correctly not aligned (held if the From address is a member's, otherwise handled by the non-member policy; alternate addresses fix it for members) | SPF passes for the envelope domain only; `dmarc=none` because the From domain publishes no DMARC; no aligned DKIM |
| 1. Raw MIME | Likely | Events carry a `storage.url`; fetch not yet tried |
| 2. Forged From from an unauthorised host | Pass | `spf=fail`, no `dkim=` line, `dmarc=fail`; Mailgun accepts at SMTP, so hold-or-accept is our decision |
| 3. Inline signature image | Seen | Arrives as `attachment-1` with a `content-id-map`; post becomes multipart/form-data |
| 4. Webhook signing | Pass | `HMAC-SHA256(HTTP webhook signing key, timestamp + token)`, verified offline on 3 inbound and 2 event payloads; a tampered signature fails. The signing key is separate from the API key. Replay protection is ours to build (reject stale timestamps, remember tokens); retries and ordering not yet tested |
| 5. Outbound rewrite, Mailgun to Gmail | Auth pass, landed in spam | Our From, Reply-To, List-Id, List-Post, List-Unsubscribe (+ One-Click), Message-ID, In-Reply-To and References all kept; List-\* inside the DKIM signature; DKIM d=flashflood.xyz, SPF via a per-message `bounce+…` return-path, DMARC pass. Mailgun adds its own `Sender:`. Spam with and without a realistic body ("similar to messages identified as spam"); likely a new `.xyz` domain on a shared IP, not a provider fault. Yahoo/Outlook/Apple Mail and threading not yet checked |
| 7. Bounce to a nonexistent address | Pass | Events API shows `accepted` then `failed` (`severity: permanent`, SMTP `550 5.1.1`) about a second later; `delivered` events carry the receiving server's reply. Complaint events exist in the API but could not be triggered here |

Mailgun, later the same day: a forged `Authentication-Results` is not stripped but Mailgun prepends its own, so two headers claim its name and the parser fails closed (the rule above holds); `list+join@` subaddress, a 60-id References chain and a 5 MB attachment all arrive intact; retries come at 10, 10, 15 minutes (documented ladder to 240) with a fresh timestamp and token each time; a duplicate POST with the same Message-Id is delivered twice, so there is no send idempotency; any call with 10 or more recipients is refused (`403 not allowed to send large batches yet`, an evaluation-period gate), 1,001 is `400`; real Gmail and Workspace senders pass dkim, spf and dmarc.

**Results: Resend (26 Nov 2026, `flashflood.xyz` on `eu-west-1`)**

| Test | Resend | Notes |
| --- | --- | --- |
| 1. Inbound auth | Pass, coarser | `GET /emails/receiving/{id}` returns `authentication: {spf, dkim, dmarc}` as `pass`, `gray`, `fail`, `unknown` or `processing_failed`, computed by the receiving server. No domains are given, so alignment is DMARC's. Real Gmail and Workspace senders: all `pass`. The webhook carries metadata only, so every inbound needs a second call |
| 2. Forged `Authentication-Results` | Safe if we use `authentication` | `authentication` stayed `gray/gray/gray`. The forged headers survive in `headers` (duplicates kept as an array) and in the raw file, and Resend adds none of its own, so the decoder must drop any inbound `Authentication-Results` |
| 3. Inbound shape | Pass | `+` addresses arrive intact; 60-id References intact in `headers` and the raw file; 5 MB and 20 MB attachments arrive with filename, type, size and content-id; 30 MB (about 40 MB encoded) is refused at SMTP (`552`). Attachments and the raw message come from signed download URLs valid about an hour. A References header over 998 characters must be folded or the MX refuses it |
| 4. Webhook mechanics | Svix signatures | `Svix-Id`, `Svix-Timestamp`, `Svix-Signature`; retries reuse the `Svix-Id` with a fresh timestamp and signature, first retry about 5 s, second about 5 min (standard Svix ladder). Dedupe on `Svix-Id` and email id |
| 5. Outbound rewrite | Pass except Message-ID | In-Reply-To, References, List-Id, List-Post, our own List-Unsubscribe, Auto-Submitted, Precedence and `X-` headers all arrive and are inside the DKIM signature; DKIM `d=flashflood.xyz`, SPF via a per-message `rsend.` return-path, DMARC pass; inbox at Gmail. **`Message-ID` is replaced** by `<…@eu-west-1.amazonses.com>`. Broadcasts silently drop all custom headers, add `Precedence: bulk` and a global one-click unsubscribe, so only the transactional API is usable |
| 6. Fan-out | Pass | 100 messages per `/emails/batch` call (101 is `422`), 10 requests a second per team; one invalid address fails the whole batch (`422`, nothing sent), so validate first |
| 6. Send idempotency | Pass | Same `Idempotency-Key` returns the same id with one send; same key with a different body is `409`; works on `/emails/batch`; 24 h |
| 7. Events | Pass | `email.sent`, `email.delivered`, `email.bounced` (`bounce.type: Permanent`) within about a second; `email.complained` could not be triggered. Re-sending to a hard-bounced test address was not suppressed, so our own suppression is required |
| 8. Free tier | Unclear | 100 emails a day, 3,000 a month, counting sent and received. We went past 100 and sends and receives still worked, so the cap may be soft; unconfirmed. Requests without a `User-Agent` get `403` |

Not yet run: Outlook, Yahoo and Apple Mail (inbound and outbound), real complaint events, quota enforcement, Resend suppression-list behaviour.

**Resend decoder rules**

- Use only the `authentication` object; treat `dmarc == pass` as authenticated as the From domain, anything else as unauthenticated. Drop every sender-supplied `Authentication-Results` from the stored headers.
- Read threading headers and the full header set from the raw message, not the lowercased `headers` object (the `Date` value comes back mangled).
- Record the provider `Message-ID` per outbound message and recipient from `email.sent`; map inbound `In-Reply-To` and `References` to it.
- Set a `User-Agent`, validate all addresses before a batch, use `Idempotency-Key` equal to the outbox id.

**Parser rules learned (Mailgun)**

- Trust only the topmost `Authentication-Results` header, and only if its server name is Mailgun's and no other header claims that name; a sender can add their own. Otherwise there is no auth result. Parse it with a real RFC 8601 tokenizer: Mailgun's own comments contain `;`, and the HELO text is sender-controlled.
- Do not key off `dmarc=`. Work out alignment ourselves: DKIM pass with `header.d` equal to the From domain, or SPF pass with `smtp.mailfrom` equal to it. Compare domains case-insensitively.
- A message with no DKIM signature has no `dkim=` line; treat missing as none.
- Several `spf=` results appear (mailfrom and HELO); use the `smtp.mailfrom` one.
- `message-headers` is a list of pairs, not a map; headers can repeat, and Mailgun title-cases their names.
- Inline `cid:` images (listed in `content-id-map`) are kept and counted against the inline-image cap, not the attachment cap, and do not force individual sends by themselves (decision 4).
- Inbound arrives as urlencoded or multipart/form-data depending on attachments; handle both.

**Needed from you:** the two test subdomains and DNS access, an API key for each provider, a public URL for the webhook, and the test mailboxes. Free-tier limits to check against: [Resend limits](https://resend.com/docs/knowledge-base/account-quotas-and-limits), [Mailgun pricing](https://www.mailgun.com/pricing).

## Mail pipeline

Every inbound post is authorised before anything is rewritten, and only then is it fanned out according to each member's delivery mode.

&#91;embedded content: mail pipeline · 5 steps, 1 branch, 2 delivery paths\]

The highlighted step was the open risk: it depends on the provider reporting SPF/DKIM results. The spike confirmed Mailgun does (see the results above); how it treats forged `Authentication-Results` headers is still to be verified in M1b.

- **Inbound:** the poster's own SPF and DKIM are checked once, at step 2, and the verdict is stored with the message.
- **Outbound:** every delivered message is `From: "Name via List"`, signed by the list's own domain, so DMARC passes for every recipient whatever domain the poster uses.

## Permissions and delivery

Receiving and posting are separate permissions, both editable in the admin UI, and each member picks how often they get mail.

**Who can post**

- **List policy** (`post_policy`): `any_member` for open discussion, `approved_posters` for members with `can_post`, or `moderators_only` for announce-only. Owners and moderators can always post.
- **Per member:** `role` (owner, moderator, member) and a `can_post` override. The admin UI shows each member's effective permission.
- **Non-members and moderation:** per list, non-member posts are rejected, held or accepted, and moderation can hold every post or only a member's first N.
- **Unauthorised sender:** held for moderation, with moderators notified. No bounce reply, because replying to a forged From address sends backscatter to a third party.
- **Email posts on every list** must pass SPF/DKIM alignment at ingest or they are held. Posters can instead compose in the web UI after a magic-link sign-in, which avoids spoofing altogether.

**Delivery modes**

Members choose on a manage-subscription page reached from a signed link in every footer, or by email command such as `list+digest-weekly@`. State-changing email commands require an aligned sender or a confirmation round-trip.

| Mode | Behaviour |
| --- | --- |
| All | One email per post, sent as it arrives |
| Daily digest | One email a day at the list's digest time |
| Weekly digest | One email a week on the list's digest day |
| Web only | No email; read the archive |

**Digest mechanics.** Each member has a `digest_cursor`, the ID of the last message included. A scheduled job selects messages after the cursor, builds one email (thread index first, then full messages with quoted text trimmed and attachments linked from the archive), sends it and advances the cursor. A retry therefore cannot double-send, and switching mode mid-week loses nothing. Empty digests are not sent. Defaults are daily at 07:00 and weekly on Monday in the list's timezone, and admins set the default mode for new members.

Digest members cost one send per period instead of one per post, which matters on free tiers capped at 100 emails a day.

## Members, joining and GDPR

Every member carries a consent record, and every join path ends in a double opt-in confirmation that is only recorded when a person presses a button.

**Join paths**

- **Static-site form:** a plain HTML form posts `email`, optional `name`, a consent checkbox and a honeypot to `/lists/{slug}/subscribe`, with optional Turnstile. It redirects to a "check your email" page and works without JavaScript. The admin UI shows a copy-paste embed snippet.
- **Policies per list:** open (confirmation email only), approval (confirmation, then an admin approves) or invite-only (form disabled; admins send invitations).
- **Other paths:** email command (`list+join@`), admin add, CSV import.
- **Always:** the response is identical whether or not the address already exists, signup is rate-limited per IP and per address, and the confirmation page shows a button that acts on POST so scanners cannot confirm on someone's behalf.

**Consent record per member**

| Field | Meaning |
| --- | --- |
| requested\_at, confirmed\_at | When they asked, and when they pressed the confirm button |
| method | web form, email command, admin-added or import |
| source\_origin | The page or origin the form was submitted from |
| notice\_version | Version of the privacy notice shown at signup |
| unsubscribed\_at, reason | When and why they left |
| ip (optional) | Off by default, because an IP address is itself personal data |

**Import and export**

- **Export** is CSV with every field above, plus a per-member data export.
- **Import** accepts the same columns. Consent supplied by the importer is marked unverified, and the admin can send a re-confirmation email so members stay pending until they confirm.
- **Erasure** anonymises by default (see "Review decisions"): name and address are removed everywhere they are stored, leaving the message text, and the author shows as "Former member". An admin can choose deletion instead per request.

The org is the data controller, so each list has a place for its own privacy notice. UK GDPR and PECR apply; a discussion list is not marketing, so the main duties are consent records and easy unsubscribe.

## Privacy and content handling

Every outgoing message is rebuilt from scratch, so nothing about the poster leaks unless they chose to show their address.

**Hidden addresses**

- Default hidden; each member can choose to show theirs. A hidden member appears by display name only, and members can edit their display name.
- Outbound mail is `From: "Name via List" <list@domain>` with Reply-To set to the list, so replies stay on the list.
- "Visible" means the address appears in the message footer and the archive, not in Reply-To.
- Admins and moderators always see addresses, in the admin UI only; outbound mail is identical for every recipient. The privacy notice says so.
- Addresses inside message bodies, such as signatures, cannot be fully scrubbed; that is best-effort only.

**Header allowlist and threading**

- Only an allowlist of headers is copied from the original. `Received`, `X-Originating-IP` and similar are dropped.
- We generate our own Message-ID for every delivered message and keep a mapping to the original, so replies from any mail client still thread correctly.
- Added headers: `List-Id`, `List-Post`, `List-Unsubscribe` with `List-Unsubscribe-Post`, `Precedence: list`, `X-Auto-Response-Suppress: OOF, AutoReply`, an optional subject tag (placed after any `Re:`, `AW:` or `Fwd:` prefix) and a footer.

**HTML**

- An allowlist sanitiser (bluemonday) keeps basic formatting, links, lists and quotes. Styles, scripts and forms are removed. Embedded `cid:` images are kept (PNG, JPEG, GIF, WebP; EXIF stripped). Remote images (http/https only) are removed unless the list's `remote_images` setting is `allow`. Signatures are never treated as quoted text.
- Every message is sent as multipart with a generated plain-text alternative. No tracking pixels or link rewriting.

**Quoted replies**

- Detected heuristically: `>` prefixes, "On ... wrote:" lines, Outlook header blocks and "Original Message" separators.
- Trimming happens at render time, never at ingest, so the original is always recoverable. It applies to the archive and digests by default; for live email it is a per-list setting, off by default, because on top-posted replies the heuristics can hide real content.
- Tested against a corpus of real messages from Gmail, Outlook, Apple Mail and mobile clients, stored as golden files.

## Architecture

All list logic lives in one framework-free Go package, so the choice of web shell and the choice of email provider can each change without touching it.

&#91;embedded content: architecture · listcore with provider, shell and store\]

- **Provider interface:** `Inbound`, `SendBatch`, `Events` and `Capabilities`. Capabilities tell the core whether auth verdicts and attachments in batches are available. One adapter per provider.
- **Store interface:** SQLite through modernc (no CGO), FTS5 for archive search, and an outbox table so fan-out survives a crash and a retry never double-sends.
- **Web shell:** fresh Go (`net/http`, `html/template`, modernc SQLite, an own job runner) with a Preact frontend embedded via `go:embed` (decision 2). PocketBase was considered and rejected: it is pre-1.0 with no backward-compatibility guarantee, and its admin UI is a generic record editor.

## Hosting, cost and licence

The app needs an always-on host with a persistent volume, so it cannot run on free static hosting or a Cloudflare Worker, and it is not free for an org to run.

- **Hosting:** about $5/month. Railway's [free plan](https://docs.railway.com/pricing/free-plan) gives $1 of usage a month and sleeps services when idle; always-on needs Hobby at $5/month. A home server also works.
- **Email:** both providers' free tiers cap at 100 emails a day, which digests stretch but a busy list will exceed. Paid entry is $15 to $20/month (see the spike).
- **Against groups.io:** its [free plan](https://groups.io/static/pricing) covers up to 100 members with no daily send cap. The reasons to use this app instead are the org's own domain, its own data, and no per-member fees.
- **Licence:** AGPL-3.0. Section 13 means network users must be offered the source, so the web UI footer links to the repository. It is compatible with the MIT-licensed PocketBase and the BSD-style libraries planned.
- **Packaging:** a Docker image configured by environment variables, a first-run wizard that creates the owner, and a Railway or Fly template.

## Milestones and testing

> Status 1 Dec 2026: every milestone above is built (M0, M1, M1b as the Resend adapter, M2 including sign-in and CSV, M3, M4, M5, and the practical parts of M6). Nothing has had a live run. The deviations (server-rendered admin instead of Preact, no first-run web wizard, no email commands) are listed in `docs/HANDOFF.md`.

The spike has picked Mailgun (decision 1), so the build can start; the rest runs in this order.

1. **M0, spike:** the provider tests above. Done for Mailgun inbound, signing, outbound headers and bounces; the rest runs in M1b.
2. **M1, core pipeline:** one list, members added by hand, inbound to fan-out working against a fake provider. Then **M1b, Mailgun send adapter:** sending, events, fan-out limits, free-tier checks (test 8), Mailgun's retry timing, and whether it strips forged `Authentication-Results` headers.
3. **M2, joining:** magic-link sign-in, signup form and double opt-in, unsubscribe, consent records, CSV import and export.
4. **M3, permissions and delivery:** post policies, moderation queue, per-member delivery modes and digests.
5. **M4, archive:** threaded web archive with SQLite FTS5 search and quote trimming.
6. **M5, bounces and DNS:** bounce and complaint suppression, plus a DNS checklist in the admin UI for MX, SPF, DKIM and DMARC.
7. **M6, packaging:** Docker image, first-run wizard, deploy template and operator docs.

**Testing**

- A fake provider drives the pipeline tests, built from the payloads captured in the spike.
- A corpus of real-world messages from Gmail, Outlook, Apple Mail and mobile clients, kept as golden files for MIME parsing, sanitising and quote trimming.
- Before each release, send rewritten messages to real Gmail, Yahoo and Outlook inboxes and check DKIM and DMARC pass.
