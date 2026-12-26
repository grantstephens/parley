# Changelog

All notable changes to Parley are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Parley is not yet at 1.0, so versions are 0.x and anything can still change.

## [Unreleased]

## [0.9.0] - 2026-12-26

### Added

- **Unblock a sender.** Held posts now lists the addresses blocked with "Reject and block sender", each with an Unblock button. Until now a block could not be undone.
- **Older messages in the archive.** The archive showed only the latest 300 messages; anything older could be found by search or a direct link alone. It now has pages.

### Fixed

- A digest member could miss a post for good: approving an older held post after the digest hour moved them past newer posts still waiting for the next digest.
- A digest member who left and joined again was sent everything posted while they were away.
- Imported digest members could miss posts if the list had held or rejected posts.

## [0.8.0] - 2026-12-24

### Added

- **Try another bot check beside Turnstile.** Set `PARLEY_SHADOW_URL`, `PARLEY_SHADOW_SITEKEY` and `PARLEY_SHADOW_SECRET` (or `_FILE`) to send each sign-up's token to a Turnstile-compatible service in shadow and tell it which sign-ups were confirmed. It never changes what a visitor sees, and if it is slow or down sign-ups carry on. The admin's copy-paste form adds its widget.
- `PARLEY_TURNSTILE_VERIFY_URL` and `PARLEY_TURNSTILE_SCRIPT_URL` point the Turnstile check at a compatible service instead of Cloudflare.

## [0.7.0] - 2026-12-15

### Added

