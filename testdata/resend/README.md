# Resend fixtures (spike, 2026-11-26)

Real payloads captured from Resend while evaluating it as the first provider.
Personal addresses are rewritten to `memberN@example.org`, the sender's IP to
`203.0.113.9`, and raw download URLs are redacted. Svix signatures are kept for
shape only: the signing secret was for a webhook that has been deleted, so they
will not verify.

- `webhooks/` - one payload per event type/subject, with the `Svix-*` request
  headers beside it (`*.headers.json`). `email.received` carries metadata only.
- `api/received-*.json` - `GET /emails/receiving/{id}` responses.
  `received-forged-auth-results` and `received-refs-and-duplicate-forged-ar`
  show that the `authentication` verdict stays `gray` while a sender-supplied
  `Authentication-Results` survives in `headers` and in the raw file.
- `api/received-refs-and-duplicate-forged-ar.eml` - the raw message: a
  60-id References chain and two forged Authentication-Results headers.
- `api/received-*-all-pass.json` - real Gmail and Google Workspace senders,
  all of spf/dkim/dmarc `pass`, reduced to the verdict fields.

Findings these back (see the spec's results section): `Message-ID` cannot be
set on send; `Idempotency-Key` works on /emails and /emails/batch; a batch with
one invalid address fails whole (422); requests with no User-Agent get 403.
