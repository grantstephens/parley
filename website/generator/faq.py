from common import *

TITLE = "Parley FAQ: cost, privacy, readiness and limits"
DESC = "Answers about Parley: what it costs, whether it is ready, how it handles privacy and bounces, how it differs from groups.io, and what it cannot do."

# (id, question, answer html, answer plain for JSON-LD)
QA = [
    ("what-is-it", "What is Parley?",
     "Parley is a self-hosted discussion mailing list for small groups. Members email one address and everyone subscribed receives the message. Replies go back to the group, and a web archive keeps the history. It is a single Go program with a SQLite database, and an email provider (Resend) carries the mail.",
     None),
    ("is-it-ready", "Is it ready to use?",
     "Not yet for anything you cannot afford to lose. Parley is at version 0.6. Everything planned for version 1 is built and tested against simulated mail, including the mail pipeline, joining, sign-in, admin, moderation, digests and the archive, but Parley has not yet carried a real group&rsquo;s mail through real inboxes. Run it on a test list first, with a few members who will tell you what is wrong. The repository has a <a href=\"%s/blob/main/docs/LIVE-RUN.md\" rel=\"noopener\">live-run checklist</a> for exactly that." % REPO,
     "Not yet for anything you cannot afford to lose. Parley is at version 0.6. Everything planned for version 1 is built and tested against simulated mail, but Parley has not yet carried a real group's mail through real inboxes. Run it on a test list first, with a few members who will tell you what is wrong."),
    ("cost", "What does it cost?",
     "The software is free and open source. You pay for a small server and for the email provider, unless you have us run it for you. Each member who receives a post is one email sent, so a post to 80 members is 80 emails, and digests are one email per member per period. Posts received and system emails (sign-in links, confirmations) count too. As of December 2026 Resend&rsquo;s free plan allows 3,000 emails a month but no more than 100 a day, which a busy day on a lively list can hit, and its Pro plan is $20 a month for 50,000 emails. Registered nonprofits can apply to Resend for 50% off paid plans. Our <a href=\"/pricing/#volume\">pricing page</a> works through examples.",
     "The software is free and open source. You pay for a small server and for the email provider, unless you have us run it for you. Each member who receives a post is one email sent, so a post to 80 members is 80 emails, and digests are one email per member per period. Posts received and system emails (sign-in links, confirmations) count too. As of December 2026 Resend's free plan allows 3,000 emails a month but no more than 100 a day, which a busy day on a lively list can hit, and its Pro plan is $20 a month for 50,000 emails. Registered nonprofits can apply to Resend for 50% off paid plans."),
    ("hosting", "Can you run it for me, and what does that cost?",
     "Yes. We can run Parley for your group, with setup, backups, updates, email sending and email support included, and no setup fee. The price follows how much email your group sends, not how many members it has: we take what Resend charges for your volume and add a small fee for running it. Yearly billing includes your group&rsquo;s domain name. See <a href=\"/pricing/\">hosting and pricing</a> or email <a href=\"mailto:hello@hub13.xyz\">hello@hub13.xyz</a> for a quote.",
     "Yes. We can run Parley for your group, with setup, backups, updates, email sending and email support included, and no setup fee. The price follows how much email your group sends, not how many members it has: we take what Resend charges for your volume and add a small fee for running it. Yearly billing includes your group's domain name. Email hello@hub13.xyz for a quote."),
    ("mail-server", "Do I need to run a mail server?",
     "No. Parley uses Resend to receive and send mail, so you never configure or defend a mail server. You do point your list domain&rsquo;s DNS at Resend, and Parley&rsquo;s admin has a check that reads your DNS and asks Resend about your key, domain and webhook, and tells you what is missing.",
     "No. Parley uses Resend to receive and send mail, so you never configure or defend a mail server. You do point your list domain's DNS at Resend, and Parley's admin has a check that reads your DNS and asks Resend about your key, domain and webhook, and tells you what is missing."),
    ("other-providers", "Can I use a different email provider?",
     "Not yet. Resend is the only supported provider today. The core of Parley does not depend on any provider, and another could be added, but there is nothing planned to promise.",
     "Not yet. Resend is the only supported provider today. The core of Parley does not depend on any provider, and another could be added."),
    ("who-for", "Who is it for, and who is it not for?",
     "Small groups that talk by email: clubs, societies, residents&rsquo; associations and volunteer groups, with tens to a few hundred members and a few posts a day. It is not for newsletters or campaigns, very large lists, or groups that want shared files, calendars, chat or a wiki. See <a href=\"/who-its-for/\">who Parley is for</a>.",
     "Small groups that talk by email: clubs, societies, residents' associations and volunteer groups, with tens to a few hundred members and a few posts a day. It is not for newsletters or campaigns, very large lists, or groups that want shared files, calendars, chat or a wiki."),
    ("groups-io", "How is it different from groups.io or Google Groups?",
     "Those are hosted services run by someone else. Parley is software you run yourself, so you own the member list and the archive and decide the rules. The trade is that you do the setup and the upkeep, and Parley has far fewer features: it does the discussion list and nothing else.",
     "Those are hosted services run by someone else. Parley is software you run yourself, so you own the member list and the archive and decide the rules. The trade is that you do the setup and the upkeep, and Parley has far fewer features."),
    ("mailman", "How is it different from Mailman?",
     "Mailman is long-established list software you run yourself, and it needs to be connected to a mail server you configure. Parley hands the mail to an email provider instead, which removes that work, and is smaller and more opinionated about privacy and moderation. Mailman does much more if you need it.",
     "Mailman is long-established list software you run yourself, and it needs to be connected to a mail server you configure. Parley hands the mail to an email provider instead, which removes that work, and is smaller and more opinionated about privacy and moderation."),
    ("privacy", "Are members&rsquo; email addresses private?",
     "By default, yes. Posts show the sender&rsquo;s name, not their address, unless that member chose to show it. Outgoing mail is sent as &ldquo;Name via List&rdquo; with replies going to the list. Organisers and moderators can always see addresses in the admin. Remote images are blocked and the archive is members-only until you change them.",
     "By default, yes. Posts show the sender's name, not their address, unless that member chose to show it. Outgoing mail is sent as \"Name via List\" with replies going to the list. Organisers and moderators can always see addresses in the admin. Remote images are blocked and the archive is members-only until you change them."),
    ("gdpr", "Is it GDPR-friendly?",
     "It gives you the tools: a privacy notice before public sign-ups, a record of when and how each person consented, a download of a person&rsquo;s profile, consent records and posts, and erasure on request. Whether your group&rsquo;s use of them satisfies the law is your call, and nothing here is legal advice.",
     "It gives you the tools: a privacy notice before public sign-ups, a record of when and how each person consented, a download of a person's profile, consent records and posts, and erasure on request. Whether your group's use of them satisfies the law is your call, and nothing here is legal advice."),
    ("spam", "What happens to spam and forged posts?",
     "Parley checks the provider&rsquo;s verdict on whether a message really came from its claimed sender, and only relays posts from members who pass. A post from a member whose sender cannot be verified is held in a queue for a moderator, not bounced, so a forged sender never receives a bounce they did not ask for. Posts from non-members are discarded by default, or held if you choose that. Moderators can approve, reject, or block a verified sender, and are told at most once an hour.",
     "Parley checks the provider's verdict on whether a message really came from its claimed sender, and only relays posts from members who pass. A post from a member whose sender cannot be verified is held in a queue for a moderator, not bounced. Posts from non-members are discarded by default, or held if you choose that. Moderators can approve, reject, or block a verified sender, and are told at most once an hour."),
    ("bounces", "What about bounces and unsubscribes?",
     "Addresses that hard-bounce or mark a message as spam are suppressed automatically so they stop affecting your sending. Every message carries a signed unsubscribe link, and the one-click unsubscribe in mail apps works too.",
     "Addresses that hard-bounce or mark a message as spam are suppressed automatically so they stop affecting your sending. Every message carries a signed unsubscribe link, and the one-click unsubscribe in mail apps works too."),
    ("javascript", "Does it need JavaScript?",
     "No. Parley&rsquo;s pages are server-rendered and it sends a strict content security policy with no fonts or third-party requests, and nothing needs JavaScript to work. There are two optional exceptions: a small script of Parley&rsquo;s own on the sign-in pages and My account, which passkeys and security keys need (the emailed sign-in link and an authenticator app work without it), and a privacy-friendly analytics script of your choosing, which you can add in the admin.",
     "No. Parley's pages are server-rendered and it sends a strict content security policy with no fonts or third-party requests, and nothing needs JavaScript to work. There are two optional exceptions: a small script of Parley's own on the sign-in pages and My account, which passkeys and security keys need (the emailed sign-in link and an authenticator app work without it), and a privacy-friendly analytics script of your choosing, which you can add in the admin."),
    ("branding", "Can I brand it as my group&rsquo;s?",
     "Yes. Owners can upload a logo (shown at the top of every page), a favicon, pick a brand colour (the whole palette, dark mode included, is built from it), choose corner style and typeface, and edit the homepage wording. Dark mode follows each visitor&rsquo;s device, and they can switch it themselves. A small &ldquo;Powered by parley&rdquo; mark stays in the footer.",
     "Yes. Owners can upload a logo (shown at the top of every page), a favicon, pick a brand colour (the whole palette, dark mode included, is built from it), choose corner style and typeface, and edit the homepage wording. Dark mode follows each visitor's device, and they can switch it themselves. A small Powered by parley mark stays in the footer."),
    ("licence", "What is the licence?",
     "AGPL-3.0. You can run it, study it and change it. If you change it and run your modified version as a service, the licence asks you to offer your users the source of that version. Running it unmodified carries no such requirement. This is a plain reading, not legal advice.",
     "AGPL-3.0. You can run it, study it and change it. If you change it and run your modified version as a service, the licence asks you to offer your users the source of that version. Running it unmodified carries no such requirement."),
    ("backup", "How do I back it up?",
     "Everything is in one SQLite database. The Docker image makes a checked copy of it every day, and <code>parley backup</code> makes one on demand; copy those somewhere off the machine, and keep a copy of your link key. See <a href=\"/self-hosting/#operate\">backups, upgrades and costs</a>.",
     "Everything is in one SQLite database. The Docker image makes a checked copy of it every day, and parley backup makes one on demand; copy those somewhere off the machine, and keep a copy of your link key."),
]


