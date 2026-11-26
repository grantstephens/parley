# Parley M1b: Resend Adapter Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Real mail in and out through Resend: a signed webhook receiver that ingests inbound posts, a sender that delivers the outbox exactly once per item, delivery events that record mailbox Message-IDs and suppress bouncing members, and a runnable `cmd/parley`.

**Architecture:** `provider/resend` implements `listcore.Sender` and the inbound decode, importing `listcore` and never the reverse. Resend replaces our `Message-ID`, so the outbox records the real one per recipient (from the `email.sent` event) and reply threading is built per recipient from the IDs that member's mailbox actually holds. A thin `internal/httpd` verifies the Svix signature once, dispatches by event type and chooses the HTTP status so Resend's retries do the right thing.

**Tech Stack:** Go 1.27.1, stdlib `net/http`, `crypto/hmac`, `modernc.org/sqlite`. No new dependencies.

**Spec:** `Discussion list app — spec (draft).md`, decision 1 and the "Results: Resend" and "Resend decoder rules" sections. Fixtures: `testdata/resend/` (see its README). The M1 plan is `docs/superpowers/plans/2026-11-26-m1-core-pipeline.md`. Out of scope: Mailgun adapter (fallback only), join and consent flows, digests, archive UI, the admin UI, DNS or domain setup, batch sending (see Ruling below).

**Ruling (batching):** Resend's `Idempotency-Key` on `/emails/batch` covers the whole request, not each message, so a re-claimed outbox could be re-batched differently and double-send. The sender therefore uses `POST /emails` with one key per outbox item, paced at 8 requests a second (limit is 10). A 300-member list takes about 40 s per post. Batch can be added later only with deterministic batch composition.

## Global Constraints

