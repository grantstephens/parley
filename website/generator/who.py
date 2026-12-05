from common import *

TITLE = "Who Parley is for: clubs, societies and small non-profits"
DESC = "Parley suits small groups that talk by email, from tens to a few hundred members. Who it fits, who it doesn't, and how it compares with groups.io."

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / Who it&rsquo;s for</p>
<div class="page-head">
<h1>Who Parley is for</h1>
<p class="lede">Parley is a discussion list for small groups that already talk by email and want to keep doing so, with proper privacy, moderation and a record of what was said.</p>
</div>

<section aria-labelledby="fit">
<h2 id="fit">A good fit</h2>
<ul class="plain measure">
<li><strong>Size:</strong> tens to a few hundred members and a few messages a day. That is what Parley is designed for.</li>
<li><strong>Style:</strong> a conversation among members, not announcements to an audience. Anyone can start a thread and anyone can reply.</li>
<li><strong>People:</strong> mixed ages and confidence with technology. Members only need an email address. There is no app, no password and nothing to install.</li>
<li><strong>Care:</strong> you would like members&rsquo; addresses kept private, strangers&rsquo; posts held or discarded rather than relayed, and the data protection basics (consent records, a privacy notice, erasure) taken care of.</li>
<li><strong>Someone to run it:</strong> one volunteer who can run a Docker container and follow a guide. After setup it needs very little attention.</li>
</ul>
</section>

<section aria-labelledby="examples">
<h2 id="examples">Groups it suits</h2>
<div class="cards">
<div class="card"><h3>Allotment and community garden societies</h3><p>Water butt orders, working parties, spare seedlings and who has the shed key. The demonstration screens on this site are an invented allotment society.</p></div>
<div class="card"><h3>Residents&rsquo; and tenants&rsquo; associations</h3><p>A committee that needs to reach every household, with replies going to everyone and a searchable record of past decisions.</p></div>
<div class="card"><h3>Clubs, choirs and teams</h3><p>Rehearsal changes, lifts, kit and the occasional heated debate about the AGM date.</p></div>
<div class="card"><h3>Village halls and volunteer groups</h3><p>Rotas, events and thank-yous among the people who keep a local place running.</p></div>
</div>
</section>

<section aria-labelledby="notfit">
<h2 id="notfit">Not a good fit</h2>
<p class="measure">Parley does one job. If you need one of these, it is the wrong tool, and it is better to know now:</p>
<ul class="plain measure">
<li><strong>Newsletters and campaigns.</strong> Parley is for conversation among members. Sending a polished, tracked mailing to an audience is a different kind of product.</li>
<li><strong>Large lists.</strong> Thousands of members would need different sending, throttling and support than Parley is built for.</li>
<li><strong>Everything-in-one group tools.</strong> There are no shared files, calendar, chat or wiki.</li>
<li><strong>Paid memberships.</strong> Parley does not handle subscriptions or payments. It is one group per installation, run by you or, if you prefer, by us: see <a href="/pricing/">hosting and pricing</a>.</li>
<li><strong>Meetings, agendas and minutes.</strong> Planned for later. Version 1 is the discussion list only.</li>
</ul>
</section>

<section aria-labelledby="compare">
<h2 id="compare">How it compares</h2>
<p class="measure">Parley sits between hosted services and traditional list software. This is our understanding of the alternatives, so check each project for its current details before you decide.</p>
<div class="table-wrap">
<table>
<thead><tr><th scope="col">&nbsp;</th><th scope="col">Parley</th><th scope="col">groups.io</th><th scope="col">Google Groups</th><th scope="col">Mailman 3</th></tr></thead>
<tbody>
<tr><th scope="row">Who runs it</th><td>You</td><td>The company (hosted)</td><td>Google (hosted)</td><td>You, or a host that offers it</td></tr>
<tr><th scope="row">Software cost</th><td>Free, open source (AGPL-3.0)</td><td>Free and paid plans</td><td>Free with a Google account; Workspace plans</td><td>Free, open source</td></tr>
<tr><th scope="row">Mail server to run</th><td>No: an email provider carries the mail</td><td>No</td><td>No</td><td>Yes: you connect it to a mail server</td></tr>
<tr><th scope="row">Members need an account</th><td>No, email is enough</td><td>Optional for the web side</td><td>Web access is tied to Google accounts</td><td>Optional</td></tr>
<tr><th scope="row">Extras</th><td>Archive, digests, moderation, join form</td><td>Files, calendar, wiki, chat and more on paid plans; the free plan is a basic email list for up to 100 members</td><td>Archive and Google integration</td><td>Archive, many list options</td></tr>
<tr><th scope="row">Best when</th><td>You want a small, private list you control without running a mail server</td><td>You want a rich hosted group with little setup</td><td>Your group already lives in Google</td><td>You have the skills and appetite to run mail infrastructure</td></tr>
</tbody>
</table>
</div>
<p class="measure">If you want the most features with the least work, a hosted service such as groups.io is a sensible choice. Parley is for groups that would rather own their list and keep it small.</p>
</section>

<div class="cta">
<h2>Sounds like your group?</h2>
<p>Have a look at how a post travels through Parley, or go straight to setting one up.</p>
<div class="actions">
<a class="btn btn-primary" href="/self-hosting/">Self-hosting guide</a>
<a class="btn" href="/how-it-works/">How it works</a>
</div>
</div>
</div>
"""

write("who-its-for/index.html", page("/who-its-for/", TITLE, DESC, body, crumb="Who it\u2019s for"))
