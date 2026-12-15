# Operating Parley

For whoever runs the server. It assumes the Docker setup in `deploy/compose.example.yml` and the container name `parley`; change the names to match yours. For first-time setup see the [self-hosting guide](https://parley.hub13.xyz/self-hosting/).

Parley is one process and one SQLite file. That is the whole of its state, which makes operating it mostly a matter of protecting that file.

## What lives where

| Thing | Where | Back it up? |
| --- | --- | --- |
| Members, posts, archive, settings, theme | `/data/parley.db` (plus `-wal` and `-shm` beside it while running) | Yes: this is everything |
| Daily backups | `/data/backups/parley-YYYYMMDD-HHMMSS.db` | Copy them off the machine |
| Upgrade safety copies | `/data/parley.db.before-upgrade-from-vN.bak` | Keep until you are happy, then delete by hand |
| `PARLEY_LINK_KEY` and the Resend secrets | Your environment, Docker secrets or password manager | **Yes, separately.** They are not in the database |

Lose the link key and every unsubscribe, manage and confirm link already sitting in members' inboxes stops working. Lose the Resend API key and you make a new one. Lose the database and you have lost the list.

## Health and logs

- `GET /healthz` returns 200 when the server is up. The image's health check calls it, so `docker ps` shows `healthy`.
- Logs go to stderr: `docker logs parley` (add `--since 1h`, or `-f` to follow).

What the lines mean:

| Line | Meaning |
| --- | --- |
| `listening addr=… version=…` | Started. Check the version is the one you meant to run |
| `upgrading the database; a copy of it as it was is kept` | A migration ran. The copy is named in the line |
| `delivered sent=N` | N copies of posts went to Resend |
| `digests sent n=N` | N digest emails went out |
| `moderator notices sent`, `approval alerts sent`, `delivery alerts sent` | An organiser or owner was emailed |
| `backup made file=…` | The daily backup ran |
| `inbound disposition=… reason=… queued=N` | A post arrived: `accepted`, `held`, `rejected`, `dropped` or `duplicate`, and why |
| `send failed outbox_id=… attempt=N permanent=…` | Resend refused a copy. It will be retried unless `permanent=true`. Look at `err` |
| `daily backup failed`, `deliver`, `digests`, … at ERROR | Something failed that is retried on the next tick. If it repeats, read `err` |
| `fatal err=…` | Parley is stopping. Almost always a missing or wrong setting |
| `PARLEY_BASE_URL is not https` | Cookies lose their Secure flag. Fix the address |
| `fetching inbound mail failed`, `ingest failed` | An incoming post could not be processed. Resend retries the webhook |

Logs never contain sign-in, unsubscribe or manage links, or Resend's signed download URLs.

## Is mail getting out?

Open **Email setup** in the admin (owners only). The **List email delivery** section reads the outbox:

- **Waiting to send**: copies queued or being retried. A few minutes is normal for a big list. Parley retries a failing copy for about 13 hours (30 s, 2 min, 10 min, 1 h, 4 h, 8 h) and then gives up.
- **Last post sent**: when a copy last went out.
- **Given up on (last 7 days)**: copies that ran out of tries, grouped by post, with what Resend said and the usual cause. Fix the cause, then **Try again** on that post puts its failed copies back in the queue.

When copies are given up on, every owner is emailed (at most once every six hours), so a bad API key or an exhausted quota does not wait for someone to look. Sign-in links, confirmations and digests are sent outside the outbox: their failures show only in the logs.

The usual causes, in order of likelihood: the daily sending limit (the free plan allows 100 emails a day, and every member copy counts), a revoked or restricted API key, a domain that is no longer verified.

Other things the owners and moderators are emailed about: posts held for moderation (at most hourly) and people waiting for approval to join (at most hourly).

## Backups

**The image backs itself up.** Once a day (and at start-up, if the newest is more than a day old) Parley writes a consistent copy of the database to `/data/backups` and keeps the newest 14. SQLite makes the copy while the server runs, and Parley checks it (SQLite's integrity check, and the schema version) before keeping it; a copy that fails the check is deleted and logged as `daily backup failed`.

Change it with `PARLEY_BACKUP_DIR` (set it empty to turn the daily copy off) and `PARLEY_BACKUP_KEEP` (1 to 3650).

**That copy is on the same disk as the database**, so it protects you from a bad upgrade or a deleted member, not from losing the server. Get a copy somewhere else, on a schedule. For example, from the host (Docker prefixes the volume with your compose project name; `docker volume ls` shows the real one, and the examples below assume `parley_parley-data`):

```
# the volume's path on the host
docker volume inspect parley_parley-data --format '{{ .Mountpoint }}'
# copy the backups off the machine every night (cron)
rsync -a /var/lib/docker/volumes/parley_parley-data/_data/backups/ backup-host:parley-backups/
```

**A backup now:**

```
docker exec parley /parley backup                  # into /data/backups
docker exec parley /parley backup /data/before-the-move.db
```

It refuses to overwrite an existing file and prints the path once the copy has passed its check.

**Backups hold personal data** (every member's address and every post), and they are written readable by the service account only. Treat the off-site copies like the database. A backup cannot be edited, so when you erase a member, they stay in older backups until those expire; tell people how long you keep them.

## Restore

Restoring replaces the database with a backup. Anything since the backup is lost, so take a copy of what is there first.

1. Stop Parley: `docker stop parley`. Nothing may have the database open while you swap it.
2. Move the current files aside (keep them until you are sure): in the volume, rename `parley.db`, `parley.db-wal` and `parley.db-shm`. A stale `-wal` or `-shm` next to a restored `.db` corrupts it, so they must go.
3. Put the backup in place as `parley.db`, owned by the container's user (UID 65532 in the image).
   With a named volume, from the host:

   ```
   V=$(docker volume inspect parley_parley-data --format '{{ .Mountpoint }}')
   cd "$V"
   mkdir old && mv parley.db parley.db-wal parley.db-shm old/ 2>/dev/null
   cp backups/parley-20261205-031500.db parley.db
   chown 65532:65532 parley.db && chmod 600 parley.db
   ```
4. Start Parley: `docker start parley`. If the backup was made by an older Parley it is upgraded on start, and an upgrade copy is kept as usual.
5. Check: sign in, look at Members and the archive, and send a test post.

A database made by a **newer** Parley than the one you are running is refused with a message saying so; run the newer image, or restore an older backup.

To move to a new server, make a backup, copy it to the new machine, restore as above, point DNS and the Resend webhook at the new host, and bring the same `PARLEY_LINK_KEY` (and the previous one, if you had one).

## Upgrading

1. Read `CHANGELOG.md` for anything that needs more than a restart.
2. Make a backup: `docker exec parley /parley backup`.
3. Pull the new image and recreate the container with the new tag (pin a version tag, such as `0.6.2`, rather than `latest`).
4. Watch the logs: `listening … version=…`. If the database changed you will see `upgrading the database` and the path of the copy kept beside it, named for the version it came from: `parley.db.before-upgrade-from-v3.bak`.

Each migration step runs in a transaction. If one fails, nothing from that step is kept, the container refuses to start and the log says which step. The database is left at the version it had before that step, and the copy is there.

**Going back.** An older Parley refuses a database a newer one has upgraded. To roll back, run the older image against the `.bak` copy (restore it as above). Posts made after the upgrade are not in it.

The `.bak` copies are not removed for you. Delete them by hand once the upgrade has proved itself; each is as large as the database.

## Rotating secrets

**The link key (`PARLEY_LINK_KEY`).** Do this if it leaked, not routinely, because changing it breaks links in old emails unless you keep the old key:

1. Generate a new one: `openssl rand -base64 32`.
2. Set `PARLEY_LINK_KEY_PREVIOUS` to the **old** value and `PARLEY_LINK_KEY` to the new one. Recreate the container. New links are signed with the new key; links signed with the old one still work.
3. Footers in old emails go on using the old key for as long as people keep them. Drop `PARLEY_LINK_KEY_PREVIOUS` only when you are content for those links to stop (the unsubscribe link never expires, so people with old mail can lose it).

If the key leaked and you cannot wait, drop the previous key straight away: every outstanding link stops working, including the unsubscribe links in members' inboxes.

**The Resend API key.** Create a new key in Resend, set `RESEND_API_KEY`, recreate, then delete the old key in Resend. **The webhook secret** is the `whsec_…` value on Resend's webhook page: roll it there, set `RESEND_WEBHOOK_SECRET`, recreate. Until both sides match, Resend shows the webhook deliveries failing and Email setup shows the connection check failing.

Never put these in a file that is committed. Use the environment, or Docker secrets (`RESEND_API_KEY_FILE` and so on).

## Housekeeping

- **Disk.** The database grows with the archive and its attachments. Check `df` on the volume now and then; backups multiply it by up to `PARLEY_BACKUP_KEEP` plus any `.bak` copies.
- **Held posts** are deleted after the list's "hold for" days (30 by default).
- **Sessions** expire after 14 days and are cleared automatically.
- **One instance only.** The rate limiter and the delivery loop live in the process; never run two copies against the same database.
- **Updating the base image.** Rebuild or pull the new tag; the image is distroless and has no shell, so there is nothing to patch inside it.

## When something is wrong

| You see | Look at |
| --- | --- |
| Nobody gets list mail | Email setup, the delivery section and the connection checks; then `docker logs parley` for `send failed` |
| Posts to the list address are not arriving at all | Resend's Webhooks page (are deliveries succeeding?), Email setup's webhook line, and Resend's Emails page for received mail. Cloudflare bot rules can block `POST /webhooks/resend` |
| A new member got nothing | Their delivery mode: new members default to the daily digest, which goes out once a day. Members, ⋯ menu, **Gets email** |
| "This list isn't taking sign-ups" on the form | Settings: the join policy is invite only, or the privacy notice is empty, or the slug in the form is wrong |
| Strangers say they got a "Confirm your subscription" email | A bot is filling in the sign-up form with other people's addresses. See "Sign-up form abuse" below |
| Sign-in links do not arrive | Email setup and the logs; the sign-in limit is 3 per address an hour |
| Parley will not start | The last log line (`fatal err=…`): a missing `PARLEY_LINK_KEY`, `RESEND_API_KEY`, `RESEND_WEBHOOK_SECRET` or `PARLEY_BASE_URL`, or a database from a newer version |

## Sign-up form abuse

A public sign-up form can be filled in by a bot using other people's addresses, so strangers get a confirmation email from your domain. Nobody is added to the list: only a person who presses Confirm joins. But it costs you sending quota and sender reputation.

What Parley does about it, always:

- **Caps.** One confirmation per address per hour and three a day, ten per visitor address an hour, 40 an hour across everything, and 50 a day per list. Past a cap Parley sends nothing and still says "check your email", so the bot learns nothing. The daily cap is deliberately under Resend's free 100 emails a day, which your list mail shares.
- **A hidden field** that people never fill and bots do; those requests are ignored.
- **Turnstile, if you turn it on.** Set `PARLEY_TURNSTILE_SECRET` and add the widget to the form (see "The sign-up form" in the README). Parley then refuses any request without a token Cloudflare accepts, so a script posting straight to the address gets nothing. This is the one defence that stops a bot, rather than capping it, and it is worth turning on for any public form. A log line, `sign-up: turnstile check failed`, appears when Cloudflare cannot be reached or the secret is wrong.
- **An alert.** The first time a cap is hit, every owner of the list gets an email, and then at most one every six hours. A real person signing up while a cap is hit gets no email; tell them to try later.
- **A log line**, `join: too many confirmations` or `join: confirmation budget for the day is used up`.

What to do while it is happening:

1. Settings: set joining to **Invite only**. The form then shows "isn't taking sign-ups" and sends nothing. Put it back afterwards.
2. Put a rate limit in front of the form. With Cloudflare: Security, WAF, Rate limiting rules, match `URI Path` contains `/subscribe` and method `POST`, 5 requests per 10 minutes per IP, action Block. A bot can post straight to your Parley address, so a defence on the page that embeds the form does not help; the limit must be on the address the form posts to.
3. Set `PARLEY_TRUST_PROXY_HEADER` (such as `CF-Connecting-IP` behind Cloudflare). Without it every visitor looks like your proxy, so the per-visitor cap is one shared limit.
4. In Resend, look at Emails for what went out, and Logs for the requests. Bounces and complaints from strangers hurt your reputation, so watch them for a few days.

If you are stuck, open an issue at <https://github.com/grantstephens/parley/issues> with the version and the relevant log lines (check them for anything private first). For a security problem see `SECURITY.md`.

## Passkeys

People can add a passkey on **My account** and sign in with their fingerprint, face or device PIN. The emailed link always still works, so a lost phone never locks anyone out.

- **They need https.** Browsers only offer passkeys on an https address (or `localhost`). On plain http Parley logs `passkeys are off` at start and hides the buttons; nothing else changes.
- **They belong to the address.** A passkey is tied to the host in `PARLEY_BASE_URL` (for `https://lists.example.org` that is `lists.example.org`). If you move the site to a different host, every passkey stops working, and people sign in by email and add them again. Keep that in mind before changing the address.
- **A lost or stolen device:** the person removes its passkey from My account (signed in by email link). An owner who loses access to everything signs in by email and removes it; there is nothing for an organiser to reset, because email sign-in is always open.
- **Adding one emails the owner of the account**, so a stolen session can't quietly add a way back in. Passkey sign-ins and failures are not logged beyond a warning when one is refused (for example a possible cloned key).
- **Backups and erasure:** the public keys are in the database and so in backups; erasing a person deletes theirs, and their data download lists the passkeys' names and dates, never the keys.
- **Privacy of the script:** the sign-in page and My account load one small script from Parley itself (`/static/passkeys.js`). It talks only to Parley. Every other page runs none.

## Two-step sign-in

Optional and personal. A member turns it on from **My account → Two-step sign-in** with an authenticator app, a hardware security key, or both. After that, the emailed link is only the first step: they also give the app's code, a recovery code, or touch the key. A passkey skips the second step, since it is already two things.

- **Nothing to configure.** The authenticator app needs no extra setting. Security keys, like passkeys, need an https address and are tied to the host in `PARLEY_BASE_URL`.
- **A lost phone:** the person signs in with the emailed link and a **recovery code** (ten are shown once when they turn it on). Each works once. They can make a fresh set from the same page.
- **Lost phone and lost recovery codes:** an **owner** opens Members, the ⋯ menu for that person, **Reset two-step**. It removes their app, keys and codes, emails them to say so, and leaves passkeys alone. Only do it when you are sure it is them asking; their email link then signs them in on its own until they set it up again. An owner can't reset their own this way, so two owners are safer than one.
- **A locked-out sign-in:** five wrong codes drop the half-finished sign-in and a member gets ten tries an hour; they ask for a new link. A restart of the server also drops half-finished sign-ins, and the link is already used, so they ask for another.
- **Clocks:** authenticator codes depend on the phone's clock. Codes one 30-second step either side are accepted, but not older ones, and each is good once.
- **Backups and secrets:** authenticator secrets are in the database (the codes are only hashed). A leaked backup would therefore let someone generate codes, though they would still need the emailed link. Treat backups as sensitive, as you already do. Erasing a person deletes their secrets and codes.
