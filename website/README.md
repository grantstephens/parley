# Parley website

The static site at <https://parley.hub13.xyz>: what Parley is, who it is for, how
it works, a self-hosting guide and a FAQ. Plain HTML and one stylesheet. There is
no JavaScript, no build step and no third-party request; `public/` is the whole
deployable site.

```
website/
  public/            <- deploy this directory
    index.html       home
    who-its-for/     who it suits, and who it does not
    how-it-works/    how a post is checked, held and delivered
    self-hosting/    setup guide, configuration reference, backups, costs
    pricing/         self-hosting is free; hosted by us is priced by email volume
    faq/             questions and answers (also feeds FAQ structured data)
    404.html
    style.css        the only stylesheet (system fonts, light and dark)
    img/             real screenshots, WebP
    favicon.svg, favicon.ico, apple-touch-icon.png, og.png
    robots.txt, sitemap.xml, llms.txt
    _headers         security headers and cache rules (Cloudflare Pages)
    _redirects       short aliases such as /docs -> /self-hosting/
  tools/og.html      source for public/og.png
  wrangler.toml      Pages project settings
```

## Deploy on Cloudflare Pages

**From Git (recommended).** In the Cloudflare dashboard go to Workers & Pages,
Create, Pages, Connect to Git, and choose this repository. Then:

| Setting | Value |
| --- | --- |
| Production branch | `main` |
| Framework preset | None |
| Build command | *(leave empty)* |
| Build output directory | `website/public` |

Add the custom domain `parley.hub13.xyz` under the project's Custom domains tab.
Because the site is only static files, every push to `main` that changes
`website/` deploys it. Pushes that change only the Go code do not need a deploy;
you can limit builds to this folder under Build watch paths (`website/*`).

**From the command line.**

```
npx wrangler pages deploy website/public --project-name parley-site
```

Run it from the repository root. The first run asks you to log in and offers to
create the project.

**Preview locally**, with `_headers` and `_redirects` applied:

```
npx wrangler pages dev website/public
```

## Editing

Pages are ordinary HTML files; edit them directly. A few things to keep in step:

- **Pricing.** `pricing/index.html` states no prices: hosted pricing is a quote
  based on email volume (Resend's price plus a small fee), by email to
  hello@hub13.xyz. When fixed prices exist, add them there, in the FAQ
  (`#hosting`), on the home page and in `llms.txt`.
- **Navigation and footer** are repeated in every page. Change them in all seven
  HTML files (`index.html`, the five section pages and `404.html`).
- **The stylesheet link carries a hash**, `style.css?v=...`, so browsers cache it
  for a year and still pick up changes. After editing `style.css`, replace the
  `?v=` value in each page (any new string works; the first eight characters of
  the file's SHA-1 is the convention: `sha1sum website/public/style.css`).
  Screenshot links work the same way (`/img/name.webp?v=...`): change the `?v=`
  when you replace an image, because `_headers` caches `/img/*` for a year.
- **New pages** need an entry in `sitemap.xml`, a canonical link, a title under
  about 60 characters, a description under about 160, and one `h1`.
- **The content security policy** in `_headers` allows only the site's own images
  and stylesheet. Do not add inline `style=` attributes or scripts; they would be
  blocked.
- **The status wording is deliberate.** Parley is at v0.3 and has not carried
  real mail yet. Keep the version 0.3 notes honest until that changes. The
  self-hosting guide pins a release image (`ghcr.io/grantstephens/parley:0.3.1`):
  bump that version in `self-hosting/index.html` when you cut a newer release.

## Screenshots

The screenshots in `public/img/` are real pages from a demonstration list for an
invented allotment society (Larkfield Allotment Society, `.example` addresses). No
real people or addresses appear. To retake one, build the same data with
`go run ./cmd/demoseed -db demo.db` (from the repository root), run Parley on it, open the page in a browser at 1200 pixels wide and save a
WebP at 1.5x scale; phone shots are 390 wide at 2x. Keep every image's `width` and
`height` attributes in the HTML equal to the file's real pixel size.

`public/og.png` (the social sharing card, 1200 by 630) is a screenshot of
`tools/og.html` rendered at that size. Re-render it if the headline or the main
screenshot changes.
