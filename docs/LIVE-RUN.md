# Live run: the v1 acceptance checklist

Everything is tested against fakes and a real SQLite. This is the run that proves it against real mail, and the thing standing between "feature-complete" and calling it 1.0. Do it on the real deployment with a throwaway list before moving a real group over. Tick as you go; stop and write down anything surprising in `docs/HANDOFF.md`.

**You need:** the deployed stack (`docs/OPERATIONS.md` and the self-hosting guide), your sending domain verified in Resend, the Resend webhook pointed at `https://<host>/webhooks/resend` with all five events, and **three real mailboxes you control**: A and B at different providers (one Gmail), and C as a spare. Keep the Resend dashboard open: its Emails and Webhooks pages are the second witness for every step.

Use a list that is not your real one: `parley list create test "Test list" test@<your domain>`, then `parley list set test --notice-file notice.txt --join open`. (On first start the server already made a list from `PARLEY_BASE_URL`; use that if it is empty.)

## 1. Set up
- [ ] `PARLEY_LINK_KEY` is set and stored somewhere other than the server.
- [ ] Behind Cloudflare or another proxy: `PARLEY_TRUST_PROXY_HEADER` is set and the start-up log shows **no** proxy warning.
- [ ] `https://<host>/healthz` answers. `docker exec parley /parley version` shows the version you meant to run.
- [ ] Sign in as the owner (`/signin`): the email arrives, is not in spam, From shows the list name, and the link opens in the same browser. **Email setup** shows every connection check OK and every DNS record OK or explained.
- [ ] **List email delivery** on the Email setup page reads: nothing waiting, nothing given up on.

## 2. Join
- [ ] Put the sign-up form (from the README) on a throwaway page. Submit it with mailbox A: the "check your email" page is styled and readable on a phone.
- [ ] The confirmation mail arrives; the link is `https://<host>/c/...`. Opening it shows the notice and a Confirm button; reloading it changes nothing.
- [ ] Press Confirm: "You're subscribed". Press Back and Confirm again: "already subscribed", still one member.
- [ ] Submit the form again with A: the same "check your email" page and no second mail. Submit a made-up address: the same page.
- [ ] Set the list to `approval` and join with C: C sees "waiting for approval". **Every owner and moderator gets an email within a minute or two** saying someone is waiting, with a link to Members. Approve C from Members: C gets the "You're in" mail. Set the list back to `open`.
- [ ] A `--join invite` list shows "isn't taking sign-ups" and sends nothing. Set it back.

## 3. Post, reply, thread
- [ ] Add B as a member with **Gets email: Every message** (Members, Add a member). Send a post from B to the list address. A receives it within a minute, with the subject tag and a footer with Manage and Unsubscribe links. Check the sender reads sensibly in A's mail client.
- [ ] Reply from A to that message with the reply button in A's mail client. B and C get it; in Gmail the two messages sit in one conversation, in the other provider's client too if you can check.
- [ ] A post with an attachment and a post with an inline image reach A intact. Open the archive page for the thread: the attachment downloads, quoted text is folded.
- [ ] In Settings set **Posts from people who aren't members** to hold them, then send one from an address that is **not** a member: it is held, and the owners and moderators are emailed (at most hourly). Release it from Held posts and it goes out; send another and delete it. With that left on reject (the default) the post is rejected, not held.
- [ ] Send a post as B whose From has been forged (a mail tool that lets you set a different From): it must be held, not delivered.

## 4. Digests and delivery modes
- [ ] On Members, set C to **One daily digest** and A to **One weekly digest** using the ⋯ menu. Post twice. At the list's digest hour C gets one email with both posts; A gets nothing until the weekly day. Change C back to **Every message** and any posts waiting for the digest arrive at once.
- [ ] Add a member **without** choosing a mode: they get the list's default, and the confirmation line says which.

## 5. Leaving, and the footer links
- [ ] Gmail shows its own "Unsubscribe" link above the message. Click it: A is unsubscribed with no page, and the next post does not reach A.
- [ ] Rejoin A through the form and confirm: A is active and receives the next post.
- [ ] Open the Manage link from an older message: change the name and tick "show my address"; both save. Open Unsubscribe instead: the page asks, then confirms.
- [ ] A confirm link with one character changed gives the generic "This link isn't valid" page (404).
- [ ] Reply to a post and quote the footer: the link to Manage is **not** present in what everyone else receives or in the archive.

## 6. Import, privacy and erasure
- [ ] Download the example CSV on the Import page, change the addresses to C and a made-up one, import it: both show "not yet confirmed". C gets a confirmation mail and, once confirmed, becomes active. Resend confirmation to the made-up address works once, and a second try inside the hour is refused.
- [ ] Download a member's data (⋯, Data). Erase a throwaway member: their name and address are gone from the archive, their posts show as "Former member".

## 7. Failure and recovery
- [ ] **Delivery failure is visible.** Temporarily set a wrong `RESEND_API_KEY` and recreate the container, post to the list, and wait. The post sits under "Waiting to send", then Check, and the logs show `send failed`. Restore the key: the post goes out without anyone doing anything. (If the copies run out of attempts, the owners are emailed, the post is listed under "Posts that could not be delivered", and Try again sends it.)
- [ ] **Backup works.** `docker exec parley /parley backup` prints a path and "passed its integrity check". Check `/data/backups` has the daily file after a day.
- [ ] **Restore works.** On a spare machine or scratch volume, stop Parley, put a backup in place as `parley.db`, start it: the members and the archive are all there and you can sign in. (Follow `docs/OPERATIONS.md`, "Restore".)
- [ ] **Upgrade works.** Pull the next image, recreate the container: the log says the database was upgraded (or nothing, if there was no change), a `.before-upgrade-from-v…bak` copy is beside it when it was, and Members and the archive are unchanged.
- [ ] Cloudflare's bot rules do not block `POST /u/*` or `POST /webhooks/resend` (Resend's Webhooks page shows deliveries succeeding).
- [ ] The Resend usage page shows how many emails the test cost. Work out how many a real month would need against your plan before inviting the group.

## 8. Afterwards
Remove the throwaway page and the test list, and record the results (and the dates) in `docs/HANDOFF.md`. If anything failed, open an issue for it before inviting the group.