- Module `github.com/grantstephens/parley`; `listcore` imports only stdlib, bluemonday, `x/net/html`, `x/net/publicsuffix`. `provider/resend` imports `listcore` and stdlib only.
- Every Resend API call sends a `User-Agent` (default `parley/0`); without one Resend answers `403`. The API key is sent only to the API base URL, never to a download URL, and is never logged or put in an error string.
- Inbound auth: use only the `authentication` object from `GET /emails/receiving/{id}`. `dmarc == "pass"` means aligned; `gray`, `fail`, `unknown`, `processing_failed` or a null object means not aligned. Never read `Authentication-Results`, `Received-SPF` or `ARC-Authentication-Results` from the message: drop them from `InboundMessage.Headers`.
- Outbound: our `Message-ID` is not sent (Resend replaces it). `In-Reply-To`, `References`, `List-*`, `Auto-Submitted`, `Precedence` and the allowlisted extras are sent as headers. `Idempotency-Key` equals the outbox ID `"{messageID}-{memberID}"`; Resend retains keys 24 h and `MaxOutboxAttempts` backoff stays well inside that.
- Webhooks: Svix scheme. Signed content is `{svix-id}.{svix-timestamp}.{raw body}`, HMAC-SHA256 with the base64-decoded secret (after the `whsec_` prefix), base64-encoded, header `svix-signature` holding space-separated `v1,<sig>` entries. Timestamp tolerance 5 minutes either side. Retries reuse the `Svix-Id` with a fresh timestamp and signature and must be accepted; handlers are idempotent.
- Download URLs: https only, host ends `.resend.app`, redirects only to such hosts, per-attachment cap 25 MB.
- `go vet ./...` and `go test ./... -race` pass at every commit. Commit messages end with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01TjpJERaNEhYaJiLeVPf86g`.
- There is no deployed database, so schema changes edit `store/sqlite/schema.sql` directly with no migration.

## Review Focus

1. A captured webhook replayed after 5 minutes is rejected; a Resend retry (same `Svix-Id`, fresh signature) is accepted and processing it twice stores one message, one provider Message-ID and one suppression. (Task 4, Task 7)
2. A sender-supplied `Authentication-Results` (the forged fixture) never reaches `InboundMessage.Headers` or the store, and `dmarc` values other than `pass`, including a null `authentication`, hold the post. (Task 5)
3. A download URL on another host, an `http` URL, or a redirect off `.resend.app` is refused, and the API key is never sent to the CDN. (Task 5)
4. A send that succeeded but whose `CompleteOutbox` was lost is retried with the same `Idempotency-Key` and ends `done` with the same `ProviderID`; a `409` body mismatch and any `4xx` are permanent and are not retried. (Task 3, Task 2)
5. A reply is threaded against the recipient's own copy of the parent; when the parent's mailbox ID is not yet known it falls back to our ID without error; a suppressed member's already-queued rows are skipped. (Task 1, Task 2)

---

### Task 1: Store support for provider Message-IDs, terminal failure and suppression

**Files:**
- Modify: `listcore/store.go`, `store/sqlite/schema.sql`, `store/sqlite/sqlite.go`
- Test: `store/sqlite/sqlite_test.go`

**Interfaces:**
- Produces, added to `listcore.Store`:
  - `AbandonOutbox(ctx, it OutboxItem, reason string) error`: terminal `failed` regardless of attempts; same lease check as `FailOutbox` (`ErrLostLease`).
  - `RecordProviderMessageID(ctx, providerID, messageID string) error`: sets `outbox.provider_message_id` on the row whose `provider_id` matches; no matching row returns `ErrNotFound` (the `email.sent` event can beat `CompleteOutbox`, which runs after the send call returns; Task 7 turns this into a retry); `messageID` stored normalised with brackets.
  - `MailboxMessageIDs(ctx, memberID int64, messageIDs []int64) (map[int64]string, error)`: for each stored message the Message-ID held in that member's mailbox: its `original_message_id` when the member sent it, otherwise the member's `outbox.provider_message_id` when non-empty; entries without either are absent.
  - `SuppressMember(ctx, email, reason string) error`: idempotent; `Subscriber`, `SubscriberByMemberID` and `ActiveSubscribers` report a suppressed email as `Sub.Active == false` (not returned by `ActiveSubscribers`).
- Changes: `FindByMessageID` also matches `outbox.provider_message_id` and returns the stored message that outbox row belongs to.
- Schema: `outbox.provider_message_id TEXT NOT NULL DEFAULT ''` plus an index on it; table `suppressions(email TEXT PRIMARY KEY COLLATE NOCASE, reason TEXT NOT NULL, at INTEGER NOT NULL)`.

- [ ] **Step 1: Write failing tests** in `store/sqlite/sqlite_test.go`: `TestAbandonOutboxIsTerminalImmediately` (Attempts 1, state `failed`, a later `ClaimOutbox` returns nothing, stale item gives `ErrLostLease`); `TestRecordProviderMessageIDThenFind` (complete an item with provider id `p1`, record `<x@amazonses.com>`, `FindByMessageID` of that ID returns the message; recording for an unknown provider id returns `ErrNotFound`); `TestMailboxMessageIDs` (sender gets the original ID, a recipient gets the recorded ID, a message with no recorded ID is absent from the map); `TestSuppressedMemberIsInactiveEverywhere` (after `SuppressMember` with different letter case, `ActiveSubscribers` omits them and `SubscriberByMemberID` shows `Active == false`; calling twice is fine).
- [ ] **Step 2: Run** `go test ./store/sqlite -run 'Abandon|ProviderMessageID|MailboxMessageIDs|Suppressed' -race`. Expected: FAIL (methods missing).
- [ ] **Step 3: Implement** the interface additions, schema and sqlite methods. `AbandonOutbox` shares its claim check with `FailOutbox`; suppression is applied by a `LEFT JOIN suppressions` in the subscriber queries.
- [ ] **Step 4: Run** `go vet ./... && go test ./... -race -count=1`. Expected: PASS (existing tests unchanged).
- [ ] **Step 5: Commit** `feat(store): provider message ids, terminal outbox failure, suppression`.

### Task 2: Pipeline: provider-verified auth, permanent send errors, per-recipient threading

**Files:**
- Modify: `listcore/provider.go`, `listcore/pipeline.go`, `provider/fake/fake.go`
- Test: `listcore/pipeline_test.go`, `e2e_test.go`

**Interfaces:**
- Consumes: Task 1 store methods.
- Produces:
  - `InboundMessage.AuthVerified bool`: the provider established DMARC-aligned authentication; `Ingest` then uses `Verdict{Aligned: true, Via: "provider"}` instead of `EvaluateAlignment` and ignores `AuthResults`.
  - `SendResult.Permanent bool`: with `Err != nil`, `Deliver` calls `Store.AbandonOutbox` instead of `FailOutbox`.
  - `provider/fake`: `FailNextPermanent(n int)` beside `FailNext`.
  - `Pipeline.HandleDelivery(ctx, DeliveryEvent) error` and type `DeliveryEvent{Kind DeliveryKind; ProviderID, MessageID, Recipient string; Permanent bool}` with `DeliveryKind` constants `EventSent`, `EventDelivered`, `EventBounced`, `EventComplained`. `EventSent` calls `RecordProviderMessageID`; `EventBounced` with `Permanent` and `EventComplained` call `SuppressMember(Recipient, kind-reason)`; others are ignored.
- Threading change: `render` builds `In-Reply-To` and `References` from `Store.MailboxMessageIDs(it.MemberID, [parent and ancestor ids])`, substituting each ancestor's `OurMessageID` only when that map has no entry. `threadCtx` keeps the ancestor message ids for this.

- [ ] **Step 1: Write failing tests:** `TestIngestTrustsProviderVerifiedAuth` (AuthVerified true with empty AuthResults is Accepted for a member; false and empty is held `unaligned`); `TestDeliverAbandonsPermanentErrors` (one `FailNextPermanent` item is `failed` after one attempt, a plain `FailNext` item is retried); `TestReplyIsThreadedAgainstEachRecipientsOwnCopy` (members A, B, C; A posts M1; record provider IDs `<pB@x>` and `<pC@x>` via `HandleDelivery(EventSent)` after delivery; B replies using `In-Reply-To: <pB@x>`, which resolves the parent; delivering the reply gives A `In-Reply-To` = M1's original ID, C `In-Reply-To` = `<pC@x>`, and `References` ends with the same ID); `TestThreadingFallsBackToOurIDWhenMailboxIDUnknown` (no recorded IDs: headers use `OurMessageID`, no error); `TestSuppressedMemberIsSkippedAtDeliver` (a queued row for a member suppressed after queueing completes as `skipped:inactive`); `TestHandleDeliveryIsIdempotent` (the same `EventSent` and `EventBounced` twice leaves one recorded ID and one suppression).
- [ ] **Step 2: Run** `go test ./listcore . -race -run 'ProviderVerified|AbandonsPermanent|OwnCopy|FallsBack|SuppressedMember|HandleDelivery'`. Expected: FAIL.
- [ ] **Step 3: Implement** the types, `Ingest` branch, `Deliver` branch, `HandleDelivery`, per-recipient threading and the fake's permanent mode.
- [ ] **Step 4: Run** `go vet ./... && go test ./... -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(listcore): provider-verified auth, permanent send errors, per-recipient threading`.

### Task 3: Resend sender

**Files:**
- Create: `provider/resend/client.go`, `provider/resend/sender.go`
- Test: `provider/resend/sender_test.go`

**Interfaces:**
- Produces:
  - `type Config struct { APIKey, BaseURL, UserAgent string; HTTPClient *http.Client; RatePerSecond float64; Retries int }` (defaults `https://api.resend.com`, `parley/0`, 8, 3).
  - `func NewSender(c Config) *Sender` implementing `listcore.Sender`; `Capabilities()` returns `{AuthVerdicts: true, BatchAttachments: true}`.
  - `SendBatch` sends each message with `POST {base}/emails`, header `Idempotency-Key: msg.ID`, JSON body `from`, `to` (one `"Name <addr>"`), `reply_to`, `subject`, `text`, `html`, `headers` (message headers plus `In-Reply-To` and `References` joined by a space; never `Message-ID`), `attachments` (`filename`, base64 `content`, `content_type`, and `content_id` for inline parts). It returns one `SendResult{ID: msg.ID, ProviderID: <response id>}` per message, in order.
  - Error classes: `429` honours `Retry-After` up to `Retries` times in the call then is transient; `5xx` and network errors are transient; a `409` named `concurrent_idempotent_requests` is transient; every other `4xx` (including `409 invalid_idempotent_request` and `422`) is `Permanent`. A `429` with `daily_quota_exceeded` or `monthly_quota_exceeded` is transient with no in-call retry. Error text is the API's `name` and `message` only.

