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
<h2 id="volume">Estimating the cost</h2>
<p class="measure">Every email in or out counts towards Resend&rsquo;s allowance. A post counts once when it arrives, and once more for each member who gets it by email. Members on a digest get at most one email per day or week instead of one per post, and members who choose web-only get none. Sign-in links and confirmations add a few more. As a rule of thumb:</p>
<p class="measure"><strong>emails a month &asymp; posts &times; (members on every-message + 1) + digests sent</strong></p>
<div class="table-wrap">
<table>
<thead><tr><th scope="col">A group of&hellip;</th><th scope="col">Everyone gets</th><th scope="col">Emails a month</th><th scope="col">Resend plan that fits</th><th scope="col">Resend&rsquo;s price</th></tr></thead>
<tbody>
<tr><td>25 members, 30 posts a month</td><td>A weekly digest</td><td>About 130</td><td>Free</td><td>$0</td></tr>
<tr><td>25 members, 30 posts a month</td><td>Every message</td><td>About 780</td><td>Free, as long as no day goes over 100 emails (see below)</td><td>$0, or $20 a month for Pro if busy days do</td></tr>
<tr><td>150 members, 60 posts a month</td><td>Every message</td><td>About 9,000</td><td>Pro (50,000 emails)</td><td>$20 a month</td></tr>
<tr><td>300 members, 200 posts a month</td><td>Every message</td><td>About 60,000</td><td>Pro (100,000 emails)</td><td>$35 a month</td></tr>
</tbody>
</table>
</div>
<p class="measure">Resend prices in US dollars. These are its published plans as of December 2026: <strong>Free</strong> ($0, 3,000 emails a month and no more than 100 a day), <strong>Pro</strong> ($20 a month for 50,000 emails, or $35 for 100,000) and larger Scale plans above that. Check <a href="https://resend.com/pricing" rel="noopener">resend.com/pricing</a> for the current figures.</p>
<p class="measure"><strong>The free plan&rsquo;s daily limit.</strong> The free plan allows 3,000 emails a month, which a small list stays well under, but no more than 100 on any one day, and that limit counts every email. A post to 25 members is 26 emails (25 out, 1 in), so four posts on one day would pass it and Resend would refuse the rest until the next day. A quiet list of that size fits the free plan comfortably. A list with busy days, a long thread or a burst of announcements, needs Pro, which has no daily limit. The monthly total alone doesn&rsquo;t tell you: think about your busiest day.</p>
<h3>Where the free plan runs out</h3>
<p class="measure">The worst case is everyone on every message, because each post then goes out once per member. A post costs one email in plus one out per member, so the free plan&rsquo;s 3,000 a month is used up after about 3,000 &divide; (members + 1) posts, and its 100-a-day limit allows at most 100 &divide; (members + 1) posts on one day:</p>
<div class="table-wrap">
<table>
<thead><tr><th scope="col">Members on every message</th><th scope="col">Emails per post</th><th scope="col">Posts in a month that use up 3,000</th><th scope="col">Most posts in one day on the free plan</th></tr></thead>
<tbody>
<tr><td>10</td><td>11</td><td>about 270</td><td>9</td></tr>
<tr><td>25</td><td>26</td><td>about 115</td><td>3</td></tr>
<tr><td>50</td><td>51</td><td>about 60</td><td>1</td></tr>
<tr><td>99</td><td>100</td><td>30</td><td>1</td></tr>
<tr><td>100</td><td>101</td><td>30</td><td>none: a single post is over the limit</td></tr>
<tr><td>150</td><td>151</td><td>about 20</td><td>none</td></tr>
<tr><td>300</td><td>301</td><td>about 10</td><td>none</td></tr>
</tbody>
</table>
</div>
<p class="measure">So the daily limit bites long before the monthly one: at 50 members a second post on the same day is refused, and with 100 or more members on every message the free plan cannot carry even one post a day. Members on a digest cost one email per day or week instead, so a list with most people on digests goes much further. Sign-in links and confirmations add a few emails on top.</p>
<p class="measure"><strong>Your hosted price</strong> is Resend&rsquo;s cost for your volume plus our small fee for running Parley, quoted in euros. The quote gives you the single total.</p>
<p class="measure">Registered nonprofits can apply to Resend for 50%% off its paid plans at <a href="https://resend.com/nonprofits" rel="noopener">resend.com/nonprofits</a>. That applies to your own Resend account, so it helps if you self-host.</p>
<p class="fine measure">The examples are estimates to show the scale of things, not a quote. The same group on digests sends far less email than on live messages, which is why digests are the default for new members.</p>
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
<p>Parley is at version 0.6. A group that hosts with us is among the first to run it live, and we would rather you knew that up front. Start with a trial list and a few friendly members. <a href="/faq/#is-it-ready">How ready is it, honestly?</a></p>
</div>
</section>

<div class="cta">
<h2>Not sure which is for you?</h2>
<p>If you are comfortable with Docker, the self-hosting guide gets you running in an hour or two. If not, drop us a line.</p>
<div class="actions"><a class="btn btn-primary" href="/self-hosting/">Self-hosting guide</a><a class="btn" href="%(mailto)s">Ask us about hosting</a></div>
</div>
</div>
""" % dict(mailto=MAILTO)

write("pricing/index.html", page("/pricing/", TITLE, DESC, body, crumb="Pricing"))
