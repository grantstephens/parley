# M2a live run (manual acceptance)

Everything in M2a is tested against fakes and a real SQLite. This is the one run that proves it against real mail. Do it before pointing a real group at Parley. Tick as you go; stop and note anything surprising.

**You need:** a host Resend's webhook and a browser can reach (the deployed stack, or `tailscale funnel --bg 8080` for a throwaway run, taken down afterwards), your sending domain verified in Resend, a Resend webhook for `https://<host>/webhooks/resend`, and two real mailboxes you control (one Gmail, one other provider if you can).

## Set up
- [ ] `PARLEY_LINK_KEY` generated (`openssl rand -base64 32`) and kept somewhere safe.
- [ ] Server started with `PARLEY_BASE_URL` set to the public address. If behind Cloudflare: `PARLEY_TRUST_PROXY_HEADER=CF-Connecting-IP`; the start-up log shows **no** proxy warning.
- [ ] `parley list create club "Test Club" club@<your domain>` then `parley list set club --notice-file notice.txt --join open`.
- [ ] A throwaway HTML page with the README's form pointed at the live host.

## Join
- [ ] Submit the form with mailbox A. Redirected to "check your email", styled, readable on a phone.
- [ ] Confirmation mail arrives (not in spam), From shows "Test Club", the link is `https://<host>/c/...`.
- [ ] Open the link: the page shows the notice and a Confirm button. Reload it a few times: nothing changes, `parley member list club` shows nobody yet.
- [ ] Press Confirm: "You're subscribed". `parley member list club` shows mailbox A as `active`.
- [ ] Press Back and Confirm again: "already subscribed", still one member.
- [ ] Submit the form again with mailbox A: same "check your email" page (no hint it already exists), and no second confirmation mail arrives.
- [ ] Submit the form with a made-up address you control nothing of: same page.

## Receive and leave
- [ ] Add mailbox B as a member (`parley member add club b@... --name B`), then send a post to the list address from B. Mailbox A receives it with a footer carrying Manage and Unsubscribe links.
- [ ] Gmail shows its own "Unsubscribe" link at the top of the message. Click it: Gmail's one-click unsubscribes A with no page. `parley member list club` shows A as `unsubscribed`.
- [ ] Post again from B: A receives nothing.
- [ ] Rejoin A through the form and confirm: A is active again and receives the next post.
- [ ] Open the footer Manage link from an older message: change the name and tick "show my address"; both save. Open Unsubscribe instead: the page asks, then confirms.

## Edge checks
- [ ] A confirm link older than 48 hours (or edit one character): the generic "This link isn't valid" page, status 404.
- [ ] Set the list to `approval`; join with mailbox A (after removing it): "waiting for approval", no mail until `parley member approve club a@...`, then the "You're in" mail arrives.
- [ ] `--join invite` list: the form shows "isn't taking sign-ups" and sends nothing.
- [ ] In Cloudflare, check the Bot Fight / managed-challenge rules do not block `POST /u/*` or `POST /webhooks/resend` (Resend's dashboard shows the webhook deliveries succeeding).
- [ ] Check the Resend dashboard: confirmation mails count toward the 100-a-day free cap.

## Afterwards
Remove the throwaway form page and, if you used a tunnel, `tailscale funnel reset` and delete the temporary webhook. Record results in `docs/HANDOFF.md`.