- [ ] **Step 1: Write failing tests** against an `httptest.Server`: `TestSendMapsMessageAndIdempotencyKey` (exact JSON fields, `User-Agent` set, `Authorization: Bearer`, `Idempotency-Key` equals the ID, no `Message-ID` header, both `In-Reply-To` and `References` present); `TestSendSetsContentIDForInline`; `TestSendRetriesAfter429WithinCall` (two `429` with `Retry-After: 0` then `200`); `TestSendClassifiesErrors` (table: `422`, `409 invalid_idempotent_request`, `403` permanent; `500`, `429 daily_quota_exceeded`, `409 concurrent_idempotent_requests`, connection reset transient); `TestSendPacesRequests` (10 messages at `RatePerSecond: 20` take at least 0.4 s); `TestSameIDGivesSameProviderIDOnRetry` (server returns the stored ID for a repeated key; two calls give equal `ProviderID`); `TestErrorsNeverContainTheAPIKey`.
- [ ] **Step 2: Run** `go test ./provider/resend -race`. Expected: FAIL (package missing).
- [ ] **Step 3: Implement** with a small token pacer and `encoding/json`; one shared `do(ctx, method, path, body)` in `client.go` used by later tasks.
- [ ] **Step 4: Run** `go test ./provider/resend -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(resend): sender with per-item idempotency keys`.

