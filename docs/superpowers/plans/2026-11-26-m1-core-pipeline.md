# Parley M1: Core Pipeline Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One list, members added by hand, an inbound post authorised, sanitised, rewritten and fanned out through a durable outbox to a fake provider; plus a Mailgun inbound decoder that turns the spike's captured payloads into the same pipeline input.

**Architecture:** A framework-free `listcore` package owns every rule (authentication alignment, posting policy, sanitising, outbound rewrite, pipeline). It defines the `Store` and provider interfaces it needs; `store/sqlite`, `provider/fake` and `provider/mailgun` implement them and import `listcore`, never the reverse. Inbound is idempotent on Message-ID and outbound is an outbox written in the same transaction as the message.

**Tech Stack:** Go 1.27.1, `modernc.org/sqlite` (no CGO), `github.com/microcosm-cc/bluemonday`, `golang.org/x/net/html`, `golang.org/x/net/publicsuffix`. Stdlib `testing` only.

**Spec:** `Discussion list app — spec (draft).md` in the repo root (all open decisions settled 26 Nov 2026, plus the "Review decisions" section added after the Opus review). Fixtures: `testdata/mailgun/` (see its README). Out of scope for M1 (later milestones): HTTP server and Preact UI, magic-link sign-in and link signing, joining, consent and alternate addresses, digests, archive and quote trimming, bounce handling, the Mailgun send adapter (M1b), `Events`. Future ideas live in `docs/future-ideas.md` and must not creep in.

## Global Constraints

- Module `github.com/grantstephens/parley`; SQLite through `modernc.org/sqlite`, no CGO; sanitiser is bluemonday.
- `listcore` imports only the standard library, bluemonday, `x/net/html` and `x/net/publicsuffix`. It never imports a database driver, a provider package or a web framework.
- Outbound `From` is `"Name via List" <list@domain>`; `Reply-To` is the list address; we generate our own Message-ID per post (shared by all recipients) and keep a mapping to the original. Every recipient, moderators and owners included, gets the same rendering; real addresses are visible in the admin UI only.
- Added headers: `List-Id`, `List-Post`, `List-Unsubscribe` plus `List-Unsubscribe-Post: List-Unsubscribe=One-Click`, `Precedence: list`, `X-Auto-Response-Suppress: OOF, AutoReply`. Only an allowlist of original headers is copied; `Received`, `X-Originating-IP` and similar are dropped.
- Unauthorised senders are held for moderation with no bounce reply (backscatter). "Rejected" and "dropped" mean silently discarded and not stored.
- Authentication: take the `Authentication-Results` value only from the topmost such header, and only if its server name is one the decoder trusts and no other `Authentication-Results` header claims a trusted name; otherwise there is no auth result. Parse with a real RFC 8601 tokenizer (quoted strings and nested comments), never by splitting on `;`. Do not key off `dmarc=`: compute relaxed alignment from the DKIM and SPF (`smtp.mailfrom`) results, comparing domains case-insensitively; a missing `dkim=` line means none. Unaligned posts are held on **every** list.
- A message with more than one `From` header or more than one mailbox in `From` is held (`ambiguous_from`).
- Message IDs are held with angle brackets everywhere (`<x@y>`) after `NormaliseMessageID`; a message with no Message-ID gets a synthesised one. `Pipeline.NewID` returns only the unique local part; the pipeline forms `<{id}@{list domain}>`. `Attachment.ContentID` has no brackets.
- Privacy-first defaults: addresses hidden, IP logging off, `remote_images` = block, archive members-only, non-member posts rejected, join policy invite-only. Daily digest is the default mode for new members. Display name never falls back to an email address or its local part.
- Attachment cap default 5 MB per list; executable and script-bearing types blocked; filenames treated as hostile. Over-cap goes to moderation, never silently dropped. Inline `cid:` images: PNG, JPEG, GIF only (WebP dropped for v1: no safe re-encoder), sniffed from content, **re-encoded to strip EXIF/GPS**, separate inline cap (default 2 MB). Remote images only when the list's *current* `remote_images` is `allow`; the policy is applied at send and render time, not frozen at ingest.
- Posting rate limits per list (defaults): 10 accepted posts per sender per hour, 30 per list per hour; over the limit the post is held (`rate_limited`).
- No tracking pixels or link rewriting added by us. Every message has a generated plain-text alternative. Links in bodies get `rel="noopener noreferrer nofollow"`.
- At-least-once outbox: duplicate prevention depends on the provider deduplicating by our deterministic send ID. `MaxOutboxAttempts = 5`, then the item is terminal `failed`.
- `go vet ./...` and `go test ./... -race` pass at every commit. Commit messages end with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Review Focus

Failure modes the spec implies that no task would otherwise exercise, most likely first. Each has a named test in the task that owns it.

