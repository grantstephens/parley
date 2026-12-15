from common import *

TITLE = "Self-host Parley: setup guide for Docker and Resend"
DESC = "Run your own Parley mailing list: what you need, how to set up Resend and DNS, a Docker command, the first list, the sign-up form, backups and costs."

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / Self-hosting</p>
<div class="page-head">
<h1>Self-hosting Parley</h1>
<p class="lede">From an empty server to a working list. You will need an hour or two, a domain, and someone comfortable running a Docker container.</p>
</div>

<div class="callout warn measure">
<p><strong>Version 0.7.</strong> Parley has not yet carried a real group&rsquo;s mail. Start with a test list and a few friendly members. The repository has a <a href="%(repo)s/blob/main/docs/LIVE-RUN.md" rel="noopener">live-run checklist</a> for that first trial.</p>
</div>

<p class="measure">Would rather not run a server? <a href="/pricing/">We can run it for you</a>.</p>

<nav class="toc" aria-label="On this page"><strong>On this page</strong>
<ul>
<li><a href="#need">What you need</a></li>
<li><a href="#resend">1. Set up Resend</a></li>
<li><a href="#run">2. Run Parley</a></li>
<li><a href="#proxy">3. Put it behind HTTPS</a></li>
<li><a href="#first-list">4. Sign in</a></li>
<li><a href="#configure">5. Configure it in the admin</a></li>
<li><a href="#signup-form">Add a sign-up form to your website</a></li>
<li><a href="#config">Configuration reference</a></li>
<li><a href="#cloudflare">Behind Cloudflare</a></li>
<li><a href="#operate">Backups, upgrades and costs</a></li>
</ul></nav>

<section aria-labelledby="need">
<h2 id="need">What you need</h2>
<ul class="plain measure">
<li><strong>A small server</strong> that can run Docker: a cheap virtual server or a machine at home. Parley is one small program with a SQLite file, so it needs very little.</li>
<li><strong>A domain you control</strong>, ideally a subdomain such as <code>lists.example.org</code> for both the web pages and the list addresses.</li>
<li><strong>A <a href="https://resend.com" rel="noopener">Resend</a> account.</strong> Resend sends and receives the mail, so you do not run a mail server. Parley currently supports Resend only.</li>
<li><strong>An HTTPS reverse proxy</strong> in front of Parley, such as Caddy, nginx, Traefik or Cloudflare. Parley does not terminate TLS itself.</li>
</ul>
<p class="measure">Run <strong>one</strong> Parley instance. The rate limiter and delivery loop live inside the process, so it is not designed to be scaled to several copies.</p>
</section>

<section aria-labelledby="resend">
<h2 id="resend">1. Set up Resend</h2>
<p class="measure">Parley sends and receives all its mail through <a href="https://resend.com" rel="noopener">Resend</a>. You need four things from it: a verified domain, receiving switched on for that domain, an API key, and a webhook. Make a Resend account first (the free plan is fine for a trial; see <a href="#operate">costs</a>), then follow these in order.</p>

<h3>1. Add and verify your domain</h3>
<ol class="plain measure">
<li>In Resend open <a href="https://resend.com/domains" rel="noopener">Domains</a> and choose <em>Add Domain</em>.</li>
<li>Enter the host of your public address, such as <code>lists.example.org</code>. Parley&rsquo;s list address starts as <code>list@</code> followed by that host, and Resend can only send as a domain you have verified there. (You can change the list address later under <em>Settings</em>, but its domain must also be verified in Resend.)</li>
<li>Choose a region. Any works; pick the one nearest your members.</li>
<li>Resend now shows DNS records. Add every one of them at the company that hosts your DNS, then wait for the domain to show as <em>Verified</em>. That can take a few minutes or longer.</li>
</ol>

<h3>2. Turn on receiving</h3>
<ol class="plain measure">
<li>Open the domain&rsquo;s page in Resend and switch on <em>Receiving</em>. A dialog shows one more DNS record: an <code>MX</code> record.</li>
<li>Add it at your DNS host. Mail sent to your list address now goes to Resend.</li>
<li>If that name already has MX records because it has real mailboxes, do not add Resend&rsquo;s alongside them: Resend only receives mail when its MX record has the lowest priority number, and it would take over your mailboxes. Use a subdomain for the list (<code>lists.example.org</code>) instead of your main domain.</li>
</ol>