### Task 4: Svix webhook verification

**Files:**
- Create: `provider/resend/webhook.go`
- Test: `provider/resend/webhook_test.go`

**Interfaces:**
- Produces:
  - `type Event struct { SvixID, Type string; Created time.Time; Data json.RawMessage }`.
  - `func NewVerifier(secret string, now func() time.Time) (*Verifier, error)`: accepts `whsec_<base64>`; an empty or undecodable secret is an error (fail closed).
  - `func (v *Verifier) Verify(h http.Header, body []byte) (Event, error)`; `var ErrBadSignature, ErrStaleTimestamp = errors.New(...)`.
  - The envelope is `{"type": "...", "created_at": "...", "data": {...}}`; `Event.Data` is the `data` object.

- [ ] **Step 1: Write failing tests** with a locally signed request helper: `TestVerifyAcceptsValidSignature`; `TestVerifyAcceptsAnyOfSeveralSignatures`; `TestVerifyRejectsTamperedBody`; `TestVerifyRejectsWrongSecret`; `TestVerifyRejectsStaleAndFutureTimestamps` (beyond 5 minutes); `TestVerifyRejectsMissingHeaders`; `TestRetryWithSameSvixIDAndFreshSignatureIsAccepted`; `TestNewVerifierRejectsEmptySecret`.
- [ ] **Step 2: Run** `go test ./provider/resend -run Verify -race`. Expected: FAIL.
- [ ] **Step 3: Implement** `Verifier` with `hmac.Equal` for comparison; keep no per-ID state.
- [ ] **Step 4: Run** `go test ./provider/resend -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(resend): svix webhook verification`.

### Task 5: Inbound decode

**Files:**
- Create: `provider/resend/inbound.go`
- Test: `provider/resend/inbound_test.go`

**Interfaces:**
- Consumes: Task 3 `Config`/`do`, Task 4 `Verifier`/`Event`.
- Produces:
  - `type Decoder struct{...}`; `func NewDecoder(c Config, v *Verifier) *Decoder`.
  - `func (d *Decoder) FromEvent(ctx context.Context, ev Event) ([]listcore.InboundMessage, error)`: for `email.received`, fetches `GET {base}/emails/receiving/{email_id}`, then `.../attachments` and each `download_url`; returns one message per `received_for` address (shared attachment data), `Recipient` set to that address.
  - `func (d *Decoder) DecodeInbound(r *http.Request) (listcore.InboundMessage, error)` satisfies `listcore.InboundDecoder`: reads the body (cap 1 MiB), verifies, requires `email.received`, returns the first message.
  - `var ErrTooLarge`: an attachment over 25 MB.
