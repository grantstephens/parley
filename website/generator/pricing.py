from common import *

TITLE = "Parley hosting and pricing: we can run your list for you"
DESC = "Run Parley yourself for free, or let us run it for you. Hosted pricing follows the email you send, not your member count. No setup fee."

MAILTO = "mailto:hello@hub13.xyz?subject=Parley%20hosting%20quote"

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / Pricing</p>
<div class="page-head">
<h1>Hosting and pricing</h1>
<p class="lede">Parley is free to run yourself. If you would rather not look after a server, we will run it for you.</p>
</div>

<section aria-labelledby="two">
<h2 id="two">Two ways to have a Parley</h2>
<div class="cards">
<div class="card">
<h3>Run it yourself</h3>
<p class="price">Free</p>
<ul class="plain">
<li>Open source under the AGPL-3.0.</li>
<li>You provide a small server, a domain and a Resend account, and pay Resend directly.</li>
<li>You do the setup, backups and updates.</li>
</ul>
<p><a class="btn" href="/self-hosting/">Self-hosting guide</a></p>
</div>
<div class="card featured">
<h3>We run it for you</h3>
<p class="price">Priced by email volume</p>
<ul class="plain">
<li>No setup fee.</li>
<li>Email sending is included: you do not need your own Resend account.</li>
<li>Setup, backups, updates and email support are included.</li>
<li>Yearly billing includes your group&rsquo;s domain name.</li>
</ul>
<p><a class="btn btn-primary" href="%(mailto)s">Ask for a quote</a></p>
</div>
</div>
</section>

<section aria-labelledby="how">
<h2 id="how">How the price works</h2>
<p class="measure">Hosted pricing follows how much email your group sends, not how many members it has. We take what Resend charges for the volume you need and add a small fee for running Parley for you. Our quotes are in euros; Resend itself prices in US dollars.</p>
<p class="measure">That makes it fair for quiet groups: a list of 200 people who post a few times a month costs less than a lively list of 40. Below you can estimate your volume and see what Resend charges for it.</p>
</section>

<section aria-labelledby="included">
<h2 id="included">What is included</h2>
<ul class="plain measure">
<li><strong>Setup.</strong> We set up Parley, your DNS and Resend, and your first list, with you.</li>
<li><strong>Email sending.</strong> The email your group sends and receives is covered by the price. There is no separate Resend bill.</li>
<li><strong>Backups.</strong> We back up your list&rsquo;s data.</li>
<li><strong>Updates.</strong> We move you to new versions of Parley.</li>
<li><strong>Support.</strong> Email support at <a href="mailto:hello@hub13.xyz">hello@hub13.xyz</a>.</li>
<li><strong>Your domain.</strong> With yearly billing, your group&rsquo;s domain name is included.</li>
</ul>
<p class="measure">Each group gets its own Parley, because Parley is built as one group per installation. Yours is separate from everyone else&rsquo;s. It is the same open-source software either way.</p>
</section>

<section aria-labelledby="volume">
<h2 id="volume">Estimate the email cost</h2>
<p class="measure">Parley sends mail through Resend, and you pay Resend for the email. Every email in or out counts, so a post to 25 members is 26 emails: one in, 25 out. Put in your group and see roughly what that costs.</p>

<form id="estimate" class="estimate" hidden>
<div class="estimate-fields">
<div class="field"><label for="est-members">Members</label><input id="est-members" type="number" inputmode="numeric" min="0" max="100000" value="25"></div>
<div class="field"><label for="est-posts">Posts a month</label><input id="est-posts" type="number" inputmode="numeric" min="0" max="100000" value="30"></div>
<div class="field"><label for="est-mode">Members get</label><select id="est-mode"><option value="live">Every message</option><option value="daily">A daily digest</option><option value="weekly">A weekly digest</option></select></div>
</div>
<div class="estimate-result" role="status" aria-live="polite">
<p class="estimate-price"><span id="est-price"></span> <span class="fine">a month to Resend</span></p>
<p id="est-detail" class="measure"></p>
</div>
</form>

<div class="table-wrap">
<table>
<thead><tr><th scope="col">A group of&hellip;</th><th scope="col">Members get</th><th scope="col">Emails a month</th><th scope="col">Resend plan</th></tr></thead>
<tbody>
<tr><td>25 members, 30 posts a month</td><td>A weekly digest</td><td>About 130</td><td>Free ($0)</td></tr>
<tr><td>25 members, 30 posts a month</td><td>Every message</td><td>About 780</td><td>Free ($0)</td></tr>
<tr><td>150 members, 60 posts a month</td><td>Every message</td><td>About 9,100</td><td>Pro ($20 a month)</td></tr>
<tr><td>300 members, 200 posts a month</td><td>Every message</td><td>About 60,000</td><td>Pro ($35 a month)</td></tr>
</tbody>
</table>
</div>
<p class="fine measure">Resend&rsquo;s plans, as published in December 2026: Free is $0 for 3,000 emails a month and no more than 100 a day; Pro is $20 for 50,000 emails or $35 for 100,000. Check <a href="https://resend.com/pricing" rel="noopener">resend.com/pricing</a> for today&rsquo;s figures. Registered nonprofits can get <a href="https://resend.com/nonprofits" rel="noopener">50%% off</a> paid plans. These are estimates, not a quote; sign-in links and confirmations add a few emails.</p>
<p class="measure"><strong>If we host it for you,</strong> the price is Resend&rsquo;s cost plus a small fee for running Parley, quoted in euros as one total.</p>
</section>

<section aria-labelledby="quote">
<h2 id="quote">Get a quote</h2>
<p class="measure">Email <a href="mailto:hello@hub13.xyz">hello@hub13.xyz</a> and tell us:</p>
<ul class="plain measure">
<li>the name of your group;</li>
<li>roughly how many members you have;</li>
<li>about how many posts a month you expect, and how many people will want every message rather than a digest;</li>
<li>whether you already have a domain for the list, or would like us to include one.</li>
</ul>
<p class="measure">We will reply with a price for monthly or yearly billing.</p>
<div class="actions"><a class="btn btn-primary" href="%(mailto)s">Email us for a quote</a></div>
</section>

<section aria-labelledby="v01">
<h2 id="v01">One thing to know first</h2>
<div class="callout warn measure">
<p>Parley is at version 0.8. A group that hosts with us is among the first to run it live, and we would rather you knew that up front. Start with a trial list and a few friendly members. <a href="/faq/#is-it-ready">How ready is it, honestly?</a></p>
</div>
</section>

<div class="cta">
<h2>Not sure which is for you?</h2>
<p>If you are comfortable with Docker, the self-hosting guide gets you running in an hour or two. If not, drop us a line.</p>
<div class="actions"><a class="btn btn-primary" href="/self-hosting/">Self-hosting guide</a><a class="btn" href="%(mailto)s">Ask us about hosting</a></div>
</div>
</div>
""" % dict(mailto=MAILTO)

write("pricing/index.html", page("/pricing/", TITLE, DESC, body, crumb="Pricing", scripts=("/estimate.js",)))
