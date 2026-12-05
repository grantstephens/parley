# Contributing to Parley

Parley is a self-hosted discussion mailing list for small groups: one Go binary, SQLite, Resend for mail. It is feature-complete for v1 and being proven on a real list; it is not yet a 1.0.

## Build and test

You need Go 1.27.4 or newer.

```
go build ./cmd/parley
go vet ./...
go test ./... -race -count=1
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

CI runs the same checks (`.github/workflows/ci.yml`) and builds the Docker image.

## Layout

- `cmd/parley`: the server and command line.
- `cmd/demoseed`: builds a demonstration database.
- `listcore`: the domain rules. It imports no database driver, mail provider or web framework.
- `internal/httpd`: the web app, templates and stylesheet.
- `provider/resend`: the Resend implementation of the provider interfaces.
- `store/sqlite`: the SQLite implementation of the store.
- `website/`: the static marketing site. `website/generator/` (Python, standard library only) writes the pages in `website/public/`; edit the generator, run `python3 website/generator/build.py`, and commit both. Deploying needs no build. See `website/README.md`.
- `docs/`: `OPERATIONS.md` (running a server), `LIVE-RUN.md` (the v1 acceptance checklist) and `HANDOFF.md` (context and known gaps).

## Try it with demo data

```
go run ./cmd/demoseed -db demo.db
```

It prints a command that runs the server on `demo.db` (dummy Resend values are fine; nothing sends mail) and a `document.cookie = ...` line. Open <http://localhost:8080/>, paste that line into the browser console, then go to `/me` to be signed in as the owner. All people are fictional.

## Project rules

- **No JavaScript in the product, with one exception.** Menus and the like use plain HTML (`<details>`). The only script is `internal/httpd/static/passkeys.js`, for passkeys and security keys, and only the sign-in pages, My account and its two-step page load it (their CSP, and only theirs, allows `'self'` scripts). Everything must work without it; the emailed link is always available.
- **Strict CSP, so no inline styles or scripts.** Styling goes in the stylesheet; `form-action 'self'` applies.
- **Destructive actions use a confirmation page**, not a tick box.
- **Tests check behaviour, not wiring.** A test should fail if a user-visible thing breaks.
- **Never invent facts on the website**: no prices, features, dates or promises that do not exist.
- **Tokens in URLs are bearer credentials.** Do not log them, do not send them in a referrer, and keep them scrubbed from posts.
- **Never commit keys.** `.env` is ignored.
- Writing is short, plain and in British English.

## Commits

One-line summary in sentence case, with an optional area before a colon (`Settings:`), no trailing full stop; a body when the reason is not obvious. Read `git log --oneline` and match it. For example:

```
Members page: hide email addresses until asked
Settings: one page, per-person confirmation resend, example CSV
```


## Proposing changes

Open an issue first for anything big, so we can agree the shape before you spend time. Small fixes can go straight to a pull request. For a security problem, do not open an issue: see [SECURITY.md](SECURITY.md).

## Licence

Parley is AGPL-3.0 (see `LICENSE`). By contributing you agree that your contribution is licensed under the same terms.