- Mapping: `AuthVerified = authentication.dmarc == "pass"`; `Headers` from the response `headers` object (array values become repeated headers, names canonicalised with `textproto.CanonicalMIMEHeaderKey`) minus `Authentication-Results`, `Received-SPF` and `ARC-Authentication-Results`; `MessageID`, `Subject`, `Text`, `HTML` from the response; `From` parsed from `headers.from` falling back to `from`; `InReplyTo` and `References` from the headers; `EnvelopeFrom` from `Return-Path` with brackets removed; `ContentType` from `Content-Type`; attachments with a `content_id` go to `Inline` (brackets removed), others to `Attachments`.
- Download rule: https and host suffix `.resend.app`, no `Authorization` header, redirect policy that rejects any other host, body limited to 25 MB.

- [ ] **Step 1: Write failing tests** serving `testdata/resend/api/*.json` from an `httptest.Server` (attachment bytes synthesised): `TestDecodeForgedAuthResultsIsNotAligned` (`received-forged-auth-results.json`: `AuthVerified` false and no `Authentication-Results` in `Headers`); `TestDecodeAllPassIsVerified` (the Gmail and Workspace fixtures); `TestDecodeKeepsDuplicateHeadersAndLongReferences` (60 References IDs, `In-Reply-To` set); `TestDecodePlusAddress` (`Recipient` is `test+join@flashflood.xyz`); `TestDecodeAttachmentsFromDownloadURL` (5 MB body, filename and size match; the fake CDN asserts no `Authorization` header arrived); `TestDecodeRefusesForeignOrPlainHTTPDownloadURL`; `TestDecodeRefusesRedirectOffHost`; `TestDecodeTooLargeAttachment`; `TestNullAuthenticationIsNotVerified`; `TestDecodeOneMessagePerReceivedForAddress`; `TestDecodeInboundRequiresValidSignature`.
- [ ] **Step 2: Run** `go test ./provider/resend -run Decode -race`. Expected: FAIL.
- [ ] **Step 3: Implement** `FromEvent` and `DecodeInbound`; test download URLs need the `.resend.app` rule relaxed through an unexported `allowHost func(string) bool` set only by tests.
- [ ] **Step 4: Run** `go vet ./... && go test ./... -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(resend): decode inbound mail from the receiving API`.

### Task 6: Delivery event parsing

**Files:**
- Create: `provider/resend/events.go`
- Test: `provider/resend/events_test.go`

**Interfaces:**
- Consumes: `Event` (Task 4), `listcore.DeliveryEvent` (Task 2).
- Produces: `func ParseDelivery(ev Event) (listcore.DeliveryEvent, bool, error)`; the bool is false for event types we ignore (`email.opened`, `email.clicked`, `email.delivery_delayed`, contact and domain events, anything unknown). Mapping: `email.sent` to `EventSent` with `ProviderID = data.email_id`, `MessageID = data.message_id`, `Recipient = data.to[0]`; `email.delivered` to `EventDelivered`; `email.bounced` to `EventBounced` with `Permanent = data.bounce.type == "Permanent"`; `email.complained` to `EventComplained`.