- **An optional Cloudflare Turnstile check on the sign-up form.** Set `PARLEY_TURNSTILE_SECRET` (and `PARLEY_TURNSTILE_SITEKEY` so the admin's copy-paste form includes the widget) and Parley refuses any sign-up that lacks a token Cloudflare accepts. Unlike the limits below, this stops a bot rather than capping it, and it works however the bot reaches the form, because the check is on the address the form posts to. Off by default; the form works as before without it. A request that fills the hidden field is still answered with "check your email" without asking Cloudflare, and if Cloudflare cannot be reached sign-ups are refused, not let through.

### Security

- **The public sign-up form is harder to use as a mail cannon.** A bot can fill the form with other people's addresses, so strangers get a confirmation email from your domain (nothing joins the list, but it costs sending quota and reputation). Each address now gets one confirmation an hour and three a day (it was three an hour), the whole instance sends at most 40 an hour, and each list at most 50 a day (it was 100, which on Resend's free plan was the entire day's sending). The first time a cap is hit, the list's owners are emailed, then at most once every six hours, so you hear about it before a stranger does. The operations guide has a new "Sign-up form abuse" section.

## [0.6.2] - 2026-12-14

### Fixed

- **Auto-replies without an automation header no longer post to the group.** Some responders (older Outlook and Exchange setups, ticketing systems, cheap vacation tools) mark nothing, so Parley could not tell them from a person. A post whose subject starts with "Automatic reply:", "Out of Office:", "Undeliverable:" and similar is now held for a moderator ("looks like an automatic reply") instead of posting; releasing it posts it. It is held, not dropped, because a subject is only a guess. Mail that carries `Precedence: auto_reply` is now dropped with the other automatic mail.

## [0.6.1] - 2026-12-14

### Security

- Built with Go 1.27.5, which fixes six vulnerabilities in Go's standard library (in `net/http`, `mime/multipart` and `encoding/json`) that Parley's own code paths reach. Upgrade to this release.

### Fixed

- **The Email setup check no longer calls a correct Resend domain wrong.** Resend's newer domains run on its own mail servers rather than Amazon SES: incoming mail goes to `*.forge.rmta.net`, and the `send` name is a CNAME there, so its SPF is a list of addresses with no `include:amazonses.com`. Parley only knew the SES setup, so these showed an MX warning and a failed SPF check. Both kinds of domain now pass, and the fix text says which record to publish for each.
- The delivery figures on the Email setup page use the app's clock, like the rest of the app, instead of reading the system clock separately.

## [0.6.0] - 2026-12-05

### Added

- **Passkeys.** Anyone can add a passkey from My account and sign in with their fingerprint, face or device PIN, with no email to wait for. The emailed link is always still there: passkeys are an extra way in, never a replacement, and a lost device never locks anyone out. The passkey must be unlocked on the device (user verification is required), a copied key is refused if its counter goes backwards, and a person who has left every list cannot sign in with one. Adding a passkey emails the account's owner. Passkeys need Parley to be on an https address (or localhost) and belong to that host, so moving the site to a new address means adding them again. They are listed (name and dates, never the key) in a person's data download and deleted when they are erased.
- The one script Parley serves, `passkeys.js`, runs only on the sign-in page and My account, whose policy alone allows it. The rest of the site stays script-free. Database upgrade 5 adds the `passkeys` table.

- **Two-step sign-in, optional.** From My account → Two-step sign-in, anyone can add an **authenticator app** (scan a QR code or type a key; any TOTP app works), a **hardware security key**, or both. Once one is on, the emailed link is only the first step: signing in then also asks for the app's code, a recovery code, or a touch of the key. Setting up the first one gives ten **recovery codes**, shown once and stored only as hashes, so a lost phone is an inconvenience and not a lockout. A code can't be used twice, five wrong tries drop the sign-in, and turning anything on or off emails the account's owner. A passkey sign-in skips the second step, because it is already a device plus its unlock. An owner can **reset** someone's two-step from the Members menu (they are emailed) for when both the phone and the codes are lost. Security keys need an https address, like passkeys; the authenticator app needs nothing extra. Database upgrade 6 adds the tables. Their data download says what they have switched on, never the secrets.

### Changed

- "Send pending digests now" is in Settings, in the Delivery panel beside the digest hour, instead of in its own panel at the bottom of the page, and says what it does.

## [0.5.0] - 2026-12-05

### Added

- **Database upgrades.** Parley now upgrades an older database itself on start, in numbered steps that each succeed or change nothing, and keeps a copy of the database as it was (`parley.db.before-upgrade-from-vN.bak`) first. A database made by a newer Parley is refused.
- **Backups.** The image makes a checked copy of the database every day in `/data/backups` and keeps the newest 14 (`PARLEY_BACKUP_DIR`, `PARLEY_BACKUP_KEEP`). `parley backup [file]` makes one on demand while the server runs, checks it, and never overwrites.
- **Delivery check.** Email setup shows how list email is getting out: what is waiting, when the last post went, and which posts could not be delivered with what Resend said and the usual cause. Owners can send a failed post again.
- **Alerts.** Owners are emailed when copies of posts fail for good (at most every six hours). Owners and moderators are emailed when people are waiting for approval to join (at most hourly).
- **Delivery mode, set by an organiser.** The Members ⋯ menu has **Gets email** for each person, and **Add a member** has the same choice, so someone you add can get every message from the start instead of the list's default (the daily digest).
- `docs/OPERATIONS.md` (upgrading, backup and restore, logs, rotating keys), `docs/LIVE-RUN.md` (the v1 acceptance checklist), `SECURITY.md`, `CONTRIBUTING.md` and this changelog. The website generator is now in the repository (`website/generator/`).

### Fixed

- Archive search no longer matches the sender's real name for a post shown under an alias: the search index covers only the subject and body. Existing databases are re-indexed on upgrade.

## [0.4.0] - 2026-12-05

### Added

- A redesigned web app with a new design system: cards, avatars with initials, previews in the archive list, empty states, and a layout that works from phones up.
- Dark mode that follows the visitor's device. Visitors can choose Auto, Light or Dark from the footer or My account, and the owner can fix the scheme for everyone.
- Brand-colour theming: pick one of eight presets or any colour, plus background tone, corner style, typeface, top-bar style and scheme. The rest of the palette, including the dark one, is derived from the colour, with readable contrast whatever you choose.
- A two-level menu (main bar plus a row of admin tabs) and an actions menu for each person on the Members page.
- An example CSV on the import page, explaining each column, which you can download.
- "Resend confirmation" for one person at a time on the Members page.

### Changed

- Setup is merged into Settings: one page, one Save. `/admin/{slug}/setup` redirects there.
- "Resend confirmation" replaces the bulk "send the confirmation emails again". It is limited to once an hour per person. Importing a file still asks everyone in it to confirm.
- The Appearance buttons on My account apply straight away.

## [0.3.5] - 2026-12-04

### Security

- Replies no longer leak members' personal manage and unsubscribe links. Mail clients quote the footer, which put those links in front of the whole list and the archive. Parley links are now removed from posts when they arrive and whenever a post is shown, re-sent or put in a digest, including posts already stored. The manage and unsubscribe pages show a masked address.
- Go 1.27.4, replacing 1.27.1, which `govulncheck` found had 13 standard-library vulnerabilities, including HTTP/1 server crashes. `govulncheck` now runs in CI.
- A removed owner or moderator could rejoin through the public sign-up form and get their role back. Rejoining now gives a plain membership.
- The analytics script is no longer loaded on signed-in or private pages.
- Posts whose headers are malformed, or whose From differs from the one Resend authenticated, are held. Moderators can no longer block an unverified sender's address.
- `POST /signin` checks the request origin; the database file is mode 0600 with `secure_delete`; the server has an idle timeout and a header size cap; a non-https `PARLEY_BASE_URL` logs a warning; signed Resend download URLs stay out of the logs.

### Fixed

- A post made of a long run of `>` characters could crash the HTML renderer. Quote nesting is now capped.

Known and not fixed in this release: archive search matches the original sender name, so searching a real name can find posts shown under an alias; a forged From can fill the held queue; with several lists, any list's owner can set the instance-wide analytics script.

## [0.3.4] - 2026-12-04

### Fixed

- The menu tabs no longer disappear. Admin, archive and account pages share one menu: staff see Members and Held posts, owners also see Import, Settings, Setup and Email setup, and everyone sees Archive and My account.

## [0.3.3] - 2026-12-04

### Changed

- System emails (sign-up confirmation, sign-in link, address confirmation, re-confirmation, held-post notices) now have an HTML part with the long signed address behind a label, and a small "Powered by parley" footer. The text part is unchanged.
- Requests to Resend send `parley/<version>` as the User-Agent.

## [0.3.2] - 2026-12-04

### Added

- Settings say whether the sign-up form takes public sign-ups and, if not, why: invite only, or no privacy notice.

### Changed

- A settings save that is refused now starts with "Not saved."

## [0.3.1] - 2026-12-04

### Added

- Email setup warns when Resend open or click tracking is on for your domain.

### Changed

- List posts and digests go out as text plus HTML, with a footer reading "Manage your subscription · Unsubscribe · Powered by parley" and the long signed addresses hidden in the links. Plain-text posts get HTML made from the text. The text part keeps the full addresses.
- "Powered by parley" replaces "sent with parley" in every email.
- Live quote trimming trims and then rebuilds the HTML from the trimmed text, instead of forcing plain text.

## [0.3.0] - 2026-12-04

### Added

- A fresh container works out of the box: on first start with no list, Parley creates one and makes `PARLEY_OWNER_EMAIL` its owner.
- The list address is a setting, edited under Settings.
- Setup docs say where each Resend value comes from. The Email setup page warns about a Sending-access API key, which cannot read received mail.

### Changed

- A list's slug defaults to its name, and its name to "Parley". `parley setup` and `parley list create` take the slug as optional.
- The subject prefix is its own setting, separate from the list's name.
- `parley setup` refuses when the installation already has a list.

## [0.2.0] - 2026-12-04

### Added

- Email setup checks the Resend connection, not just DNS: that the public address is https, the API key is accepted, the domain is verified and receiving, the webhook has been called, the link key is set and the visitor-address header is configured.
- `cmd/demoseed`, which builds a demonstration database.
- A pricing page and a refreshed guide on the website.

### Changed

- One list per installation in the web app. The list picker is gone and "Your lists" is now "My account". The data model and command line still hold several lists.
- Removing or erasing a member is confirmed on its own page instead of with a tick box.
- The Members page hides email addresses until someone needs attention, has no name, or you choose "Show all addresses".

### Fixed

- Names no longer fall back to the email address: a member with no name appears as "A member". Names that present as a role (Moderator, Admin, Owner, Organiser and similar) are refused.

## [0.1.0] - 2026-12-04

First tagged release, a pre-release: everything planned for version 1 was built and tested against simulated mail, but had not yet carried a real group's mail through real inboxes.

### Added

- Public sign-up with email confirmation, unsubscribe and a manage page, using signed links.
- Posting through Resend: inbound mail is checked, posted to the list and delivered to members, with held posts for moderators.
- Daily and weekly digests, and quote trimming.
- Magic-link sign-in, sessions, access levels, alternative addresses, a searchable archive and admin pages.
- CSV import and export, re-confirmation, erasure, data export and a DNS checklist.
- Container image for linux/amd64 and linux/arm64, a compose example, and a GitHub Actions release workflow.
- The website for Cloudflare Pages.

The database schema is version 1; there are no migrations yet.

[Unreleased]: https://github.com/grantstephens/parley/compare/v0.9.0...HEAD
[0.9.0]: https://github.com/grantstephens/parley/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/grantstephens/parley/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/grantstephens/parley/compare/v0.6.2...v0.7.0
[0.6.2]: https://github.com/grantstephens/parley/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/grantstephens/parley/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/grantstephens/parley/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/grantstephens/parley/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/grantstephens/parley/compare/v0.3.5...v0.4.0
[0.3.5]: https://github.com/grantstephens/parley/compare/v0.3.4...v0.3.5
[0.3.4]: https://github.com/grantstephens/parley/compare/v0.3.3...v0.3.4
[0.3.3]: https://github.com/grantstephens/parley/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/grantstephens/parley/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/grantstephens/parley/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/grantstephens/parley/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/grantstephens/parley/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/grantstephens/parley/releases/tag/v0.1.0
