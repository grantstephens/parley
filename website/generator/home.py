from common import *

TITLE = "Parley: a self-hosted mailing list for clubs and non-profits"
DESC = "Parley is an open-source, self-hosted mailing list for small groups. Members email one address, everyone gets it, and a web archive keeps the history."

MAIL = """<div class="mail" role="img" aria-label="An example message as a member receives it">
<dl>
<dt>From</dt><dd>&ldquo;Esther Adeyemi via Larkfield Allotment Society&rdquo; &lt;plots@lists.larkfield.example&gt;</dd>
<dt>Reply-To</dt><dd>plots@lists.larkfield.example</dd>
<dt>Subject</dt><dd>[Larkfield] Re: Water butts: bulk order?</dd>
</dl>
<pre>Put me down for one as well, and thank you for
organising this, Maya.

Esther

On Tue, 24 Nov at 14:22, Maya Okafor wrote:
&gt; Thanks both. That makes three so far, seven to go.

-- 
Larkfield Allotment Society
Manage your subscription: https://lists.larkfield.example/m/&hellip;
Unsubscribe: https://lists.larkfield.example/u/&hellip;
Powered by parley: https://parley.hub13.xyz</pre>
</div>"""

body = """
<section class="hero"><div class="wrap">
<div>
<p class="eyebrow"><span class="pill">v0.6</span> &nbsp;Open source &middot; AGPL-3.0</p>
<h1>A mailing list for your group, <em>run by you</em>.</h1>
<p class="lede">Parley is a self-hosted discussion list for clubs, societies and small non-profits. Members email one address, everyone on the list gets it, replies go back to the group, and a web archive keeps the history.</p>
<div class="actions">
<a class="btn btn-primary" href="/self-hosting/">Self-host Parley</a>
<a class="btn" href="/how-it-works/">See how it works</a>
</div>
<p class="fine">One Go program, SQLite and an email provider that carries the mail. No mail server to run, no app for members to install.</p>
</div>
%(hero)s
</div></section>

<div class="wrap">

<section aria-labelledby="what">
<h2 id="what">Email is still how small groups talk</h2>
<p class="measure">Most groups already have a mailing list in their heads: someone emails everyone, people reply. It works for anybody with an inbox, with no new account to forget. What goes wrong is the plumbing: a shared Gmail login, a pile of Cc lines, an address list nobody dares edit, and nobody sure who has dealt with what.</p>
<p class="measure">Parley is that plumbing, done properly and small enough for a volunteer to look after. It does the discussion list and nothing else, so there is little to learn and little to break.</p>
</section>

<section aria-labelledby="who">
<h2 id="who">Who it&rsquo;s for</h2>
<div class="cards three">
<div class="card"><h3>Clubs and societies</h3><p>Allotment societies, choirs, running clubs, community gardens: tens to a few hundred people and a few messages a day.</p></div>
<div class="card"><h3>Residents&rsquo; and tenants&rsquo; associations</h3><p>A committee that needs to reach everyone, with members who reply by email and a record of what was said.</p></div>
<div class="card"><h3>Small non-profits and volunteer groups</h3><p>People who care about their members&rsquo; privacy, would rather not hand a list to a big platform, and have someone who can run a container.</p></div>
</div>
<p><a href="/who-its-for/">More on who Parley suits, and who it does not &rarr;</a></p>
</section>

</div>

<div class="band"><div class="wrap">
<section aria-labelledby="how">
<h2 id="how">How it works</h2>
<ol class="steps three">
<li><h3>Someone emails the list</h3><p>One address for the whole group, such as <code>club@lists.example.org</code>. Members just write to it from their usual mail app.</p></li>
<li><h3>Parley checks and tidies it</h3><p>It confirms the sender really is who they say, holds suspect posts for a moderator, hides addresses and strips risky formatting.</p></li>
<li><h3>Everyone gets a copy</h3><p>One by one as they arrive, or in a daily or weekly digest, each member&rsquo;s choice. Replies go back to the group, and the archive keeps it all.</p></li>
</ol>
<p><a href="/how-it-works/">The details, step by step &rarr;</a></p>
</section>
</div></div>

<div class="wrap">

<section aria-labelledby="features">
<h2 id="features">What you get</h2>
<div class="cards">
<div class="card"><h3>Privacy by default</h3><p>Member addresses are hidden, posts go out as &ldquo;Name via List&rdquo;, remote images are blocked, the archive is members-only and joining is invite-only until you say otherwise.</p></div>
<div class="card"><h3>Moderation without bounces</h3><p>Posts that cannot be checked wait in a queue instead of bouncing back to forged senders. Moderators approve, reject or block, and are told at most once an hour.</p></div>
<div class="card"><h3>Digests and delivery modes</h3><p>Every message, a daily digest, a weekly digest or web only. Digests open with an index of subjects and hide quoted replies.</p></div>
<div class="card"><h3>A searchable archive</h3><p>Threaded, searchable, with quoted text folded away. Keep it members-only, or make it public so search engines can find it.</p></div>
<div class="card"><h3>Join from any website</h3><p>A plain HTML form works without JavaScript. Double opt-in by email, and every sign-up leaves a consent record.</p></div>
<div class="card"><h3>Built for data protection</h3><p>A privacy notice before public sign-ups, consent records, a download of a person&rsquo;s profile, consent records and posts, and erasure on request.</p></div>
<div class="card"><h3>A calm admin</h3><p>Members, approvals, roles, held posts, CSV import and export, and a check of your DNS and your Resend connection. Server-rendered, no JavaScript.</p></div>
<div class="card"><h3>Make it yours</h3><p>Pick your brand colour and Parley builds the whole palette from it, with a matching dark mode that follows each visitor&rsquo;s device. Add your logo and favicon, edit the homepage wording, choose corner style and typeface. Parley&rsquo;s own mark stays small in the footer.</p></div>
</div>
</section>

<section aria-labelledby="see">
<h2 id="see">See it</h2>
<p class="measure">These screens are real, from a demonstration list for a made-up allotment society.</p>
<div class="shots two">
%(mod)s
%(members)s
</div>
%(settings)s
<h3>Your brand, light and dark</h3>
<p class="measure">Choose one colour and the buttons, links, highlights and avatars follow it, with readable contrast checked for you. Dark mode switches on automatically with the visitor&rsquo;s device, and they can choose Auto, Light or Dark from the footer. Below: the same list in dark mode, and another list with a blue brand, a coloured top bar and rounder corners.</p>
<div class="shots two">
%(dark)s
%(brand)s
</div>
<h3>It works on a phone</h3>
<p class="measure">Most people arrive from an email link on a phone for ten seconds. The pages are built for that, and the admin stays usable on a small screen.</p>
<div class="phones">
%(ph1)s
%(ph2)s
</div>
</section>

<section aria-labelledby="mail">
<h2 id="mail">What a message looks like</h2>
<p class="measure">Every member gets the same tidy message. The sender is shown by name, not address, unless they chose to show it, replies go to the list, and every message carries a signed unsubscribe link.</p>
%(mail)s
</section>

<section aria-labelledby="status">
<h2 id="status">Where it is today</h2>
<div class="callout warn">
<p><strong>Version 0.6.</strong> Everything planned for version 1 is built: the mail pipeline, joining, sign-in, admin, moderation, digests, archive, bounce handling and the DNS check. It is tested against simulated mail and a real database, but it has not yet carried a real group&rsquo;s mail through real inboxes.</p>
<p>Try it on a test list first, with people who will tell you what is wrong. <a href="/faq/#is-it-ready">How ready is it, honestly?</a></p>
</div>
</section>

<section aria-labelledby="run">
<h2 id="run">Run it yourself, or let us</h2>
<div class="cards">
<div class="card"><h3>Self-host it</h3><p>Free and open source. You need a small server, a domain and an email provider account, and the guide takes you from nothing to a working list.</p><p><a class="btn btn-primary" href="/self-hosting/">Self-hosting guide</a></p></div>
<div class="card"><h3>We run it for you</h3><p>No server to look after. Setup, backups, updates and email sending are included, priced by how much email your group sends. No setup fee.</p><p><a class="btn" href="/pricing/">Hosting and pricing</a></p></div>
</div>
</section>

<div class="cta">
<h2>Start with a test list</h2>
<p>Parley is at version 0.6. Try it with a few friendly members before you rely on it.</p>
<div class="actions">
<a class="btn btn-primary" href="/self-hosting/">Read the self-hosting guide</a>
<a class="btn" href="%(repo)s" rel="noopener">View the source</a>
</div>
</div>

</div>
""" % dict(
    repo=REPO,
    hero=shot("hero-thread", 1680, 1200, "A conversation in the Parley archive: a thread about a bulk water butt order, each reply shown with its sender and time", eager=True),
    mod=shot("admin-moderation", 1680, 1120, "The held posts queue, with two posts from non-members waiting and buttons to approve, reject or block the sender", "Held posts wait for a moderator. Nobody is bounced."),
    members=shot("admin-members", 1800, 1200, "The members page listing each person with their delivery mode and a few small actions", "Members, roles and delivery modes in one calm table."),
    settings=shot("admin-settings", 1680, 1400, "The settings page: who can join, who can post, what happens to posts from non-members, and the privacy notice", "Joining, posting rules and the privacy notice are settings, not code."),
    dark=shot("theme-dark", 1680, 1040, "The archive in dark mode: dark surfaces, light text and the same green brand colour", "Dark mode follows the visitor's device."),
    brand=shot("theme-brand", 1680, 1040, "The archive in a blue theme with a coloured top bar and rounder corners", "Another brand: blue, with a coloured top bar."),
    ph1=shot("mobile-thread", 780, 1560, "A thread in the archive on a phone", None),
    ph2=shot("mobile-moderation", 780, 1560, "The held posts queue on a phone", None),
    mail=MAIL,
)

jsonld = [
    {
        "@context": "https://schema.org",
        "@type": "SoftwareApplication",
        "name": "Parley",
        "url": BASE + "/",
        "description": DESC,
        "applicationCategory": "CommunicationApplication",
        "operatingSystem": "Linux (Docker)",
        "softwareVersion": "0.6.0",
        "license": "https://www.gnu.org/licenses/agpl-3.0.html",
        "codeRepository": REPO,
        "offers": {"@type": "Offer", "price": "0", "priceCurrency": "GBP"},
        "isAccessibleForFree": True,
    },
    {
        "@context": "https://schema.org",
        "@type": "WebSite",
        "name": "Parley",
        "url": BASE + "/",
        "inLanguage": "en-GB",
    },
]

write("index.html", page("/", TITLE, DESC, body, jsonld, og_title="Parley: a mailing list for your group, run by you"))