<h3>3. Create an API key</h3>
<ol class="plain measure">
<li>Open <a href="https://resend.com/api-keys" rel="noopener">API Keys</a> and choose <em>Create API Key</em>.</li>
<li>Name it (&ldquo;Parley&rdquo;) and set the permission to <strong>Full access</strong>. Parley reads the mail Resend receives as well as sending, and a Sending-access key is only allowed to send.</li>
<li>Copy the key now: it starts <code>re_</code> and is only shown once. This is your <code>RESEND_API_KEY</code>.</li>
</ol>

<h3>4. Create the webhook</h3>
<ol class="plain measure">
<li>Open <a href="https://resend.com/webhooks" rel="noopener">Webhooks</a> and choose <em>Add Webhook</em>.</li>
<li>For the endpoint enter <code>https://lists.example.org/webhooks/resend</code> (your public address plus <code>/webhooks/resend</code>).</li>
<li>Select these events: <code>email.received</code>, <code>email.sent</code>, <code>email.delivered</code>, <code>email.bounced</code> and <code>email.complained</code>, then save.</li>
<li>Open the webhook you just made and copy its <em>Signing secret</em>. It starts <code>whsec_</code>. This is your <code>RESEND_WEBHOOK_SECRET</code>.</li>
</ol>
<p class="measure">The webhook will report failures until Parley is running in the next step; that is fine, Resend retries.</p>
</section>

<section aria-labelledby="run">
<h2 id="run">2. Run Parley</h2>
<p class="measure">Generate a key that signs the links in your members&rsquo; inboxes. Keep it safe: changing it later breaks every link already sent.</p>
<pre><code>openssl rand -base64 32</code></pre>
<p class="measure">Put your settings in a file called <code>parley.env</code>, with no quotes around the values:</p>
<pre><code>PARLEY_BASE_URL=https://lists.example.org
RESEND_API_KEY=re_...
RESEND_WEBHOOK_SECRET=whsec_...
PARLEY_LINK_KEY=the-base64-value-from-above
PARLEY_TRUST_PROXY_HEADER=X-Forwarded-For
PARLEY_OWNER_EMAIL=you@example.org</code></pre>
<p class="measure">Where each value comes from:</p>
<div class="table-wrap">
<table>
<thead><tr><th scope="col">Setting</th><th scope="col">Where to get it</th></tr></thead>
<tbody>
<tr><td><code>PARLEY_BASE_URL</code></td><td>The public HTTPS address you will give people. Its host is the domain you added in Resend (step 1).</td></tr>
<tr><td><code>RESEND_API_KEY</code></td><td>The key you created under API Keys in Resend (step 1.3).</td></tr>
<tr><td><code>RESEND_WEBHOOK_SECRET</code></td><td>The signing secret on your webhook&rsquo;s page in Resend (step 1.4).</td></tr>
<tr><td><code>PARLEY_LINK_KEY</code></td><td>The value you generated with <code>openssl</code> above. Parley makes up its own; nothing to look up.</td></tr>
<tr><td><code>PARLEY_OWNER_EMAIL</code></td><td>Your own email address, the one you will sign in with.</td></tr>
<tr><td><code>PARLEY_TRUST_PROXY_HEADER</code></td><td>The header your reverse proxy sets to the visitor&rsquo;s address (explained below).</td></tr>
</tbody>
</table>
</div>
<p class="measure"><code>PARLEY_OWNER_EMAIL</code> is you. On its first start Parley creates your list and makes that address its owner, so there is no separate setup command. Everything else about the list (its name, subject prefix and address) you set in the admin afterwards.</p>
<p class="measure">The <code>PARLEY_TRUST_PROXY_HEADER</code> line tells Parley to read each visitor&rsquo;s address from the header your reverse proxy sets (Caddy sets <code>X-Forwarded-For</code>). Without it every visitor looks like the proxy, so the hourly limits on sign-up and sign-in links become one limit for the whole site, and a handful of requests can lock everyone out. Parley uses the last address in the header, so have exactly one proxy in front of it.</p>
<p class="measure">Run the published image. Pin a version rather than using <code>latest</code>, so an upgrade is something you choose:</p>
<pre><code>docker run -d --name parley --restart unless-stopped \\
  -p 127.0.0.1:8080:8080 \\
  -v parley-data:/data \\
  --env-file parley.env \\
  ghcr.io/grantstephens/parley:0.7.0</code></pre>