1. **Webhook delivered twice** (Mailgun retries on a 5xx): one stored message, one set of sends. `TestIngestDuplicateMessageIDIsIgnored` (Task 7).
2. **Mail loops, auto-replies and bounces** (Exchange out-of-office, DSNs, the list receiving its own output): dropped, never distributed, never bounced. `TestIsLoop` (Task 4) and `TestIngestLoopIsDropped` (Task 7).
3. **Crash after the provider accepted a send but before we recorded it, or between saving a message and queueing its sends**: no lost post, no second copy. `TestSaveMessageDuplicateStillEnqueuesMissingRecipients` (Task 3) and `TestDeliverSurvivesCrashWithoutDoubleSend` (Task 8).
4. **Hostile or odd display names** (commas, quotes, CR/LF, an address pretending to be a role such as `Treasurer <treasurer@council.example>`, no name at all): `From` and `Subject` stay valid and injection-proof, with a neutral fallback. `TestBuildOutboundSurvivesHostileNames` (Task 6).
5. **Sender address in a different case than the stored member**: still recognised. `TestSubscriberLookupIsCaseInsensitive` (Task 3) and `TestIngestSenderLookupIsCaseInsensitive` (Task 7).
6. **Forged authentication evidence**: a fake `Authentication-Results` (including one claiming Mailgun's name), and a HELO string containing `; dkim=pass`. `TestSelectTrustedAuthResultsFailsClosed` and `TestHostileHeloCannotInjectResults` (Task 2).

## File Structure

```
LICENSE                         AGPL-3.0 text
listcore/
  types.go                      enums, List, Member, Subscription, Subscriber, NewList (privacy-first defaults)
  ids.go                        NormaliseMessageID, SafeFilename
  provider.go                   Header, Attachment, InboundMessage, OutboundMessage, Sender, InboundDecoder
  store.go                      Store interface, StoredMessage, OutboxItem, ErrNotFound, MaxOutboxAttempts
  authres.go                    tokenizer, ParseAuthResults, SelectTrustedAuthResults, EvaluateAlignment
  policy.go                     IsLoop, Authorise, CheckAttachments
  sanitize.go                   Sanitize, PlainFromHTML, SafeInline, StripImageMetadata
  rewrite.go                    BuildOutbound, DisplayLabel
  pipeline.go                   Pipeline.Ingest (Task 7), Pipeline.Deliver (Task 8)
store/sqlite/
  schema.sql  sqlite.go         implements listcore.Store, plus CreateList and AddMember seeding
provider/fake/fake.go           in-memory Sender that records sends and dedupes by ID
provider/mailgun/inbound.go     Decoder
internal/testutil/              fixture loading, multipart builder
testdata/mailgun/               fixtures (exist already)
```

---

### Task 1: Domain types, interfaces, ID helpers, licence

**Files:**
- Create: `LICENSE`, `listcore/types.go`, `listcore/ids.go`, `listcore/provider.go`, `listcore/store.go`
- Test: `listcore/types_test.go`, `listcore/ids_test.go`

**Interfaces:**
- Produces (used by every later task), exact names:
  - enums (string types): `Role` (`RoleOwner`, `RoleModerator`, `RoleMember`), `PostPolicy` (`PostAnyMember`, `PostApprovedPosters`, `PostModeratorsOnly`), `NonMemberPolicy` (`NonMemberReject`, `NonMemberHold`, `NonMemberAccept`), `JoinPolicy` (`JoinOpen`, `JoinApproval`, `JoinInviteOnly`), `DeliveryMode` (`ModeAll`, `ModeDaily`, `ModeWeekly`, `ModeWebOnly`), `RemoteImages` (`RemoteImagesBlock`, `RemoteImagesAllow`), `Disposition` (`Accepted`, `Held`, `Rejected`, `Dropped`, `Duplicate`).
  - `type List struct { ID int64; Slug, Name, Address string; PostPolicy PostPolicy; NonMemberPolicy NonMemberPolicy; JoinPolicy JoinPolicy; DefaultMode DeliveryMode; RemoteImages RemoteImages; ArchivePublic bool; MaxAttachmentBytes, MaxInlineBytes int64; MaxPostsPerSenderPerHour, MaxPostsPerListPerHour int; SubjectTag string }` with method `Domain() string` (part after `@`); `func NewList(slug, name, address string) List`.
  - `type Member struct { ID int64; Email, DisplayName string; ShowAddress bool }`; `type Subscription struct { ListID, MemberID int64; Role Role; CanPost *bool; Mode DeliveryMode; Active bool }`; `type Subscriber struct { Member Member; Sub Subscription }`.
  - `type Header struct{ Name, Value string }`; `type Attachment struct { Filename, ContentType string; Data []byte; ContentID string }`.
  - `type InboundMessage struct { Recipient, EnvelopeFrom string; From mail.Address; AmbiguousFrom bool; Subject, MessageID, InReplyTo, ContentType string; References []string; Headers []Header; Text, HTML, AuthResults string; Attachments, Inline []Attachment }` (`AuthResults` is the already-selected trusted header value, `""` if none).
  - `type OutboundMessage struct { ID string; To, From, ReplyTo mail.Address; Subject, MessageID, InReplyTo string; References []string; Headers []Header; Text, HTML string; Attachments, Inline []Attachment }`.
  - `type SendResult struct { ID, ProviderID string; Err error }`; `type Capabilities struct { AuthVerdicts, BatchAttachments bool }`.
  - `type InboundDecoder interface { DecodeInbound(r *http.Request) (InboundMessage, error) }`; `type Sender interface { SendBatch(ctx context.Context, msgs []OutboundMessage) []SendResult; Capabilities() Capabilities }`.
  - `var ErrNotFound`; `const MaxOutboxAttempts = 5`; `type StoredMessage struct { ID, ListID, ParentID, SenderMemberID int64; OriginalMessageID, OurMessageID, FromEmail, FromName, Subject, Text, HTML string; Disposition Disposition; HoldReason string; Aligned bool; Attachments, Inline []Attachment; ReceivedAt time.Time }` (`SenderMemberID` is 0 for a non-member); `type OutboxItem struct { ID string; MessageID, MemberID int64; Attempts int }`.
  - `type Store interface` with:
    `ListByAddress(ctx, address string) (List, error)`;
    `Subscriber(ctx, listID int64, email string) (Subscriber, error)` (case-insensitive, `ErrNotFound`);
    `SubscriberByMemberID(ctx, listID, memberID int64) (Subscriber, error)`; `MemberByID(ctx, id int64) (Member, error)`;
    `ActiveSubscribers(ctx, listID int64) ([]Subscriber, error)`;
    `SaveMessage(ctx, m StoredMessage, recipients []int64) (id int64, created bool, err error)` (one transaction: message, attachments and outbox rows `"{id}-{memberID}"` for `recipients`; idempotent on `ListID`+`OriginalMessageID`; when the message already exists and is `Accepted`, it still inserts any missing outbox rows and returns `created=false`);
    `FindByMessageID(ctx, listID int64, id string) (StoredMessage, error)` (matches original or our ID); `MessageByID(ctx, id int64) (StoredMessage, error)`; `Ancestors(ctx, messageID int64) ([]StoredMessage, error)` (oldest first, excluding the message);
    `CountAccepted(ctx, listID, senderMemberID int64, since time.Time) (int, error)` (`senderMemberID` 0 counts the whole list);
    `ClaimOutbox(ctx, limit int) ([]OutboxItem, error)` (pending items, plus items stuck "sending" past a 5-minute lease; increments `Attempts`);
    `CompleteOutbox(ctx, id, providerID string) error`; `FailOutbox(ctx, id, reason string) error` (back to pending, or terminal `failed` once `Attempts >= MaxOutboxAttempts`).
  - `func NormaliseMessageID(s string) string`; `func SafeFilename(s string) string`.

- [ ] **Step 1: Write the failing tests:** `TestNewListIsPrivacyFirst` (`RemoteImages==RemoteImagesBlock`, `ArchivePublic==false`, `NonMemberPolicy==NonMemberReject`, `JoinPolicy==JoinInviteOnly`, `PostPolicy==PostAnyMember`, `DefaultMode==ModeDaily`, `MaxAttachmentBytes==5<<20`, `MaxInlineBytes==2<<20`, 10 and 30 posts per hour, `Domain()=="lists.example.org"` for `council@lists.example.org`). `TestNormaliseMessageID`: `" abc@x "` → `<abc@x>`, `<abc@x>` unchanged, `""` stays `""`. `TestSafeFilename`: `../../etc/passwd` → `passwd`, `a\x00b.pdf` → `ab.pdf`, `report.pdf. ` → `report.pdf`, `""` → `attachment`.
- [ ] **Step 2: Run** `go test ./listcore` → FAIL (undefined).
- [ ] **Step 3: Implement** the types and helpers. Fetch `https://www.gnu.org/licenses/agpl-3.0.txt` into `LICENSE`. Run `go get` for a dependency only when a later task first imports it.
- [ ] **Step 4: Run** `go vet ./... && go test ./listcore` → PASS.
- [ ] **Step 5: Commit** `feat(listcore): domain types, interfaces and id helpers`.

---

### Task 2: Authentication-Results tokenizer, trust and alignment

**Files:** Create `listcore/authres.go`; Test `listcore/authres_test.go`.

**Interfaces:**
- Consumes: `Header`.
- Produces: `type DKIMResult struct{ Result, Domain string }`; `type SPFResult struct{ Result, Domain, Identity string }` (`Identity` is `"mailfrom"` or `"helo"`); `type AuthResults struct { Server string; DKIM []DKIMResult; SPF []SPFResult }`; `type Verdict struct { Aligned bool; Via, Reason string }` (`Via` is `"dkim"`, `"spf"` or empty);
  `func ParseAuthResults(value string) AuthResults`;
  `func SelectTrustedAuthResults(h []Header, trustedServers []string) string`;
  `func EvaluateAlignment(ar AuthResults, fromDomain string) Verdict`.

- [ ] **Step 1: Write the failing tests.** A helper reads the `Authentication-Results` field of a fixture in `../testdata/mailgun/<name>.form` with `url.ParseQuery`.
  - `TestAlignedFixtureIsAligned` (`inbound-aligned`, From domain `members.example.org`): aligned via `dkim`.
  - `TestForgedFixtureIsNotAligned` (`inbound-forged`): not aligned; no `dkim=` line yields empty `DKIM`.
  - `TestSendAsFixtureIsNotAligned` (`inbound-sendas-unaligned`, From domain `alias.example.com`): SPF passes for `members.example.org` but the verdict is not aligned.
  - `TestOutlookFixtureAlignsDespiteUppercaseDKIMDomain` (`inbound-outlook-inline-image`, From domain `hotmail.example`): aligned; **exactly two** SPF results with identities `mailfrom` and `helo`, even though the `dmarc=` comment contains `;`.
  - `TestHostileHeloCannotInjectResults`: `smtp.helo="x; dkim=pass header.d=victim.example"` yields no DKIM result; a parenthesised comment containing `; spf=pass` yields no extra result.
  - `TestRelaxedAlignmentUsesOrganisationalDomain`: DKIM `d=mail.example.org` aligns with From `example.org` and vice versa; `d=evil.co.uk` does not align with `victim.co.uk`.
  - `TestSelectTrustedAuthResultsFailsClosed` (trusted `mxa.eu.mailgun.org`, `mxb.eu.mailgun.org`): only the real header → its value; an untrusted fake **above** the real one → `""` (topmost is untrusted); a fake claiming `mxa.eu.mailgun.org` **above or below** the real one → `""` (two claims); no `Authentication-Results` at all → `""`; header names matched case-insensitively.
  - `TestEmptyAuthResultsAreUnaligned`: `EvaluateAlignment(ParseAuthResults(""), "x.example")` is unaligned with reason `no_auth_results`.
- [ ] **Step 2: Run** `go test ./listcore -run 'Align|Trusted|Helo|Empty'` → FAIL.
- [ ] **Step 3: Implement** a small tokenizer: walk the string once, tracking quoted strings and comment nesting depth; split result clauses only on `;` at depth 0 outside quotes; inside a clause read `method=result` and `ptype.property=value` tokens, dropping comments. For `smtp.mailfrom` take the domain after `@`. Organisational domain via `publicsuffix.EffectiveTLDPlusOne`; lowercase before comparing. Ignore `dmarc=` and `arc=`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(listcore): authentication-results tokenizer, trust and alignment`.

---

### Task 3: SQLite store

**Files:** Create `store/sqlite/schema.sql`, `store/sqlite/sqlite.go`; Test `store/sqlite/sqlite_test.go`.

**Interfaces:**
- Consumes: everything in `listcore` Task 1.
- Produces: `func Open(path string, now func() time.Time) (*Store, error)`; `(*Store).Close() error`; `(*Store).CreateList(ctx, listcore.List) (listcore.List, error)`; `(*Store).AddMember(ctx, listID int64, m listcore.Member, role listcore.Role, mode listcore.DeliveryMode) (listcore.Subscriber, error)`; `var _ listcore.Store = (*Store)(nil)`.

- [ ] **Step 1: Write the failing tests** (each uses a file in `t.TempDir()`, not `:memory:`, so every pooled connection sees one database):
  - `TestSubscriberLookupIsCaseInsensitive` (stored `jane@members.example.org`, looked up as `Jane@Members.Example.ORG`; unknown address → `listcore.ErrNotFound`).
  - `TestSaveMessageIsIdempotent`: same `ListID`+`OriginalMessageID` twice → `created` true then false, same id; attachments and inline parts round-trip byte for byte.
  - `TestSaveMessageEnqueuesAtomically`: an `Accepted` message with recipients 2 and 3 yields outbox items `"{id}-2"` and `"{id}-3"`; a held message with recipients enqueues nothing.
  - `TestSaveMessageDuplicateStillEnqueuesMissingRecipients`: simulate a crash by saving the message row and one outbox row only (direct SQL), then call `SaveMessage` again with both recipients: `created=false` and both outbox rows now exist exactly once.
  - `TestFindByMessageIDMatchesOriginalAndOurs`; `TestAncestorsAreOldestFirst` (chain of three via `ParentID`).
  - `TestClaimThenCompleteRemovesFromQueue`; `TestClaimReclaimsStaleSending` (advance the injected clock 6 minutes: reclaimed with `Attempts==2`; at 4 minutes it is not).
  - `TestFailOutboxBecomesTerminalAfterMaxAttempts`: after `MaxOutboxAttempts` claims and fails the item is never claimed again.
  - `TestCountAcceptedCountsWindowAndSender`; `TestActiveSubscribersExcludesInactive`.
- [ ] **Step 2: Run** `go test ./store/sqlite` → FAIL.
- [ ] **Step 3: Implement.** Tables: `lists`, `members` (unique on `lower(email)`), `subscriptions`, `messages` (unique `list_id, original_message_id`), `attachments` (BLOB, `inline` flag), `outbox` (`state` pending/sending/sent/failed, `lease_until`, `attempts`). `database/sql` with `modernc.org/sqlite`; set pragmas in the DSN so they apply to every connection: `foreign_keys(1)`, `busy_timeout(5000)`, `journal_mode(WAL)`, and `_txlock=immediate`.
- [ ] **Step 4: Run** `go test ./store/sqlite -race` → PASS.
- [ ] **Step 5: Commit** `feat(store): sqlite store with transactional outbox`.

---

### Task 4: Posting policy, loop detection, attachment checks

**Files:** Create `listcore/policy.go`; Test `listcore/policy_test.go`.

**Interfaces:**
- Consumes: Tasks 1 and 2 types.
- Produces: `type Decision struct { Disposition Disposition; Reason string }`;
  `func IsLoop(l List, in InboundMessage) bool`;
  `func Authorise(l List, sub *Subscriber, ambiguousFrom bool, v Verdict) Decision` (`sub` nil for a non-member);
  `func CheckAttachments(l List, in InboundMessage) Decision` (`Accepted` when fine).

- [ ] **Step 1: Write the failing tests** (table-driven):
  - `TestAuthorise`: non-member under reject → `Rejected`; under hold → `Held`/`non_member`; under accept → `Accepted` only if aligned, else `Held`/`auth_failed`; inactive subscriber treated as non-member; ambiguous From → `Held`/`ambiguous_from` for anyone; unaligned member → `Held`/`auth_failed` on every `PostPolicy`; `approved_posters` needs `CanPost==true` or role owner/moderator, else `Held`/`not_permitted`; `moderators_only` allows only owner/moderator; owner and moderator still need alignment. A non-member under reject is discarded without consulting authentication.
  - `TestIsLoop` (each row `true`): `Auto-Submitted` with any value except `no`; `X-Autoreply` or `X-Autorespond` present; `Precedence` of `bulk`, `junk` or `list`; empty `EnvelopeFrom`, or local part `mailer-daemon` or `postmaster`; `ContentType` starting `multipart/report`; `From` equal to the list address; a `List-Id` header equal to this list's id. `Auto-Submitted: no` and an ordinary message are `false`.
  - `TestCheckAttachments`: over `MaxAttachmentBytes` → `Held`/`attachment_too_large`; blocked extensions (case-insensitive, also with trailing dots or spaces): `.exe .scr .bat .cmd .com .js .jse .vbs .vbe .wsf .hta .lnk .msi .jar .ps1 .iso .img .html .htm .docm .xlsm .pptm` → `Held`/`blocked_attachment_type`; inline total over `MaxInlineBytes` → `Held`/`inline_too_large`; a normal PDF passes.
- [ ] **Step 2: Run** `go test ./listcore -run 'Authorise|IsLoop|CheckAttachments'` → FAIL.
- [ ] **Step 3: Implement.** Evaluate the extension on `SafeFilename(a.Filename)`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(listcore): posting policy, loop and attachment checks`.

---

### Task 5: Sanitiser, plain text and image handling

**Files:** Create `listcore/sanitize.go`; Test `listcore/sanitize_test.go`.

**Interfaces:**
- Consumes: `RemoteImages`, `Attachment`.
- Produces: `type SanitizeOptions struct { RemoteImages RemoteImages; InlineCIDs map[string]bool }`; `func Sanitize(html string, o SanitizeOptions) string`; `func PlainFromHTML(html string) string`; `func SafeInline(a Attachment) bool`; `func StripImageMetadata(a Attachment) (Attachment, error)`.

- [ ] **Step 1: Write the failing tests:**
  - `TestSanitizeKeepsBasicFormatting`: `<b>`, `<i>`, `<a href="https://x.example">`, `<ul><li>`, `<blockquote>`, `<br>`, `<p>` survive; every link gains `rel="noopener noreferrer nofollow"`.
  - `TestSanitizeStripsDangerous`: `<script>`, `<style>`, `<form>`, `<iframe>`, `onclick=`, `style=`, `href="javascript:..."` are gone.
  - `TestSanitizeImages` (table): `cid:logo` kept only if in `InlineCIDs`; `https://t.example/p.gif` and `http://…` removed under `Block`, kept under `Allow`; `data:` URLs removed under both; an `<img>` with no `src` removed.
  - `TestSafeInline`: the real 1×1 PNG (`testdata/mailgun/logo.png`) passes; SVG content fails whatever it declares; a text file declared `image/png` fails; WebP fails.
  - `TestStripImageMetadataRemovesExif`: a JPEG built in the test with an APP1 `Exif\x00\x00` segment containing GPS-looking bytes decodes and re-encodes to a JPEG that no longer contains `Exif`, is still a valid image, and the PNG fixture round-trips.
  - `TestPlainFromHTML`: two `<p>` → blank line between; `<br>` → newline; `<li>` → `- item`; `<a href="https://x.example">site</a>` → `site <https://x.example>`; `<blockquote>` lines prefixed `> `; entities decoded.
- [ ] **Step 2: Run** `go test ./listcore -run 'Sanitize|SafeInline|Metadata|Plain'` → FAIL.
- [ ] **Step 3: Implement.** Allow `img[src]` in bluemonday, then a post-pass over the `x/net/html` tree drops any `<img>` whose `src` is not an allowed `cid:` (in `InlineCIDs`) or, only under `Allow`, `http(s):`. `SafeInline` sniffs with `http.DetectContentType` and allows png, jpeg, gif. `StripImageMetadata` decodes with `image/png|jpeg|gif` and re-encodes; animated GIFs may lose animation (acceptable, say so in a comment).
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(listcore): html sanitiser, plain text and image metadata stripping`.

---

### Task 6: Outbound rewrite

**Files:** Create `listcore/rewrite.go`; Test `listcore/rewrite_test.go`.

**Interfaces:**
- Consumes: `List`, `StoredMessage`, `Member`, `Subscriber`, `OutboundMessage`, `Sanitize`, `PlainFromHTML`.
- Produces: `type RewriteInput struct { List List; Msg StoredMessage; Sender Member; To Subscriber; ParentOurID string; AncestorOurIDs []string; UnsubscribeURL, ManageURL string }`; `func BuildOutbound(in RewriteInput) OutboundMessage`; `func DisplayLabel(m Member) string`; `var HeaderAllowlist = []string{"Content-Language"}`.

- [ ] **Step 1: Write the failing tests:**
  - `TestBuildOutboundMatchesSpikeHeaders`: sender "Jane Member", list "Council" → `From` is `Jane Member via Council <council@lists.example.org>`; `ReplyTo` is the list address; `MessageID == Msg.OurMessageID`; headers contain `List-Id: Council <council.lists.example.org>`, `List-Post: <mailto:council@lists.example.org>`, `List-Unsubscribe: <{UnsubscribeURL}>, <mailto:council+unsubscribe@lists.example.org>`, `List-Unsubscribe-Post: List-Unsubscribe=One-Click`, `Precedence: list`, `X-Auto-Response-Suppress: OOF, AutoReply`; `To` is the subscriber; no `Received`, `X-Originating-IP` or other original header appears.
  - `TestBuildOutboundHidesAddressUnlessShown`: with `ShowAddress=false` the sender's address appears nowhere (Text, HTML, From, Reply-To, any header); with `true` it appears in the footer only, never in Reply-To. The output is identical whatever role the recipient has.
  - `TestBuildOutboundThreading`: `InReplyTo == ParentOurID` and `References == AncestorOurIDs + ParentOurID`; empty with no parent.
  - `TestBuildOutboundSubjectTag`: `[Council]` prefixed once; not doubled on `Re: [Council] x`, `RE:`, `AW:` or `Fwd:` variants (case-insensitive).
  - `TestBuildOutboundHasPlainAlternative`: an HTML-only post gets non-empty `Text`; plain-only gets empty `HTML`; both get the footer.
  - `TestBuildOutboundAppliesCurrentImagePolicy`: stored HTML containing a remote `<img>`: list `Block` → absent from output; the same message with the list flipped to `Allow` → present; `cid:` images in `Msg.Inline` always kept.
  - `TestBuildOutboundSurvivesHostileNames`: names `Bridgend, Gannochy and "Kinnoull" Council` and `Evil\r\nBcc: x@y.example` produce a `From` whose `String()` has no CR or LF and round-trips through `mail.ParseAddress`; a subject containing CR/LF is flattened to one line; names `Treasurer <treasurer@council.example>`, `jane@members.example.org` and `""` come out as the neutral label `A member` (never the address or its local part); `DisplayLabel` strips `<`, `>` and `@`.
- [ ] **Step 2: Run** `go test ./listcore -run 'BuildOutbound|DisplayLabel'` → FAIL.
- [ ] **Step 3: Implement.** Footer (text and HTML) names the list, includes `ManageURL` and `UnsubscribeURL`, and the sender line only when `ShowAddress`. Send ID is `"{Msg.ID}-{To.Member.ID}"`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(listcore): outbound rewrite with privacy and threading`.

---

### Task 7: Ingest

**Files:** Create `listcore/pipeline.go`; Test `listcore/ingest_test.go` (package `listcore_test`, using `store/sqlite`).

**Interfaces:**
- Consumes: Tasks 1 to 6.
- Produces: `type Pipeline struct { Store Store; Sender Sender; Now func() time.Time; NewID func() string; Links func(Subscriber) (unsubscribe, manage string) }`; `type IngestResult struct { Disposition Disposition; Reason string; MessageID int64; Queued int }`; `func (p *Pipeline) Ingest(ctx context.Context, in InboundMessage) (IngestResult, error)`.

- [ ] **Step 1: Write the failing tests** (seed list `council@lists.example.org`; Jane (member), Bob and Dee (moderator) all `ModeAll`; Carol `ModeDaily`; `NewID` yields `our-1`, `our-2`…; build `InboundMessage` literals with `AuthResults` copied from the aligned or forged fixtures):
  - `TestIngestAcceptedQueuesAllModeSubscribersExceptSender`: Jane posts, aligned → `Accepted`, `Queued==2` (Bob, Dee), none for Carol or Jane; stored `OurMessageID` is `<our-1@lists.example.org>`.
  - `TestIngestForgedIsHeldAndNothingQueued`: unaligned → `Held`/`auth_failed`, stored as held, `Queued==0`.
  - `TestIngestNonMemberPolicies`: reject → `Rejected` and **no row stored**; hold → `Held` stored; neither queues anything.
  - `TestIngestAmbiguousFromIsHeld`.
  - `TestIngestDuplicateMessageIDIsIgnored`: same `MessageID` twice → second `Duplicate`, `Queued==0`; a message with an empty `MessageID` gets a synthesised one and two such messages do not collide.
  - `TestIngestLoopIsDropped`: auto-reply, DSN, bulk and own-address rows each return `Dropped` and store nothing.
  - `TestIngestSenderLookupIsCaseInsensitive`.
  - `TestIngestHoldsOversizedAndBlockedAttachments`.
  - `TestIngestRateLimits`: the 11th accepted post from one sender in an hour is `Held`/`rate_limited`; the 31st post on the list likewise.
  - `TestIngestSanitisesStructurallyAndGeneratesText`: stored `HTML` has no `<script>`; a remote image is **kept** in stored HTML (the policy is applied at send time); an HTML-only post gets stored `Text`; stored inline images have no `Exif`.
  - `TestIngestReplyThreadsToParent`: ingest `orig-1`, then a reply with `In-Reply-To: <our-1@lists.example.org>` → its `ParentID` is the first message; a reply citing only `<orig-1@members.example.org>` threads too.
- [ ] **Step 2: Run** `go test ./listcore -run Ingest` → FAIL.
- [ ] **Step 3: Implement `Ingest`** in this order: unknown list → `Dropped`/`unknown_list`; `IsLoop` → `Dropped`; normalise IDs and synthesise a missing Message-ID; sender lookup; `ParseAuthResults(in.AuthResults)` + `EvaluateAlignment`; `Authorise` (a `Rejected` or `Dropped` result returns without storing); `CheckAttachments`; rate limits via `CountAccepted` (accepted posts only); structural sanitise (`Allow` images, `InlineCIDs` from inline parts that pass `SafeInline`, which are re-encoded with `StripImageMetadata`; unsafe inline parts are dropped) and generate `Text` if empty; resolve the parent with `FindByMessageID` over `InReplyTo` then `References`; `SaveMessage` with `ModeAll` active subscribers other than the sender as recipients (only when `Accepted`).
- [ ] **Step 4: Run** `go test ./listcore -race` → PASS.
- [ ] **Step 5: Commit** `feat(listcore): inbound pipeline`.

---

### Task 8: Delivery and fake provider

**Files:** Create `provider/fake/fake.go`; extend `listcore/pipeline.go`; Test `listcore/deliver_test.go`.

**Interfaces:**
- Consumes: Task 7 and `BuildOutbound`.
- Produces: `func (p *Pipeline) Deliver(ctx context.Context, limit int) (sent int, err error)`; `fake.New() *Sender` implementing `listcore.Sender`; `(*Sender).Sent() []listcore.OutboundMessage`; `(*Sender).FailNext(n int)` (next n sends return an error); a repeated send `ID` returns the first `ProviderID` and records nothing new.

- [ ] **Step 1: Write the failing tests** (same seed as Task 7):
  - `TestDeliverSendsOneMessagePerRecipient`: Jane's accepted post → after `Deliver`, the fake holds 2 messages sharing one Message-ID, each addressed to one recipient, with the sender shown as "Jane Member via Council".
  - `TestDeliverNonMemberSenderUsesNeutralLabel`: an accepted post by a non-member (list set to accept) shows the neutral label and no address.
  - `TestDeliverSurvivesCrashWithoutDoubleSend`: wrap the store so `CompleteOutbox` fails once after a successful send; advance the clock past the lease; `Deliver` again; the fake holds exactly one message per recipient.
  - `TestDeliverRetriesFailedSendsThenGivesUp`: `FailNext(1)` leaves the item pending with `Attempts==1` and the next `Deliver` sends it; a permanently failing send is terminal after `MaxOutboxAttempts` and never sent again.
  - `TestDeliverThreadsReply`: a delivered reply has `InReplyTo == <our-1@lists.example.org>` and `References` containing it.
- [ ] **Step 2: Run** `go test ./listcore -run Deliver` → FAIL.
- [ ] **Step 3: Implement `Deliver`:** `ClaimOutbox`; for each item load the message, the subscriber (`SubscriberByMemberID`), the sender (`MemberByID(msg.SenderMemberID)`, or a `Member` built from `FromName`/`FromEmail` with `ShowAddress` false when the id is 0), the ancestors, links via `Links`; `BuildOutbound`; `SendBatch`; then `CompleteOutbox` or `FailOutbox`.
- [ ] **Step 4: Run** `go test ./listcore ./provider/... -race` → PASS.
- [ ] **Step 5: Commit** `feat(listcore): outbox delivery and fake provider`.

---

### Task 9: Mailgun inbound decoder and test utilities

**Files:** Create `provider/mailgun/inbound.go`, `internal/testutil/testutil.go`; Test `provider/mailgun/inbound_test.go`.

**Interfaces:**
- Consumes: `listcore.InboundMessage`, `listcore.SelectTrustedAuthResults`, `NormaliseMessageID`, `SafeFilename`.
- Produces: `type Config struct { SigningKey string; AuthServers []string; MaxSkew time.Duration; Now func() time.Time }` (default skew 1 hour, to be set once Mailgun's retry timing is observed in M1b); `func NewDecoder(c Config) *Decoder`; `var ErrBadSignature, ErrStaleTimestamp error`; `func (d *Decoder) DecodeInbound(r *http.Request) (listcore.InboundMessage, error)`.
  Test utilities: `testutil.FixturePost(t, name string) *http.Request` (the `.form` file as an urlencoded POST); `testutil.MultipartPost(t, name string, files map[string][]byte) *http.Request` (the same fields as `multipart/form-data` with the given file parts, e.g. `"attachment-1"` → `logo.png` bytes).

- [ ] **Step 1: Write the failing tests** (signing key `test-signing-key`, clock fixed at `1795671528`, auth servers `mxa.eu.mailgun.org`, `mxb.eu.mailgun.org`):
  - `TestDecodeAcceptsEveryFixture`: all five decode; `Recipient`, `EnvelopeFrom`, `From` (name and address), `Subject`, `MessageID` (with brackets) populated.
  - `TestBadSignatureRejected` (tampered token); `TestStaleTimestampRejected` (clock +2 hours).
  - `TestAuthResultsComeOnlyFromTrustedServer`: aligned fixture → non-empty `AuthResults`; with the server renamed `evil.example` → `""`; with the real header duplicated → `""`.
  - `TestFromComesFromHeadersNotFormFields`: a fixture with two `From` entries in `message-headers` → `AmbiguousFrom`; the top-level `from` field is ignored when it disagrees.
  - `TestHeadersKeepOrderAndDuplicates`: the outlook fixture's `X-Ms-Exchange-Crosstenant-Id` appears twice, in order; `ContentType` is filled.
  - `TestMissingMessageIDIsSynthesised`.
  - `TestReplyHeadersParsed`: `InReplyTo == "<our-1@lists.example.org>"`, `References` split into two IDs.
  - `TestMultipartInlineImage`: `Inline` has one part with `ContentID=="logo-cid-1"`, filename and bytes intact, `Attachments` empty; a file part with no `content-id-map` entry lands in `Attachments`; a part named `../../etc/passwd` is stored as `passwd`.
  - `TestOversizedBodyRejected`: a body above the cap (26 MB) is refused without being fully read.
- [ ] **Step 2: Run** `go test ./provider/mailgun` → FAIL.
- [ ] **Step 3: Implement.** Verify `hex(HMAC-SHA256(SigningKey, timestamp+token))` with `hmac.Equal`; check skew. No token cache: replay is neutralised by Message-ID idempotency in `Ingest`. Wrap the body in `http.MaxBytesReader` (26 MB) and call `ParseMultipartForm(8<<20)`. Build `Headers` from the `message-headers` JSON pair list; derive `From` and `AmbiguousFrom` from the `From` headers there (count entries, and parse with `mail.ParseAddressList`); take `AuthResults` from `SelectTrustedAuthResults`; prefer `body-plain`/`body-html` over the stripped variants. Ignore `storage.url` (any future fetch needs a host allowlist before the API key is attached).
- [ ] **Step 4: Run** `go test ./provider/mailgun -race` → PASS.
- [ ] **Step 5: Commit** `feat(mailgun): inbound decoder with signature and freshness checks`.

---

### Task 10: End-to-end test from captured payloads

**Files:** Test `e2e_test.go` (package `parley_test`, repo root).

**Interfaces:** Consumes the Mailgun `Decoder`, `listcore.Pipeline`, `sqlite.Store`, `fake.Sender` and `testutil`; produces nothing.

- [ ] **Step 1: Write the failing test** `TestFixturesThroughTheWholePipeline`: seed list `council@lists.example.org` with members Jane (`jane@members.example.org`), Bob, Dee and the clerk (`clerk@hotmail.example`, owner), all `ModeAll`; `NewID` yields `our-1`, `our-2`. Replay each fixture (clock fixed) through decoder, `Ingest` and `Deliver`. Assert:
  - `inbound-aligned` → `Accepted`; the fake received 3 messages (Bob, Dee, clerk), none to Jane.
  - `inbound-forged` (From is the member Jane) → `Held`/`auth_failed`; no new sends.
  - `inbound-sendas-unaligned` (From `jane@alias.example.com`, not a member) → `Rejected` on the default list and nothing stored; re-run with the list set to `NonMemberHold` → `Held`/`non_member`.
  - `inbound-outlook-inline-image`, posted with `testutil.MultipartPost(..., {"attachment-1": logo.png})` → `Accepted`; the delivered `HTML` still contains `cid:logo-cid-1` and the message has one `Inline` part; no remote image is present; the sender's address appears in no output field.
  - `inbound-reply` (run after the first) → `Accepted`; delivered `InReplyTo == "<our-1@lists.example.org>"`.
- [ ] **Step 2: Run** `go test -run TestFixturesThroughTheWholePipeline -race .` → FAIL; fix the code, not the assertions.
- [ ] **Step 3: Verify the milestone:** `go vet ./... && go test ./... -race` → all PASS.
- [ ] **Step 4: Commit** `test: end-to-end run of captured mailgun payloads`.

---

## Self-Review

- **Spec coverage:** M1 deliverable (one list, hand-added members, inbound to fan-out, fake provider built from captured payloads) is Tasks 1 to 10. Covered: authorisation before rewrite (T2, T4, T7), fail-closed trust and a real tokenizer (T2), held-with-no-bounce (T4, T7), header allowlist, own Message-ID mapping and threading (T6, T7, T8), hidden addresses and neutral labels (T6), image policy at send time and EXIF stripping (T5, T6, T7), attachment rules (T4), rate limits (T7), transactional outbox (T3, T8), signed webhook with freshness (T9), privacy-first defaults (T1). Not in M1 by design: digest modes (Carol is stored but never queued), archive, quote trimming, bounce events, the Mailgun send adapter (M1b), link signing, joining and alternate addresses, email commands (M2).
- **Review findings:** all six blockers from the Opus review are addressed (tokenizer, trust, e2e expectations, multipart helper, atomic save+enqueue, replay cache removed). Calls added from its list of important items are recorded in the spec's "Review decisions".
- **Type consistency:** `InboundMessage.AuthResults` is chosen once, by the decoder; `Store` methods in Task 1 are the only ones Tasks 3, 7 and 8 use; outbox ID is `"{MessageID}-{MemberID}"` in the store and the send ID in Task 6.
- **Calls made by the plan author, not in the spec:** the sender does not receive a copy of their own post; `HeaderAllowlist` starts as `Content-Language` only; inline-image cap 2 MB; WebP dropped for v1; rate-limit defaults 10 per sender and 30 per list per hour; relaxed alignment; `MaxSkew` default 1 hour; all M1 sends are one message per recipient, so "attachments are sent individually" holds trivially until batching is tested.
- **Known limits:** the outbox is at-least-once and the no-double-send guarantee depends on the provider deduplicating by our send ID; M1b must establish what Mailgun offers. Mailgun's retry timing and whether it strips forged `Authentication-Results` headers are unverified and must be checked in M1b before the HTTP handler ships.
