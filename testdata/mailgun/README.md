# Mailgun inbound fixtures

Sanitised from real spike captures (26 Nov 2026): example domains, no real addresses.
Each `.form` file is an application/x-www-form-urlencoded Mailgun inbound post.
Signing key for every fixture: `test-signing-key`. Timestamp: `1795671528` (tests must set the clock to it).
`message-headers` is a JSON list of [name, value] pairs, as Mailgun sends it.

| File | Shows |
| --- | --- |
| inbound-aligned | DKIM and SPF pass, aligned with From |
| inbound-forged | spf=fail, no dkim line, dmarc=fail |
| inbound-sendas-unaligned | spf=pass for another domain, dmarc=none, no DKIM |
| inbound-outlook-inline-image | uppercase DKIM domain, two spf results, duplicate header, cid image (`logo.png` is attachment-1) |
| inbound-reply | In-Reply-To/References pointing at `<our-1@lists.example.org>` |