<p class="measure">The image is built for <code>amd64</code> and <code>arm64</code> and published to GitHub Container Registry for each release (see the <a href="%(repo)s/releases" rel="noopener">releases</a>). It runs as an unprivileged user in a minimal base image with no shell, keeps the database in <code>/data</code>, and checks its own health. <code>-p 127.0.0.1:8080:8080</code> exposes it only to the machine, so your reverse proxy is the one way in.</p>
<p class="measure">Prefer to build it yourself? Clone <a href="%(repo)s" rel="noopener">the repository</a> and run <code>docker build -t parley:local .</code>, then use <code>parley:local</code> in place of the image name.</p>
<p class="measure">Check it is alive: <code>curl -i http://127.0.0.1:8080/healthz</code> should return <code>200 OK</code>. The repository also has a <a href="%(repo)s/blob/main/deploy/compose.example.yml" rel="noopener">Docker Compose example</a> with a hardened setup for Portainer or <code>docker compose</code>.</p>
</section>

<section aria-labelledby="proxy">
<h2 id="proxy">3. Put it behind HTTPS</h2>
<p class="measure">Point your domain&rsquo;s web address at the server and have a reverse proxy serve HTTPS to Parley on port 8080. With Caddy that is two lines:</p>
<pre><code>lists.example.org {
    reverse_proxy 127.0.0.1:8080
}</code></pre>
<p class="measure">Parley uses <code>PARLEY_BASE_URL</code> to build every link it emails, so it must be the public HTTPS address people will see.</p>
</section>

<section aria-labelledby="first-list">
<h2 id="first-list">4. Sign in</h2>
<p class="measure">Parley has already created your list. For now it is called &ldquo;Parley&rdquo;, its address is <code>list@lists.example.org</code> (from your public address), and joining is invite-only. Open <code>https://lists.example.org/signin</code>, enter your owner address and follow the emailed link. If the email arrives, sending works. Then open <em>Email setup</em> in the admin: it checks your DNS and asks Resend whether the key works, the domain is verified and receiving, and the webhook has been called, and says what to fix.</p>
<p class="measure">The <em>Members</em> page then lists what is left to do: give the list its own name and <em>subject prefix</em> (the word in square brackets at the front of every subject, such as <code>[allotment list]</code>), check the list address, all under <em>Settings</em>, and add your own name under <em>My account</em> so your posts do not show as &ldquo;A member&rdquo;. If you started without <code>PARLEY_OWNER_EMAIL</code>, add yourself from the command line:</p>
<pre><code>docker exec parley /parley member add parley you@example.org --role owner --name "Your Name"</code></pre>
</section>

<section aria-labelledby="configure">
<h2 id="configure">5. Configure it in the admin</h2>
<ol class="plain measure">
<li><strong>Settings:</strong> write the privacy notice, choose how people join (invite-only is the safe start), and set who can post and what happens to posts from non-members (they are discarded by default; you can hold them for a moderator instead). The same page holds the look of the whole site: your brand colour, logo and favicon, and the homepage wording.</li>
<li><strong>Email setup:</strong> the check reads your DNS and asks Resend whether your API key works, your domain is verified and receiving, and the webhook has been called. It tells you what is missing. Fix anything it flags.</li>
<li><strong>Members and Import:</strong> add people yourself, or import a CSV (the page has an example file to start from) and have each person confirm.</li>
<li><strong>Send a test post</strong> from a member address to your list address and watch it arrive.</li>
</ol>
<p class="measure">A command line remains for scripting and for when you cannot sign in: <code>parley list set</code>, <code>parley member add</code> and friends. The <a href="%(repo)s#running-a-list" rel="noopener">README</a> lists them all.</p>
</section>

