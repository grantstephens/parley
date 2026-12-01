# Parley site design: look, feel and page shapes

Status: draft for the owner's approval. Decided in a visual session on 1 Dec 2026 (three directions shown, the owner chose "Noticeboard", then asked for a calmer admin). Applies to every page Parley serves: public join/confirm/unsubscribe/manage pages (M2a), the admin UI and member area (M2b, M3), the archive (M4). It does not cover email bodies, which stay plain text.

## Intent and why

Parley is for small non-profit groups: allotment societies, clubs, tenants' associations. Most people who see its pages arrive from an email link, on a phone, for about ten seconds, and must find one button. The people who live in it (organisers, moderators) need a dense, quiet admin that does not shout. The owner wants **one coherent look across all of it**, set once so the later screens are not redesigned, and chose a warm, friendly, community feel over a neutral utility or letterpress look.

## Goals

1. One recognisable look on public pages, admin, member area and archive.
2. The public pages are warm and obvious; the admin is the same look, quieter.
3. Accessible by default: WCAG 2.2 AA contrast, visible keyboard focus, usable at 320 px wide and at 200% zoom, no information carried by colour alone.
4. Works under the strict CSP (`default-src 'none'; style-src 'self'`): no web fonts, no inline styles, no external assets, no JavaScript on public pages.
5. The look lives in design tokens (CSS custom properties) in one stylesheet, so the later Preact app reuses it unchanged and a restyle is a one-file change.

## Non-goals

Per-list theming beyond the list's name (see calls), dark mode (tokens make it possible later), a logo or brand mark for Parley itself, icons beyond plain text and CSS shapes, animation, localisation, email HTML templates.

## Anti-goals

A look that needs JavaScript or a build step to render the public pages. Colour as the only signal (every status pill also has words). Several loud buttons on one screen. Decorative elements that cost the admin density. Anything that makes the confirm or unsubscribe button hard to find.

## Approaches considered

- **A. Quiet paper:** warm off-white, serif headings, muted green. Calm and trustworthy, but old-fashioned and the least natural fit for a data-heavy admin.
- **B. Plain utility:** white, system sans, one blue. Scales to admin most easily, but gives the product no personality, which the owner did not want.
- **C. Noticeboard (chosen):** cream, rounded system type, ink-navy, coral and yellow, pill shapes. Friendly and community-feeling. Its risk is being loud in dense screens, handled by the "calm rule" below, which the owner asked for after seeing the admin mockup ("the approve button is too big", "a little busy").
- **Implementation, inside C:** *chosen* one hand-written `site.css` of custom properties and a handful of components, embedded in the binary. Rejected: a CSS framework (extra weight, fights the CSP, hard to keep calm), and per-page styling (drift).

## Design

### The calm rule (the main idea)

Colour and weight mean "look here". Screens are plain by default and spend colour only on what needs attention.

- **Public pages:** the single action (Confirm, Unsubscribe, Save) is the one coral button. Nothing else on the page is coral.
- **Admin and archive:** at most one coral button per screen, and only for the primary action of that screen or card (for example "Approve and send" in the moderation queue). Row-level actions are small outlined buttons.
- **Pills mark exceptions only:** waiting for approval, bouncing/not receiving, held, moderator. The ordinary state (member, active) gets no pill. Details such as "weekly digest" are plain grey text.
- **Rows that need attention sort to the top** of any list, then everyone else, quietly.
- No avatars in dense lists.

### Tokens

| Token | Value | Use |
| --- | --- | --- |
| `--paper` | `#fff8ec` | page background |
| `--card` | `#ffffff` | cards, inputs |
| `--ink` | `#1f2a44` | text, borders, nav "on" state (13.5:1 on paper) |
| `--muted` | `#5a6482` | secondary text (5.6:1 on paper, 5.9:1 on white) |
| `--accent` | `#c8402a` | the primary button, white text on it (5.0:1) |
| `--accent-hover` | `#b83a24` | hover and active (5.7:1) |
| `--sun` | `#ffcf5c` | list-name pill, quote bar, "waiting" pill (ink text 9.7:1) |
| `--line` | `#e9e1cf` | row dividers, neutral pill fill |
| `--bad-bg` / `--bad-ink` | `#fbd5cd` / `#9b2c1a` | bouncing, error (5.6:1) |
| `--ok-bg` / `--ok-ink` | `#d4efd9` / `#1d6b33` | confirmation, success (5.4:1) |

The mockup coral `#e8553d` and muted `#6b7592` failed AA (3.6:1 and 4.3:1) and were darkened to the values above; they look nearly identical.

