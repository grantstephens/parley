# Security policy

## Reporting a vulnerability

Please report it privately: use [GitHub's private vulnerability reporting](https://github.com/grantstephens/parley/security/advisories/new), or email **hello@hub13.xyz**. Do not open a public issue or pull request for a vulnerability.

Include, as far as you can:

- what you found and what it lets someone do;
- the version or image tag (`ghcr.io/grantstephens/parley:X.Y.Z`);
- steps to reproduce, or a proof of concept;
- whether you want to be credited.

Parley is a one-person project. I will aim to acknowledge a report within a week and to tell you plainly what I plan to do, but timing after that is best effort. I would rather fix a problem properly than quickly, and I will say so if it is going to take a while.

## Supported versions

There is no 1.0 yet. Only the latest release gets fixes. Upgrading is a matter of pulling the new image; the [changelog](CHANGELOG.md) says when anything more is needed.

## Scope

In scope: the Parley binary, its Docker image, and the install guide (the advice in it should not leave you exposed).

Out of scope: Resend itself, and your own server, DNS, reverse proxy or Cloudflare configuration. Report those to their owners.

## Security design

This is a summary you can check against the code, not a guarantee.

- **Signed, single-purpose links.** Sign-in, confirmation, manage, unsubscribe and similar links are signed tokens with a purpose, and a token for one purpose is refused for another. Lifetimes (`listcore/links.go`, `listcore/auth.go`, `listcore/admin.go`):
  - sign-in link: 15 minutes, single use, and tied to the browser that asked for it;
  - sign-up confirmation: 48 hours;
  - confirming an alternative address: 48 hours;
  - re-confirmation after an import: 14 days;
  - manage link: 90 days;
  - unsubscribe link: never expires, so the link in an old email still works.

  Links are bearer credentials. Parley scrubs its own links out of posts when they arrive and whenever a post is shown, re-sent or put in a digest, and the manage and unsubscribe pages show a masked address.
- **Sessions** last 14 days. Only a hash of the session id is stored.
- **Passkeys** are an extra way to sign in, never a replacement: the emailed link always works. A passkey needs the device's own unlock (user verification is required), is checked by [go-webauthn](https://github.com/go-webauthn/webauthn), and its challenge is used once within five minutes. A passkey sign-in also needs the person to still be on a list, is refused if the device's counter goes backwards, and never starts a session by itself for someone who was removed. Adding a passkey needs a signed-in session and emails the account's owner, so a stolen session cannot quietly add one. Passkeys belong to the host in `PARLEY_BASE_URL`.
- **Two-step sign-in** is optional and per person: an authenticator app (RFC 6238; each time step is accepted once and codes are checked in constant time), hardware security keys (WebAuthn, used only as a second step and never able to sign anyone in alone), and ten single-use recovery codes of 80 random bits, kept only as SHA-256 hashes. After an emailed link the sign-in waits in memory, tied to a cookie, for ten minutes and five tries; a member is also limited to ten tries an hour. Changes to a person's second steps email them. An owner can reset someone else's, which also emails them. Authenticator secrets are stored in the database as they are (a code has to be checked against them), so treat backups as sensitive; a leak of them reduces two-step sign-in to the emailed link alone, as if it were off. A passkey sign-in is not asked for a second step.
- **Signed-in POSTs** must carry the session's CSRF token and pass a same-origin check. `POST /signin` also checks the origin.
- **Content-Security-Policy** is strict: `default-src 'none'`, styles only from Parley itself, no inline script or style, `form-action 'self'`, `frame-ancestors 'none'`. No page runs a script, except the sign-in page, the second sign-in step, My account and its two-step page, whose policy adds `script-src 'self'` and `connect-src 'self'` for the passkey script; an analytics host the owner configures is allowed on public pages only. The referrer policy is `no-referrer`.
- **Members' addresses** are hidden by default on the Members page.
- **Inbound mail** is accepted as coming from a member only when Resend reports a DMARC verdict of pass. Otherwise the post is held for a moderator.
- **HTML is sanitised**, and remote images are blocked by default.
- **`govulncheck`** runs in CI on every change.
- **The Docker image** is distroless and runs as a non-root user. The database file is mode 0600.

In 0.3.5, four reviewers read the code looking for ways private information could leak, and the fixes shipped in that release. The issues left open at the time are listed in its [release notes](https://github.com/grantstephens/parley/releases/tag/v0.3.5); the search one has since been fixed (see the [changelog](CHANGELOG.md)).
