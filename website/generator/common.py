import json, os, html, re

BASE = "https://parley.hub13.xyz"
REPO = "https://github.com/grantstephens/parley"
OUT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "public")
UPDATED = "2026-12-04"

NAV = [
    ("/who-its-for/", "Who it\u2019s for"),
    ("/how-it-works/", "How it works"),
    ("/self-hosting/", "Self-hosting"),
    ("/pricing/", "Pricing"),
    ("/faq/", "FAQ"),
]

MARK = '<svg viewBox="0 0 53 32" width="32" height="19" aria-hidden="true" focusable="false"><path d="M0.2 16 L52 0 L52 32 Z" fill="currentColor"/></svg>'


def esc(s):
    return html.escape(s, quote=True)


def header(path):
    items = []
    for href, label in NAV:
        cur = ' aria-current="page"' if href == path else ""
        items.append('<li><a href="%s"%s>%s</a></li>' % (href, cur, label))
    items.append('<li><a href="%s" rel="noopener">GitHub</a></li>' % REPO)
    return (
        '<header class="site-header"><div class="wrap">\n'
        '<a class="brand" href="/">%s<span>parley</span></a>\n'
        '<nav aria-label="Main"><ul>%s</ul></nav>\n'
        "</div></header>" % (MARK, "".join(items))
    )


# Self-hosted Umami. Its host is allowed in public/_headers (script-src and
# connect-src); change both together.
ANALYTICS_HOST = "https://a7s.hub13.xyz"
ANALYTICS = '<script defer src="%s/script.js" data-website-id="3833ca27-59a2-41dd-8b2a-a9de0595b294"></script>' % ANALYTICS_HOST

_A = re.compile(r"<a\b([^>]*)>(.*?)</a>", re.S)
_SUMMARY = re.compile(r"<summary\b([^>]*)>(.*?)</summary>", re.S)


def _label(inner):
    t = html.unescape(re.sub(r"<[^>]+>", " ", inner))
    t = " ".join(t.split())
    return html.escape(t[:80], quote=True)


def track_clicks(page_html):
    """Tag every link, button and FAQ question so Umami records clicks.

    Umami reads data-umami-event from the clicked element (or the nearest
    parent that has one). Links off the site, mailto links, buttons, other
    links and FAQ questions each get their own event name, with the target and
    the visible text as properties."""
    def link(m):
        attrs, inner = m.group(1), m.group(2)
        if "data-umami-event" in attrs:
            return m.group(0)
        href = re.search(r'href="([^"]*)"', attrs)
        if not href:
            return m.group(0)
        h = href.group(1)
        cls = re.search(r'class="([^"]*)"', attrs)
        label = _label(inner)
        if h.startswith("mailto:"):
            addr = h[len("mailto:"):].split("?")[0]
            extra = ' data-umami-event="email-click" data-umami-event-address="%s"' % addr
        elif re.match(r"https?://", h) and not h.startswith(BASE):
            extra = ' data-umami-event="outbound-link-click" data-umami-event-url="%s"' % h
        elif cls and re.search(r"\bbtn\b", cls.group(1)):
            extra = ' data-umami-event="button-click" data-umami-event-to="%s"' % h
        else:
            extra = ' data-umami-event="link-click" data-umami-event-to="%s"' % h
        return "<a%s%s data-umami-event-label=\"%s\">%s</a>" % (attrs, extra, label, inner)

    def summary(m):
        attrs, inner = m.group(1), m.group(2)
        if "data-umami-event" in attrs:
            return m.group(0)
        return '<summary%s data-umami-event="faq-toggle" data-umami-event-label="%s">%s</summary>' % (attrs, _label(inner), inner)

    return _SUMMARY.sub(summary, _A.sub(link, page_html))


FOOTER = """<footer class="site-footer"><div class="wrap">
<div>
<p><strong>Parley</strong> is a self-hosted discussion mailing list for small groups.</p>
<p>Open source under the <a href="%(repo)s/blob/main/LICENSE" rel="noopener">AGPL-3.0</a>. Version 0.7: read <a href="/faq/#is-it-ready">how ready it is</a> before you rely on it.</p>
<p>This site counts visits and clicks with self-hosted <a href="https://umami.is" rel="noopener">Umami</a>, which sets no cookies.</p>
</div>
<div>
<h2>Learn</h2>
<ul>
<li><a href="/who-its-for/">Who it&rsquo;s for</a></li>
<li><a href="/how-it-works/">How it works</a></li>
<li><a href="/self-hosting/">Self-hosting guide</a></li>
<li><a href="/pricing/">Hosting and pricing</a></li>
<li><a href="/faq/">FAQ</a></li>
</ul>
</div>
<div>
<h2>Project</h2>
<ul>
<li><a href="%(repo)s" rel="noopener">Source on GitHub</a></li>
<li><a href="%(repo)s/issues" rel="noopener">Report an issue</a></li>
<li><a href="/privacy/">Privacy</a></li>
<li><a href="/llms.txt">llms.txt</a></li>
<li><a href="/sitemap.xml">Sitemap</a></li>
</ul>
</div>
</div></footer>""" % {"repo": REPO}


