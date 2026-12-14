from common import *

TITLE = "How Parley works: sender checks, moderation and privacy"
DESC = "Follow a post through Parley: sender checks, held posts, hidden addresses, delivery to each member and a searchable archive."

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / How it works</p>
<div class="page-head">
<h1>How Parley works</h1>
<p class="lede">A member emails the list address, everyone subscribed receives it, replies go back to the group. Here is what happens in between, and why it is built the way it is.</p>
</div>

<nav class="toc" aria-label="On this page"><strong>On this page</strong>
<ul>
<li><a href="#post">What happens to a post</a></li>
<li><a href="#held">Why a post can be held</a></li>
<li><a href="#privacy">Privacy by default</a></li>
<li><a href="#modes">Delivery modes and the archive</a></li>
<li><a href="#joining">Joining and signing in</a></li>
<li><a href="#data">Your members&rsquo; data</a></li>
<li><a href="#under">Under the hood</a></li>
</ul></nav>

<section aria-labelledby="post">
<h2 id="post">What happens to a post</h2>
<ol class="steps">
<li><h3>It arrives</h3><p>Your list domain&rsquo;s mail goes to the email provider, <a href="https://resend.com" rel="noopener">Resend</a>. Resend tells Parley about each new message with a signed notice, and Parley checks the signature before it believes anything.</p></li>
<li><h3>The sender is checked</h3><p>Email &ldquo;From&rdquo; lines are easy to forge, so Parley uses the provider&rsquo;s verdict on whether the message really came from that domain (SPF, DKIM and DMARC). By default it only relays a post from a member (or from an extra address a member has confirmed) whose sender passed that check. A list can be set to accept verified posts from non-members too.</p></li>
<li><h3>The rules are applied</h3><p>Auto-replies and mail loops are dropped, and a post whose subject reads like an out-of-office reply is held for a moderator. Per-person and per-list rate limits apply. Risky file types and attachments over the list&rsquo;s size limit are stopped. Most failures are held for a moderator rather than bounced; a few are dropped, as described below.</p></li>
<li><h3>It is stored and queued together</h3><p>An accepted post goes into the archive and the delivery queue in one database transaction, so a crash cannot lose it or half-send it.</p></li>
<li><h3>It is rewritten for the group</h3><p>The sender appears as &ldquo;Name via List&rdquo;, replies go to the list, list headers and a signed unsubscribe link are added, formatting is reduced to a safe set, and location and other metadata are stripped from images embedded in the message (attached files are passed on unchanged). Threading is set against each recipient&rsquo;s own copy so their mail app groups the conversation.</p></li>
<li><h3>It is delivered once to each person</h3><p>Each recipient&rsquo;s copy has its own idempotency key, so a retry after a crash cannot send it twice. Failed sends are retried with growing waits. Addresses that hard-bounce or complain are suppressed so they stop hurting your sending reputation.</p></li>
</ol>
</section>

<section aria-labelledby="held">
<h2 id="held">Why a post can be held</h2>
<p class="measure">A held post is not delivered and the sender is not told. Moderators see it in a queue, with who it is from and why it was held, and choose to <strong>approve and send</strong>, <strong>reject</strong> (delete it) or <strong>reject and block the sender</strong>. Blocking is offered only for senders whose address was verified, because a forged address could belong to a real member. Posts are held when:</p>
<ul class="plain measure">
<li>the sender claims to be a member but could not be verified, for example a forged address;</li>
<li>the sender is not a member and the list is set to hold such posts;</li>
<li>the sender is not allowed to post under the list&rsquo;s posting rule;</li>
<li>the sender or the list went over its hourly post limit;</li>
<li>an attachment is over the list&rsquo;s size limit or of a blocked file type;</li>
<li>it is one of a new member&rsquo;s first posts, if you have asked for those to be checked.</li>
</ul>
<p class="measure">Some things are dropped instead, silently: auto-replies that say they are automatic, mail loops, posts from blocked senders, attachments over 25&nbsp;MB (or 40&nbsp;MB in total) which are never downloaded, and, <strong>by default, posts from people who are not members</strong>. The list setting for non-members can be changed to hold those for a moderator, or to accept them when the sender is verified.</p>
<p class="measure">There is no bounce message to a forged sender (which would only send spam to an innocent person). Moderators are emailed at most once an hour about waiting posts, and held posts are deleted after 30 days, a setting per list.</p>
<div class="narrow">%(mod)s</div>
</section>

<section aria-labelledby="privacy">
<h2 id="privacy">Privacy by default</h2>
<p class="measure">Wherever a setting has a privacy side, it starts on the protective value and an organiser opts out deliberately.</p>
<ul class="plain measure">
<li><strong>Addresses are hidden.</strong> Posts show the sender&rsquo;s name only, and a member can choose to show their address. Organisers and moderators can always see it.</li>
<li><strong>Names are kept honest.</strong> A display name containing an @ is replaced with &ldquo;A member&rdquo;, angle brackets are removed, and names that present as a role, such as Moderator or Admin, are refused. Someone with no name appears as &ldquo;A member&rdquo;, never as any part of their address.</li>
<li><strong>Remote images are blocked</strong> in posts, so a sender&rsquo;s server cannot learn when members open mail.</li>
<li><strong>The archive is members-only</strong> and hidden from search engines until you make it public.</li>
<li><strong>Joining is invite-only</strong> until you open it, and a list cannot take public sign-ups without a privacy notice.</li>
<li><strong>Parley serves almost no JavaScript</strong>: only a small script on the sign-in pages and My account, for passkeys and security keys. Everything else, including the archive, where messages are shown, runs none, and a strict content security policy stops a malicious message running anything (an owner can also add an optional analytics script).</li>
</ul>
<p class="measure">Here is the same message a member receives:</p>
%(mail)s
</section>

