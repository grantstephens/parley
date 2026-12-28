import hashlib, os, re, subprocess, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import *

# extra CSS the pages need beyond the first draft
css_path = os.path.join(OUT, "style.css")

import home, who, how, host, pricing, faq, privacy  # noqa: each module writes its page on import


def not_found():
    body = """
<div class="wrap">
<div class="page-head">
<h1>That page isn&rsquo;t here</h1>
<p class="lede">The address may be old or mistyped. These are the pages that do exist.</p>
<ul class="plain">
<li><a href="/">Home</a></li>
<li><a href="/who-its-for/">Who Parley is for</a></li>
<li><a href="/how-it-works/">How it works</a></li>
<li><a href="/self-hosting/">Self-hosting guide</a></li>
<li><a href="/faq/">FAQ</a></li>
</ul>
</div>
</div>"""
    return page("/404.html", "Page not found | Parley", "That page could not be found.", body, noindex=True)


write("404.html", not_found())

PAGES = ["/", "/who-its-for/", "/how-it-works/", "/self-hosting/", "/pricing/", "/faq/", "/privacy/"]
urls = "\n".join(
    "  <url><loc>%s%s</loc><lastmod>%s</lastmod></url>" % (BASE, p, UPDATED) for p in PAGES
)
write("sitemap.xml", '<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n%s\n</urlset>\n' % urls)

write("robots.txt", "User-agent: *\nAllow: /\n\nSitemap: %s/sitemap.xml\n" % BASE)

write("llms.txt", """# Parley

> Parley is an open-source (AGPL-3.0), self-hosted discussion mailing list for small groups such as clubs, societies and small non-profits. Members email one address, everyone subscribed receives the message, replies go back to the group, and a web archive keeps the history. One Go program, SQLite, and Resend to carry the mail. Version 0.7: feature-complete for version 1 but not yet run live with real inboxes.

## Learn

- [Who Parley is for](%(b)s/who-its-for/): the groups it suits, the ones it does not, and how it compares to groups.io, Google Groups and Mailman.
- [How it works](%(b)s/how-it-works/): how a post is checked, held or delivered, privacy defaults, delivery modes, joining and data protection.
- [Self-hosting guide](%(b)s/self-hosting/): what you need, Resend and DNS setup, running the Docker container, the first list, the sign-up form, configuration and backups.
- [Hosting and pricing](%(b)s/pricing/): free to self-host, or have us run it; hosted pricing follows email volume (Resend's price plus a small fee), no setup fee, quotes by email.
- [FAQ](%(b)s/faq/): cost, readiness, privacy, licence and limits.

## Project

- [Source code](%(r)s): the repository, issues and licence (AGPL-3.0).
- [Privacy notice](%(b)s/privacy/): what this website collects and your rights.
""" % {"b": BASE, "r": REPO})

write("_redirects", """/self-host /self-hosting/ 301
/install /self-hosting/ 301
/docs /self-hosting/ 301
/guide /self-hosting/ 301
/about /how-it-works/ 301
/who /who-its-for/ 301
""")

write("_headers", """/*
  X-Content-Type-Options: nosniff
  X-Frame-Options: DENY
  Referrer-Policy: strict-origin-when-cross-origin
  Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=(), interest-cohort=()
  Cross-Origin-Opener-Policy: same-origin
  Content-Security-Policy: default-src 'none'; img-src 'self'; style-src 'self'; script-src 'self' https://a7s.hub13.xyz; connect-src https://a7s.hub13.xyz; base-uri 'none'; form-action 'none'; frame-ancestors 'none'

# The pricing estimator is hand-edited and not hash-named: keep it an hour.
/estimate.js
  Cache-Control: public, max-age=3600

# The stylesheet link carries a content hash (?v=...), so it can be kept for good.
/style.css
  Cache-Control: public, max-age=31536000, immutable

# Screenshot links carry a content hash (?v=...), like the stylesheet.
/img/*
  Cache-Control: public, max-age=31536000, immutable

# Icons keep their names when replaced: revalidate weekly.
/favicon.svg
  Cache-Control: public, max-age=604800
/favicon.ico
  Cache-Control: public, max-age=604800
/apple-touch-icon.png
  Cache-Control: public, max-age=604800
/og.png
  Cache-Control: public, max-age=86400
""")

# stamp the stylesheet hash into every page so a changed stylesheet changes its URL
sv = hashlib.sha1(open(css_path, "rb").read()).hexdigest()[:8]
for root, _, files in os.walk(OUT):
    for f in files:
        if f.endswith(".html"):
            p = os.path.join(root, f)
            s = open(p).read()
            if "%STYLEV%" in s:
                open(p, "w").write(s.replace("%STYLEV%", sv))
print("built, style v=" + sv)
