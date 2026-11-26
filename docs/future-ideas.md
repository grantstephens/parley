# Parley — future ideas

Not in v1. Parked here so they are not lost and do not creep into scope.
Each idea notes what it would build on and what it would change.

## Shared inbox (an email client tied to the list)

**Idea.** An org-level mailbox such as `hello@example.org` that acts as a filter in front of the lists. Mail sent to it lands in a shared inbox in the web UI, visible to the admins. Someone reads each message and decides what to do with it: forward it to a list, reply to the sender, archive it, or discard it. Over time it becomes a small email client where mail can also be composed and sent from the org address, with everything tied to the lists and shared by the admins.

**Why.** Councils and other small groups have a public contact address that several people watch. Today that is a shared Gmail login or a forwarding rule, and nobody can tell whether a message has been dealt with. The inbox gives that address an owner, a status and a route onto the lists, without handing out a shared password.

**What it builds on.**
- The inbound pipeline: Mailgun route, signature check, authentication-results parsing, sanitiser, archive storage. The inbox is a second destination for inbound mail, alongside the lists.
- The held-for-moderation queue. A held post and an inbox message are close cousins: a stored message waiting for a human decision. The queue's data model should not assume the destination is always a list.
- Outbound rewrite and the header allowlist, for sending from the org address.

**What it would add.**
- Inbox routes: an address (or addresses) that deliver to the inbox, not to a list.
- Message status: new, assigned, replied, forwarded, archived. Who handled it, and when.
- Actions: forward to a list as a post (re-sent as the sender via-list or as the org), reply to the sender, assign to an admin, add an internal note not visible to the sender.
- Compose and reply from the org address, threaded, with the sender's original quoted.
- Spam handling that suits a public address: much more hostile than a members-only list, so it needs its own filtering and rate limits.

**Questions to settle before building.**
- Is a forwarded message re-sent in the original sender's name, the org's name, or "X via List" as for normal posts? The privacy-first default points to the last.
- Retention. A public inbox collects personal data from people who never joined anything, so it needs an auto-delete period like held messages (30 days is the current default for those).
- Who counts as "the admins" for access: owners only, or moderators as well?
- Does a replied-to conversation stay a thread with the sender, and how does that relate to list threading?
- Scope creep. This should stay a triage tool for a shared contact address, not a general-purpose mail client.

**Rough size.** A project in its own right, probably after the list, archive and digests are solid (after M6).