<section aria-labelledby="signup-form">
<h2 id="signup-form">Add a sign-up form to your website</h2>
<p class="measure">Paste this into any static page. It works without JavaScript. The <code>website</code> field is a honeypot that real visitors never fill in, so keep it hidden.</p>
<pre><code>&lt;form method="post" action="https://lists.example.org/lists/parley/subscribe"&gt;
  &lt;label&gt;Email &lt;input type="email" name="email" required&gt;&lt;/label&gt;
  &lt;label&gt;Name (optional) &lt;input type="text" name="name"&gt;&lt;/label&gt;
  &lt;label&gt;&lt;input type="checkbox" name="consent" value="1" required&gt;
    I agree to receive this list's email and have read how my address is used.&lt;/label&gt;
  &lt;input type="text" name="website" tabindex="-1" autocomplete="off" hidden&gt;
  &lt;button type="submit"&gt;Join&lt;/button&gt;
&lt;/form&gt;</code></pre>
<p class="measure">The visitor lands on a &ldquo;check your email&rdquo; page, whether or not the address is already a member, and nothing is stored until they confirm. The list must be set to open or approval joining, and needs a privacy notice.</p>
</section>

<section aria-labelledby="config">
<h2 id="config">Configuration reference</h2>
<p class="measure">Everything is an environment variable.</p>
<div class="table-wrap">
<table>
<thead><tr><th scope="col">Variable</th><th scope="col">Meaning</th></tr></thead>
<tbody>
<tr><td><code>PARLEY_BASE_URL</code></td><td>Public HTTPS address of the service. Required.</td></tr>
<tr><td><code>RESEND_API_KEY</code></td><td>Your Resend API key. Required.</td></tr>
<tr><td><code>RESEND_WEBHOOK_SECRET</code></td><td>The <code>whsec_&hellip;</code> signing secret of your Resend webhook. Required.</td></tr>
<tr><td><code>PARLEY_LINK_KEY</code></td><td>Signs the unsubscribe, manage and confirm links. Base64, at least 32 bytes. Required. Keep it.</td></tr>
<tr><td><code>PARLEY_LINK_KEY_PREVIOUS</code></td><td>The old key while rotating. It verifies old links but never signs new ones.</td></tr>
<tr><td><code>PARLEY_TRUST_PROXY_HEADER</code></td><td>The header your one trusted proxy sets to the visitor&rsquo;s address, such as <code>X-Forwarded-For</code> (Caddy) or <code>CF-Connecting-IP</code> (Cloudflare). Without it every visitor looks like the proxy, and the per-visitor limits on sign-up and sign-in links become one limit for the whole site. The server warns at start when it is missing.</td></tr>
<tr><td><code>PARLEY_TURNSTILE_SECRET</code></td><td>Optional. The secret key of a Cloudflare Turnstile widget. When set, the public sign-up form is refused unless it carries a token Cloudflare accepts, which stops bots filling it with other people&rsquo;s addresses.</td></tr>
<tr><td><code>PARLEY_TURNSTILE_SITEKEY</code></td><td>Optional. The widget&rsquo;s public site key, used only to fill in the copy-paste form in the admin.</td></tr>
<tr><td><code>*_FILE</code> variants</td><td><code>RESEND_API_KEY_FILE</code>, <code>RESEND_WEBHOOK_SECRET_FILE</code>, <code>PARLEY_LINK_KEY_FILE</code>, <code>PARLEY_LINK_KEY_PREVIOUS_FILE</code> and <code>PARLEY_TURNSTILE_SECRET_FILE</code> read the secret from a file, for Docker secrets.</td></tr>
<tr><td><code>PARLEY_DB</code></td><td>SQLite path. <code>/data/parley.db</code> in the image.</td></tr>
<tr><td><code>PARLEY_ADDR</code></td><td>Listen address. <code>0.0.0.0:8080</code> in the image.</td></tr>
<tr><td><code>PARLEY_OWNER_EMAIL</code></td><td>Who owns the first list. On first start, when there is no list yet, Parley creates one (called &ldquo;Parley&rdquo;, at <code>list@</code> plus the host of <code>PARLEY_BASE_URL</code>) and makes this address its owner. Recommended. The list&rsquo;s name, subject prefix and address are edited under Settings.</td></tr>
<tr><td><code>PARLEY_ACCENT</code></td><td>Optional default colour for buttons and highlights, like <code>#c8402a</code>. A colour saved in the admin wins.</td></tr>
<tr><td><code>PARLEY_BACKUP_DIR</code></td><td>Where the server keeps a daily, checked backup of the database. <code>/data/backups</code> in the image; set it empty to turn the daily backup off.</td></tr>
<tr><td><code>PARLEY_BACKUP_KEEP</code></td><td>How many daily backups to keep. Default 14.</td></tr>
</tbody>
</table>
</div>
<p class="measure">Never commit keys to a repository. Keep real values in your environment or in Docker secrets.</p>
</section>