def plain(q):
    import re, html as h
    return h.unescape(re.sub("<[^>]+>", "", q))


items = []
for qid, q, a, p in QA:
    items.append('<details id="%s"><summary>%s</summary><p>%s</p></details>' % (qid, q, a))

body = """
<div class="wrap">
<p class="crumbs"><a href="/">Parley</a> / FAQ</p>
<div class="page-head">
<h1>Frequently asked questions</h1>
<p class="lede">Straight answers, including the awkward ones about how ready Parley is.</p>
</div>
<div class="measure">
%s
</div>
<div class="cta">
<h2>Another question?</h2>
<p>Open an issue on GitHub and it may end up on this page.</p>
<div class="actions"><a class="btn btn-primary" href="%s/issues" rel="noopener">Ask on GitHub</a><a class="btn" href="/self-hosting/">Self-hosting guide</a></div>
</div>
</div>
""" % ("\n".join(items), REPO)

faqld = {
    "@context": "https://schema.org",
    "@type": "FAQPage",
    "mainEntity": [
        {"@type": "Question", "name": plain(q), "acceptedAnswer": {"@type": "Answer", "text": (p if p else plain(a))}}
        for qid, q, a, p in QA
    ],
}

write("faq/index.html", page("/faq/", TITLE, DESC, body, [faqld], crumb="FAQ"))