<section aria-labelledby="modes">
<h2 id="modes">Delivery modes and the archive</h2>
<p class="measure">Each member picks how they get email: <strong>every message</strong>, a <strong>daily digest</strong>, a <strong>weekly digest</strong>, or <strong>web only</strong> (nothing by email; read the archive). New members start on the daily digest, and organisers can change that default or limit the choices. Digests open with an index of the messages&rsquo; subjects, hide quoted replies and link to the archive. A digest missed while the server was down goes out when it starts again.</p>
<p class="measure">The archive is threaded and searchable, with quoted text folded away behind &ldquo;Show quoted text&rdquo;. The original is always stored. Message bodies show as plain text and attachments only ever download, so nothing in an archived message can run.</p>
%(archive)s
</section>

<section aria-labelledby="joining">
<h2 id="joining">Joining and signing in</h2>
<p class="measure">Each list chooses how people join: <strong>invite-only</strong> (an organiser adds them), <strong>approval</strong> (people ask, an organiser says yes) or <strong>open</strong> (anyone who confirms their email). People who join through the form confirm by email first, and the response is the same whether or not the address is already on the list, so nobody can use the form to find out who is a member. Members an organiser adds by hand are active straight away, and a CSV import asks each person to confirm unless you untick that.</p>
<p class="measure">A plain HTML form on any static website can post to Parley and works without JavaScript. See the <a href="/self-hosting/#signup-form">sign-up form</a> in the guide.</p>
<p class="measure">There are no passwords. Signing in sends a link that works once and lasts 15 minutes. The link opens a page with a button, and only pressing it signs you in, so mail scanners that pre-open links cannot use it up. An organiser&rsquo;s or moderator&rsquo;s link also only works in the browser that asked for it.</p>
</section>

<section aria-labelledby="data">
<h2 id="data">Your members&rsquo; data</h2>
<ul class="plain measure">
<li><strong>Consent records:</strong> for people who join through the form or confirm after an import, when and how they joined and which version of the privacy notice they saw, and when they left.</li>
<li><strong>Download:</strong> a file with one person&rsquo;s profile, consent records and the text of their posts, from the admin or from their own page.</li>
<li><strong>Erasure:</strong> removes a person&rsquo;s name and address from their records, their messages&rsquo; sender fields, the search index and the delivery queue. Text someone wrote about themselves inside a message body cannot be scrubbed automatically, and backups cannot be edited; both are stated limits.</li>
<li><strong>Import and export:</strong> export gives every member with their consent record. Import needs an email column and takes name, role, mode and consent dates if you have them, up to 5,000 rows. People imported from a file are asked to confirm before they get any email, unless you untick that.</li>
</ul>
<p class="fine measure">Parley gives you the tools. Whether your group&rsquo;s use of them meets the law where you live is for you to decide.</p>
</section>

<section aria-labelledby="under">
<h2 id="under">Under the hood</h2>
<ul class="plain measure">
<li>One Go program that serves the web pages, receives the provider&rsquo;s webhooks and runs the background jobs: delivery every few seconds, digests and moderator notices every minute, clean-up every hour.</li>
<li>SQLite for storage, in a single file. No separate database server.</li>
<li>Resend carries the mail, in and out. Parley does not run a mail server.</li>
<li>Server-rendered pages with a strict content security policy and no fonts or third-party requests. The only script is one small one, for passkeys and security keys, on the sign-in pages and My account.</li>
<li>Runs as one instance: the rate limiter and delivery loop live in the process, so you do not scale it out.</li>
<li>The core rules live in a package that knows nothing about the database, the provider or the web, which is what the test suite leans on.</li>
</ul>
<p class="measure">The code is on <a href="%(repo)s" rel="noopener">GitHub</a> under the AGPL-3.0.</p>
</section>

<div class="cta">
<h2>Ready to try it?</h2>
<p>The self-hosting guide goes from an empty server to a working list.</p>
<div class="actions"><a class="btn btn-primary" href="/self-hosting/">Self-hosting guide</a><a class="btn" href="/faq/">Read the FAQ</a></div>
</div>
</div>
""" % dict(
    repo=REPO,
    mod=shot("admin-moderation", 1680, 1120, "The held posts queue showing two posts from non-members waiting for a moderator", "The moderation queue: approve and send, reject, or reject and block the sender."),
    archive=shot("archive-list", 1680, 880, "The archive of a demonstration list, showing six threads with who started them, when, and how many replies", "The archive: threads, search and reply counts.", ),
    mail="""<div class="mail" role="img" aria-label="An example message as a member receives it">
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
</div>""",
)

write("how-it-works/index.html", page("/how-it-works/", TITLE, DESC, body, crumb="How it works"))