<section aria-labelledby="cloudflare">
<h2 id="cloudflare">Behind Cloudflare</h2>
<p class="measure">If Cloudflare sits in front of your server:</p>
<ul class="plain measure">
<li>Exempt <code>POST /webhooks/resend</code> and <code>POST /u/*</code> from bot protection and managed challenges. Mail providers and mail clients cannot solve a challenge.</li>
<li>Bypass the cache for <code>/c/</code>, <code>/u/</code>, <code>/m/</code>, <code>/r/</code>, <code>/a/</code>, <code>/signin</code>, <code>/me</code>, <code>/admin</code> and <code>/lists/</code>.</li>
<li>Turn off Email Address Obfuscation and Rocket Loader for the host.</li>
<li>Set <code>PARLEY_TRUST_PROXY_HEADER=CF-Connecting-IP</code>, and make sure the container is reachable only through Cloudflare or your proxy.</li>
</ul>
</section>

<section aria-labelledby="operate">
<h2 id="operate">Backups, upgrades and costs</h2>
<h3>Backups</h3>
<p class="measure">Everything lives in one SQLite database. The image makes a checked copy of it every day in <code>/data/backups</code> and keeps the newest 14 (<code>PARLEY_BACKUP_DIR</code> and <code>PARLEY_BACKUP_KEEP</code> change that), and <code>docker exec parley /parley backup</code> makes one on demand. Those copies sit on the same disk as the database, so copy them somewhere else as well: rsync, rclone or your host&rsquo;s snapshots. Keep <code>PARLEY_LINK_KEY</code> somewhere safe too; it is not in the database. Backups cannot be edited, so if you erase a member, tell people how long backups are kept.</p>
<p class="measure">To restore, stop Parley, move the current <code>parley.db</code> and its <code>-wal</code> and <code>-shm</code> files aside, put the backup in place as <code>parley.db</code>, and start it again. The <a href="%(repo)s/blob/main/docs/OPERATIONS.md" rel="noopener">operations guide</a> has the exact steps, and covers logs, rotating keys and what to check when mail stops.</p>
<h3>Upgrading</h3>
<p class="measure">To move to a newer release, back up the database, pull the new image, then stop and recreate the container with the new version tag. If the new release changes the database, Parley upgrades it on start and keeps a copy of it as it was beside it (<code>parley.db.before-upgrade-from-v3.bak</code>, for example); each step either completes or leaves the database as it was. A database made by a newer Parley than the one you run is refused rather than half-used. The <a href="%(repo)s/blob/main/CHANGELOG.md" rel="noopener">changelog</a> says when a release needs more than a restart.</p>
<h3>Costs</h3>
<p class="measure">Parley is free software. You pay for the server (small) and for the email provider. Every member who receives a post is one email sent, so a post to 80 members is 80 emails, and digests send one per member per period. Posts received and system emails such as sign-in links and confirmations count too. As of December 2026 Resend&rsquo;s free plan allows 3,000 emails a month but no more than 100 a day, which a busy day on a lively list can hit, and its Pro plan is $20 a month for 50,000 emails. Registered nonprofits can apply to Resend for <a href="https://resend.com/nonprofits" rel="noopener">50%% off its paid plans</a>. The <a href="/pricing/#volume">pricing page</a> works through examples, and <a href="https://resend.com/pricing" rel="noopener">resend.com/pricing</a> has the current figures.</p>
</section>

<div class="cta">
<h2>Stuck?</h2>
<p>Check the FAQ, or open an issue on GitHub with what you tried.</p>
<div class="actions"><a class="btn btn-primary" href="/faq/">Read the FAQ</a><a class="btn" href="%(repo)s/issues" rel="noopener">Open an issue</a></div>
</div>
</div>
""" % dict(repo=REPO)

write("self-hosting/index.html", page("/self-hosting/", TITLE, DESC, body, crumb="Self-hosting"))
