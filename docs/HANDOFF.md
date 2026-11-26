# Parley: handoff notes

Read this first if you are a Claude session (or a person) picking the project up on another machine. Everything decided is in the spec and plan; this file holds the context that lived only in the conversation.

## State at handoff (26 Nov 2026)

- **Nothing is built yet** except the throwaway spike sender (`spike/send/main.go`). `go.mod` exists (module `github.com/grantstephens/parley`, Go 1.27.1 or newer needed). There is no `go.sum` yet.
- **No commits exist.** `.git` is deliberately not synced between machines (Syncthing excludes it). Run `git init` on the new machine and make a baseline commit of the spec, plan, fixtures, docs and spike before starting. Do not assume any history. `.gitignore` already covers `.env` and `spike/captures/`.
- **Spec:** `Discussion list app — spec (draft).md` (filename kept as is; the plan refers to it by this name). All eight open decisions are settled, and the "Review decisions" section records fixes from an independent Opus review plus four owner calls.
- **Plan to execute:** `docs/superpowers/plans/2026-11-26-m1-core-pipeline.md` (ten tasks, M1 only). Start with the writing-plans handoff choice: Native (`superpowers:executing-plans`, recommended) or subagent-driven. The owner had not chosen one when this was written; ask.
- **Fixtures:** `testdata/mailgun/` are sanitised (example domains, test signing key `test-signing-key`). They were generated from real spike captures by a throwaway script that is not in the repo; edit the `.form` files by hand if needed and recompute signatures (`HMAC-SHA256(key, timestamp+token)`, timestamp `1795671528`).
- **Future ideas** (not v1): `docs/future-ideas.md`, currently the shared inbox.
- Product name is **Parley**. Scope: discussion list first; minutes, agendas and meetings come later.

## Mailgun and the spike (not reproducible from files)

- Mailgun account is on the **EU region**: API base `https://api.eu.mailgun.net`, MX `mxa.eu.mailgun.org` and `mxb.eu.mailgun.org`, Authentication-Results server name `mxa.eu.mailgun.org`.
- Sending domain used in the spike: `flashflood.xyz` (DNS on Cloudflare). A catch-all Mailgun route (`.*@flashflood.xyz`) forwards to a webhook.site capture URL that only the owner has. The domain also has Cloudflare Email Routing MX records at lower priority; Mailgun's win.
- **Secrets are not on disk.** The owner pasted a Mailgun API key and an HTTP webhook signing key into the old chat. They should be **rotated** in Mailgun. New keys go in a gitignored `.env` or shell environment: `MAILGUN_API_KEY`, `MAILGUN_DOMAIN`, `MAILGUN_BASE`, and the signing key for any live webhook work. Never commit them.
- `spike/send` usage: `MAILGUN_API_KEY=… MAILGUN_DOMAIN=… MAILGUN_BASE=https://api.eu.mailgun.net go run ./spike/send -provider mailgun -from … -to … -h "Name: value"`. The events API needs a **GET** (`curl -G`), a POST returns nothing.
- Spike findings are in the spec's results table. Headline: Mailgun reports SPF/DKIM verdicts, signs webhooks, passes our headers through, reports bounces. **Outbound to Gmail landed in spam** from the new `.xyz` domain (auth all passing, "similar to messages identified as spam"); likely domain age and TLD reputation, not a provider fault. Real deployments need an aged domain on a respectable TLD.
- Never verified: Yahoo and plain Gmail inbound (assumed), Outlook/Apple Mail outbound and threading, complaint events, free-tier limits, fan-out limits, Mailgun's retry timing, and whether Mailgun strips forged `Authentication-Results` headers. These belong to M1b.

## Review findings deliberately deferred (so they are not lost)

From the Opus review; each is outside M1:
- Link and token signing for unsubscribe and manage pages, and what those pages may reveal (M2). The pipeline takes a `Links` function for now.
- Alternate (confirmed) addresses per member (M2).
- Several recipients or CC on one inbound message, and splitting `recipient` per list (HTTP handler, M1b).
- Inline images in digests when the archive is members-only (decide in M3).
- Fetching Mailgun's `storage.url` needs a host allowlist before the API key is attached (M1b).
- Archive retention policy (none defined; held messages auto-delete after 30 days).
- Delete spike captures if any are ever saved under `spike/captures/` (it is empty now and Syncthing-synced).
- Private replies to a poster are not designed (From and Reply-To are both the list).

## Working preferences

The owner's global instructions ask for short, punchy replies, swearing and sass, and no narrating diffs. The project `AGENTS.md` at `~/sync/Code` says: Syncthing may deliver edits from another machine, so ask before reverting uncommitted diffs you did not make, and flag `*.sync-conflict-*` files instead of deleting them.