- [ ] **Step 1: Write failing tests** from `testdata/resend/webhooks/`: `TestParseSent`, `TestParseDelivered`, `TestParsePermanentBounce`, `TestParseTransientBounceIsNotPermanent` (edit the fixture's `bounce.type` to `Transient`), `TestParseComplained` (build from the bounced fixture), `TestParseIgnoresUnknownTypes`, `TestParseMalformedDataIsError`.
- [ ] **Step 2: Run** `go test ./provider/resend -run Parse -race`. Expected: FAIL.
- [ ] **Step 3: Implement** `ParseDelivery`.
- [ ] **Step 4: Run** `go test ./provider/resend -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(resend): parse delivery events`.

### Task 7: HTTP handler and `cmd/parley`

**Files:**
- Create: `internal/httpd/webhook.go`, `cmd/parley/main.go`
- Test: `internal/httpd/webhook_test.go`

**Interfaces:**
- Consumes: Tasks 2 to 6.
- Produces: `func NewWebhookHandler(v *resend.Verifier, d *resend.Decoder, p *listcore.Pipeline, log *slog.Logger) http.Handler` serving `POST /webhooks/resend`.
- Status rules: body over 1 MiB gives `413`; bad signature or stale timestamp `401`; ignored event types `200`; `email.received` ingests each message, treating `listcore.ErrNotFound` (no such list) and `resend.ErrTooLarge` as handled (`200`, logged), any other error as `500` so Resend retries; delivery events call `Pipeline.HandleDelivery`, error is `500`. `HandleDelivery` returning `ErrNotFound` (an `email.sent` that beat `CompleteOutbox`) is `500` while the event is under 2 minutes old, so Resend's 5 s retry finds the row, and `200` with a log line after that (mail we did not send through the outbox must not make Resend disable the endpoint).
- `cmd/parley/main.go`: env `PARLEY_DB` (default `parley.db`), `PARLEY_ADDR` (default `127.0.0.1:8080`), `RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET`, `PARLEY_BASE_URL` (used by `Pipeline.Links`); refuses to start when a required value is missing; starts a loop calling `Pipeline.Deliver(ctx, 50)` every 5 s; shuts down on SIGINT.

- [ ] **Step 1: Write failing tests** with a real sqlite store, `provider/fake` sender and an `httptest` fake Resend API: `TestReceivedWebhookIngestsAndQueues` (signed `email.received` fixture, a member sender, one stored message and queued rows); `TestBadSignatureIs401AndFetchesNothing` (the fake API sees zero requests); `TestStaleTimestampIs401`; `TestRetryOfSameEventStoresOneMessage` (same `Svix-Id`, fresh signature, two requests); `TestSentEventRecordsMailboxID`; `TestSentEventBeforeCompleteIsRetriedThenRecorded` (first delivery `500`, after `CompleteOutbox` the retry records it); `TestStaleSentEventForUnknownMailIs200`; `TestPermanentBounceSuppresses`; `TestUnknownListIs200`; `TestStoreFailureIs500` (closed store); `TestUnknownEventTypeIs200`; `TestOversizedBodyIs413`.
- [ ] **Step 2: Run** `go test ./internal/httpd -race`. Expected: FAIL.
- [ ] **Step 3: Implement** the handler and `main`; read the body once into memory before verifying.
- [ ] **Step 4: Run** `go vet ./... && go build ./cmd/parley && go test ./... -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: webhook handler and parley binary`.

### Task 8: Live smoke test and handoff

**Files:**
- Create: `provider/resend/live_test.go` (build tag `live`)
- Modify: `docs/HANDOFF.md`

**Interfaces:**
- Consumes: Task 3 sender; env `RESEND_API_KEY`, `LIVE_FROM` (an address on the verified domain).

- [ ] **Step 1: Write the live test** `TestLiveIdempotentSendAndAttachmentShape`: send one message with an attachment and an inline image to `delivered@resend.dev` twice with the same ID; assert both results carry the same `ProviderID`, then `GET /emails/{id}` returns it and `message_id` is non-empty. This is the only check of the outbound `attachments` shape against the real API.
- [ ] **Step 2: Run** `go test -tags live ./provider/resend -run Live -v`. Expected: PASS (costs 2 sends of the daily quota); if the `attachments` shape is wrong, fix the mapping in Task 3's `sender.go` and the matching test.
- [ ] **Step 3: Update `docs/HANDOFF.md`:** provider is Resend, how to run `cmd/parley` behind a tunnel (`tailscale funnel`), the webhook URL and event list to enable (`email.received`, `email.sent`, `email.delivered`, `email.bounced`, `email.complained`), what is not covered (Outlook, Yahoo, Apple Mail; real complaint events; whether the free-tier cap pauses receiving; suppression-list behaviour).
- [ ] **Step 4: Run** `go vet ./... && go test ./... -race -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `test(resend): live smoke test; docs: M1b handoff`.
