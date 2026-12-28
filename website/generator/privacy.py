from common import *

TITLE = "Privacy notice | Parley"
DESC = "What this website collects, why, who receives it, how long it is kept and your rights under UK data protection law."

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / Privacy</p>
<div class="page-head">
<h1>Privacy notice</h1>
<p class="lede">No cookies, no browser storage and no accounts. Last updated 28 December 2026.</p>
</div>

<section aria-labelledby="who">
<h2 id="who">Who is responsible</h2>
<p class="measure">The controller is Grant Stephens, a sole trader trading as hub13. Email <a href="mailto:hello@hub13.xyz">hello@hub13.xyz</a>. The general hub13 notice is at <a href="https://hub13.xyz/privacy/">hub13.xyz/privacy</a>.</p>
<p class="measure">This notice covers parley.hub13.xyz and email you send about Parley. It does not cover a mailing list run with Parley. Whoever runs a list is responsible for its members&rsquo; data and has their own privacy notice. Where I host a list for a group, the group is the controller and I handle the list&rsquo;s data on its instructions.</p>
</section>

<section aria-labelledby="storage">
<h2 id="storage">Cookies and browser storage</h2>
<p class="measure">This site sets no cookies and stores nothing in your browser. The cost estimator on the pricing page runs in your browser and sends nothing.</p>
</section>

<section aria-labelledby="stats">
<h2 id="stats">Visitor statistics</h2>
<p class="measure">I count visits with self-hosted Umami on my own server. It records the page address and title, the referring page, the time, your screen size and language, your browser, operating system and device type, your approximate location (country, region and town or city, worked out from your IP address), and which links, buttons and FAQ questions you click, with their text and destination. It does not store your IP address in the statistics.</p>
<p class="measure"><strong>Why and lawful basis:</strong> to see which pages are useful, under my legitimate interests. To object, block the script from a7s.hub13.xyz.</p>
</section>

<section aria-labelledby="email">
<h2 id="email">If you email me</h2>
<p class="measure">I receive your address, your name if you give it, and what you write, including anything about your group if you ask for a hosting quote. I use it to reply and to deal with your request: to take steps you ask for before a contract or to perform one, and otherwise under my legitimate interests in answering people who contact me. You do not have to send me anything.</p>
</section>

<section aria-labelledby="logs">
<h2 id="logs">Hosting and server logs</h2>
<p class="measure">The site is hosted on Cloudflare Pages. To deliver it and protect it from abuse, Cloudflare processes your IP address, browser details and the address requested. Analytics requests pass through Cloudflare to my server, which logs the IP address, time, request and browser details. Security software on that server (CrowdSec) blocks abusive traffic and shares the addresses behind suspected attacks with CrowdSec. The lawful basis is my legitimate interest in running a secure service.</p>
</section>

<section aria-labelledby="recipients">
<h2 id="recipients">Who else receives data</h2>
<p class="measure">I do not sell personal data. These providers handle it for me or with me:</p>
<ul class="plain measure">
<li><strong>Cloudflare:</strong> hosting, traffic delivery, security and forwarding email sent to hello@hub13.xyz.</li>
<li><strong>Google:</strong> the mailbox that email is forwarded to.</li>
<li><strong>Hetzner:</strong> storage of encrypted backups of my server, including the statistics.</li>
<li><strong>CrowdSec:</strong> reports of attacking IP addresses.</li>
</ul>
<p class="measure">I may also disclose data where the law requires it. Links to GitHub and other sites take you to services with their own privacy practices.</p>
<p class="measure">Cloudflare and Google are US companies and may process data outside the UK, relying on safeguards such as the UK extension to the EU&ndash;US Data Privacy Framework or standard contractual clauses. Hetzner and CrowdSec are in the EU, which UK law recognises as providing adequate protection.</p>
</section>

<section aria-labelledby="keep">
<h2 id="keep">How long data is kept</h2>
<ul class="plain measure">
<li><strong>Statistics:</strong> there is no automatic deletion. I keep them to compare use over time, until they are no longer useful or the project ends.</li>
<li><strong>Server logs:</strong> rotated automatically and deleted within about three months.</li>
<li><strong>Email:</strong> for as long as I need it to deal with your request and keep a record of it.</li>
<li><strong>Backups:</strong> old copies are not removed automatically, so deleted data can remain in an encrypted backup until I clear old backups out.</li>
<li>Cloudflare, Google and CrowdSec keep their own records for the periods in their policies.</li>
</ul>
</section>

<section aria-labelledby="rights">
<h2 id="rights">Your rights</h2>
<p class="measure">You can ask for access to your data, have it corrected or erased, restrict or object to its use (including anything based on legitimate interests), and receive data you gave me in a portable form. Some rights apply only in certain cases. Email <a href="mailto:hello@hub13.xyz">hello@hub13.xyz</a>.</p>
<p class="measure">You can also complain to the Information Commissioner&rsquo;s Office: <a href="https://ico.org.uk/make-a-complaint/">ico.org.uk/make-a-complaint</a>.</p>
</section>
</div>"""

write("privacy/index.html", page("/privacy/", TITLE, DESC, body, crumb="Privacy"))