def ld(obj):
    return '<script type="application/ld+json">%s</script>' % json.dumps(obj, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/")


def page(path, title, desc, body, jsonld=None, crumb=None, og_title=None, noindex=False, scripts=()):
    url = BASE + path
    graph = list(jsonld or [])
    if crumb:
        graph.append({
            "@context": "https://schema.org",
            "@type": "BreadcrumbList",
            "itemListElement": [
                {"@type": "ListItem", "position": 1, "name": "Parley", "item": BASE + "/"},
                {"@type": "ListItem", "position": 2, "name": crumb, "item": url},
            ],
        })
    head = [
        '<!doctype html>',
        '<html lang="en-GB">',
        '<head>',
        '<meta charset="utf-8">',
        '<meta name="viewport" content="width=device-width, initial-scale=1">',
        '<title>%s</title>' % esc(title),
        '<meta name="description" content="%s">' % esc(desc),
    ]
    if noindex:
        head.append('<meta name="robots" content="noindex">')
    else:
        head.append('<meta name="robots" content="index, follow, max-image-preview:large">')
        head.append('<link rel="canonical" href="%s">' % url)
    head += [
        '<meta name="theme-color" content="#f7f5f0" media="(prefers-color-scheme: light)">',
        '<meta name="theme-color" content="#15171b" media="(prefers-color-scheme: dark)">',
        '<meta property="og:type" content="website">',
        '<meta property="og:site_name" content="Parley">',
        '<meta property="og:locale" content="en_GB">',
        '<meta property="og:title" content="%s">' % esc(og_title or title),
        '<meta property="og:description" content="%s">' % esc(desc),
        '<meta property="og:url" content="%s">' % url,
        '<meta property="og:image" content="%s/og.png">' % BASE,
        '<meta property="og:image:width" content="1200">',
        '<meta property="og:image:height" content="630">',
        '<meta property="og:image:alt" content="Parley: a self-hosted discussion mailing list for clubs and non-profits">',
        '<meta name="twitter:card" content="summary_large_image">',
        '<meta name="twitter:title" content="%s">' % esc(og_title or title),
        '<meta name="twitter:description" content="%s">' % esc(desc),
        '<meta name="twitter:image" content="%s/og.png">' % BASE,
        '<link rel="icon" href="/favicon.svg" type="image/svg+xml">',
        '<link rel="icon" href="/favicon.ico" sizes="32x32">',
        '<link rel="apple-touch-icon" href="/apple-touch-icon.png">',
        '<link rel="stylesheet" href="/style.css?v=%STYLEV%">',
        ANALYTICS,
    ] + ['<script defer src="%s"></script>' % s for s in scripts]
    for g in graph:
        head.append(ld(g))
    head.append('</head>')
    out = track_clicks("\n".join(head) + '\n<body>\n<a class="skip" href="#main">Skip to content</a>\n' + header(path) + '\n<main id="main">\n' + body + '\n</main>\n' + FOOTER + '\n</body>\n</html>\n')
    return out


def write(rel, content):
    p = os.path.join(OUT, rel)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    open(p, "w").write(content)


def shot(name, w, h, alt, caption=None, eager=False, cls="shot"):
    import hashlib
    v = hashlib.sha1(open(os.path.join(OUT, "img", name + ".webp"), "rb").read()).hexdigest()[:8]
    img = '<img src="/img/%s.webp?v=%s" width="%d" height="%d" alt="%s"%s>' % (
        name, v, w, h, esc(alt),
        ' fetchpriority="high" decoding="async"' if eager else ' loading="lazy" decoding="async"')
    cap = "<figcaption>%s</figcaption>" % caption if caption else ""
    return '<figure><div class="%s">%s</div>%s</figure>' % (cls, img, cap)