### Type and shape

System stacks only: headings and UI use `ui-rounded, "SF Pro Rounded", system-ui, sans-serif`; the fallback stack is the same minus the rounded face (so non-Apple systems get `system-ui`, which is fine). Body 16 px on public pages and 14 px in dense admin tables; headings 800 weight, one H1 per page (about 24 to 26 px public, 18 to 20 px admin); line height 1.5. Radius: 12 px cards, full pill for buttons, pills and nav. Cards have a 2 px ink border. Spacing in steps of 4 px (4, 8, 12, 16, 24, 32).

### Components

- **Primary button:** coral fill, white bold text, full pill; public pages 44 px tall minimum and full width on phones.
- **Small button:** white, 1.5 px ink border, 12 px text, for row actions (target at least 24 px, per WCAG 2.2).
- **Ghost button:** white with 2 px ink border, for the secondary action beside a primary.
- **Pills:** 11 px bold, full radius; variants neutral, sun (waiting), bad, ok. Always words.
- **Cards:** white, 2 px ink border, 12 px radius; rows inside separated by 1 px `--line`.
- **List-name pill:** the list's name in a `--sun` pill at the top of public pages and the archive. It is the only per-list element.
- **Top bar:** brand pill, then nav pills; the current section is ink-filled with white text. Collapses to a wrapped row on phones (no hamburger, no JavaScript).
- **Quote:** 4 px `--sun` left bar, muted text (archive and moderation previews).
- **Forms:** labels above inputs, inputs on `--card` with 2 px ink border, errors in `--bad-ink` with text and an icon-free "Problem:" prefix, never colour alone.
- **Focus:** a 3 px outline in `--ink` with a 2 px offset on every interactive element, never removed.

### Page shapes

- **Public token pages** (confirm, unsubscribe, manage, check-email, closed, invalid link): one centred card, max 32 rem, on `--paper`; list-name pill, one H1, the address involved, short notice text, one primary button, one line of reassurance underneath ("Not you? Ignore the email and nothing happens."). No nav. Footer: a small "Powered by Parley (AGPL, source)" link, which the licence requires.
- **Admin:** top bar, then one H1 with a quiet count, then cards of rows. Lists: members, moderation queue, settings. Held messages show sender, time, reason pill, a two-line preview in a quote bar, then "Approve and send" (coral), "Reject" and, where relevant, "Always allow" (ghost).
- **Member area and archive:** same top bar with the list name; archive threads are one card of messages (name, date, body, quoted text in a quote bar); search is a single input above the thread list.
- **Errors:** one generic "this link is not valid or has expired" page; never says which of malformed, expired or wrong purpose.

### Voice

Plain, warm, short, British spelling ("organiser", "unsubscribe"), no jargon, no exclamation marks. Say what will happen before the button and what to do if it was not them. Buttons say the action: "Confirm subscription", "Unsubscribe", "Save changes".

## What the builder decides

Selector naming and file structure of `site.css`; exact heading sizes within the ranges; responsive breakpoints (mobile-first, one column below about 40 rem); how the admin table collapses on a phone; copy for every page within the voice above; a print stylesheet; favicon.

## Acceptance

Done when: the stylesheet renders each public page at 320 px, 768 px and desktop without horizontal scroll; every text and control pair meets AA (checked by script against the tokens and by a manual pass); the whole flow works by keyboard alone with focus always visible; zoom to 200% breaks nothing; the CSP reports no violations; the pages render correctly in Gmail's in-app browser, Safari iOS and Firefox; and no page has more than one coral button (a test that fails on a second one).

## Calls I made (the owner has not seen these)

- Accessibility values: AA contrast, the darkened coral and muted tokens, 44 px public targets and 24 px admin targets, visible focus ring.
- The calm rule's specifics: one coral button per screen, "no pill for the ordinary state", attention rows sort first, no avatars.
- No dark mode in v1, but the tokens are built so it can be added with `prefers-color-scheme`.
- Per-list branding is limited to the list's name in the pill. A per-list accent colour is possible later but not now, so a group's own site and these pages will not match colour. The owner did not say whether pages should match an existing site.
- No Parley logo, no icons, no JavaScript on public pages, no hamburger menu.
- Public pages carry a small "Powered by Parley, source" footer link (AGPL section 13 asks for a source offer in the web UI).
- British spelling and the plain voice.
- The M2a pages use this stylesheet from the start, since the design is settled; it replaces the placeholder CSS the M2a design assumed.
