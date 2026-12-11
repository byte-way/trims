/**
 * Help Centre content.
 *
 * Stored as structured blocks rather than JSX for one reason: the search index is
 * generated from the blocks themselves, so anything a visitor can read is
 * findable, and a search hit can never point at text that is not on screen. A
 * hand-maintained "searchText" field beside a JSX body drifts the first time
 * someone edits one and not the other.
 *
 * Every fact here is taken from the code that enforces it, not from the
 * marketing pages. Where /docs and the backend disagree (it says several Pro
 * features are "Business and above", and it lists colon-style API scopes that the
 * token validator rejects), this file follows the backend.
 *
 * Every href points at a route that exists under src/app.
 */

import { whiteLabelEnabled } from "@/ee/flags";

export type HelpBlock =
  | { kind: "p"; text: string }
  | { kind: "steps"; items: string[] }
  | { kind: "bullets"; items: string[] }
  | { kind: "note"; text: string }
  | { kind: "warn"; text: string }
  | { kind: "code"; text: string; label?: string }
  | { kind: "fields"; rows: { name: string; value: string }[] }
  | { kind: "link"; href: string; label: string; external?: boolean };

export type HelpCategoryId =
  | "start"
  | "links"
  | "qr"
  | "domains"
  | "analytics"
  | "plans"
  | "team"
  | "developers"
  | "account"
  | "fixes";

export type HelpArticle = {
  id: string;
  category: HelpCategoryId;
  title: string;
  /** Extra search terms: synonyms and the words people type. */
  keywords: string[];
  blocks: HelpBlock[];
};

export type HelpCategory = {
  id: HelpCategoryId;
  label: string;
  blurb: string;
};

// Client dashboards exist only in builds with the white-label feature (src/ee).
const DASHBOARD_SHARE_BLOCKS: HelpBlock[] = whiteLabelEnabled
  ? [
      { kind: "p", text: "For something more presentable, build a dashboard and share that instead: dashboards can be password protected and embedded." },
      { kind: "link", href: "/dashboards", label: "Open Dashboards" },
    ]
  : [];

export const HELP_CATEGORIES: HelpCategory[] = [
  { id: "start", label: "Getting started", blurb: "Your first link, the basics, and how the app is laid out" },
  { id: "links", label: "Links", blurb: "Aliases, expiry, passwords, targeting, bulk and imports" },
  { id: "qr", label: "QR codes", blurb: "Designing, downloading and tracking QR codes" },
  { id: "domains", label: "Custom domains", blurb: "DNS records, verification and SSL" },
  { id: "analytics", label: "Analytics & reports", blurb: "What is counted, how, for how long, and exports" },
  { id: "plans", label: "Plans & billing", blurb: "Limits, upgrades, invoices, refunds and codes" },
  { id: "team", label: "Team & workspaces", blurb: "Invites, roles and multiple workspaces" },
  { id: "developers", label: "API & webhooks", blurb: "Tokens, scopes, rate limits, events and postbacks" },
  { id: "account", label: "Account & security", blurb: "Sign-in, 2FA, sessions, email and deletion" },
  { id: "fixes", label: "Fix a problem", blurb: "Error messages, and what to do about each one" },
];

// Articles are grouped per category and concatenated at the bottom of this file,
// which keeps each group small enough to read and edit on its own.
const START_ARTICLES: HelpArticle[] = [
  {
    id: "first-link",
    category: "start",
    title: "Create your first short link",
    keywords: ["new link", "shorten", "create", "make a link", "start", "how to"],
    blocks: [
      { kind: "steps", items: [
        "Press N anywhere in the app, or click New Link in the top bar.",
        "Paste the destination URL. The long link you want people to land on.",
        "Optionally set a custom back-half (the part after the slash) and a title so you recognise it later.",
        "Click Create Link. The short URL appears straight away and is copied to your clipboard.",
      ] },
      { kind: "p", text: "The link works the instant it is created. There is nothing to publish or activate." },
      { kind: "link", href: "/links", label: "Go to Links" },
    ],
  },
  {
    id: "where-is-my-link",
    category: "start",
    title: "Where did my new link go?",
    keywords: ["cant find", "missing link", "lost", "after creating", "list"],
    blocks: [
      { kind: "p", text: "Every link you create is listed on the Links page, newest first. The create panel also shows the finished short URL with a copy button before you close it." },
      { kind: "bullets", items: [
        "Search the Links page by slug, title or destination URL.",
        "Press Cmd/Ctrl + K and type any part of the link. The command palette searches your links too.",
        "If you used a custom domain, the link lives on that domain, so it will not start with trims.app.",
      ] },
      { kind: "link", href: "/links", label: "Open Links" },
    ],
  },
  {
    id: "keyboard-shortcuts",
    category: "start",
    title: "Keyboard shortcuts",
    keywords: ["hotkeys", "shortcut", "cmd k", "ctrl k", "keys"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Cmd/Ctrl + K", value: "Open the command palette (search pages and links)" },
        { name: "N", value: "New link" },
        { name: "Q", value: "QR codes" },
        { name: "/", value: "Search this page, or everything when the page has no search box" },
        { name: "F", value: "Search everything (command palette)" },
        { name: "G then D / L / A / C / Q / S / T", value: "Go to Dashboard, Links, Analytics, Campaigns, QR Codes, Settings, Team" },
        { name: "?", value: "Show the shortcuts guide" },
      ] },
      { kind: "note", text: "Single-key shortcuts are ignored while you are typing in a field or while a dialog is open." },
    ],
  },
  {
    id: "glossary",
    category: "start",
    title: "Glossary: slug, alias, short code, destination",
    keywords: ["terms", "meaning", "slug", "alias", "short code", "back-half", "definition"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Destination URL", value: "The long URL people end up on." },
        { name: "Alias / back-half / slug", value: "The part after the domain that you choose, e.g. the spring-sale in trims.app/spring-sale." },
        { name: "Short code", value: "A 7-character internal id we generate for every link. Analytics are keyed on it. You can ignore it." },
        { name: "Click", value: "One resolved visit to a short link, including QR scans, after bot filtering." },
        { name: "Unique visitor", value: "A distinct IP address within the period you are looking at." },
        { name: "Dark social", value: "Sharing through DMs and email, which arrives with no referrer and looks like direct traffic." },
      ] },
    ],
  },
  {
    id: "app-tour",
    category: "start",
    title: "What each section of the app is for",
    keywords: ["navigation", "sidebar", "sections", "tour", "overview", "menu"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Links", value: "Everything you have created; edit, tag, archive or delete." },
        { name: "Analytics", value: "Clicks over time, countries, cities, devices, browsers and referrers." },
        { name: "Campaigns", value: "Group links under one campaign with shared UTM parameters." },
        { name: "QR Codes", value: "Design, download and track QR codes." },
        { name: "Reports", value: "Downloadable and scheduled analytics bundles." },
        { name: "Team", value: "Invite people and set what they can do." },
        { name: "Webhooks, API tokens, Workflows", value: "Automation and developer plumbing." },
      ] },
    ],
  },
];

const LINK_ARTICLES: HelpArticle[] = [
  {
    id: "custom-alias-rules",
    category: "links",
    title: "Custom back-half rules (and why one was rejected)",
    keywords: ["alias", "slug", "custom code", "back half", "reserved", "invalid", "characters", "taken"],
    blocks: [
      { kind: "bullets", items: [
        "Length: 3 to 50 characters.",
        "Allowed: letters, numbers, hyphens and underscores. No spaces, dots, slashes or emoji.",
        "Case is preserved but two links cannot differ by case alone on the same domain.",
        "Each alias is unique per domain, so trims.app/sale and go.yourbrand.com/sale can both exist.",
      ] },
      { kind: "p", text: "On trims.app a set of words is reserved because the platform already serves a page there, for example login, pricing, docs, settings, links, billing, dashboard, api and admin. Those are only reserved on trims.app: on your own custom domain, any of them is a perfectly good alias." },
      { kind: "note", text: "The create panel checks availability as you type and tells you the exact reason a name cannot be used." },
    ],
  },
  {
    id: "edit-link",
    category: "links",
    title: "Change a link's destination after sharing it",
    keywords: ["edit", "update", "change url", "redirect elsewhere", "wrong link", "fix destination"],
    blocks: [
      { kind: "p", text: "Open the Links page, use the menu on the row and choose Edit. Change the destination and save. The short URL stays exactly the same, so anything already printed or posted keeps working and now points at the new destination." },
      { kind: "p", text: "Changes take effect within a few seconds. Redirects are cached briefly for speed, and saving clears that cache." },
      { kind: "warn", text: "Changing the back-half is different: the old one stops resolving. If the link is already in the wild, edit the destination instead of the alias." },
      { kind: "link", href: "/links", label: "Open Links" },
    ],
  },
  {
    id: "delete-vs-archive",
    category: "links",
    title: "Delete, archive, or leave it alone?",
    keywords: ["delete", "remove", "archive", "hide", "undo", "restore"],
    blocks: [
      { kind: "bullets", items: [
        "Archive keeps the link redirecting and its history intact, but moves it out of your main list. Use it for finished campaigns.",
        "Delete stops the link resolving. Anyone who clicks it lands on a not-found page.",
      ] },
      { kind: "warn", text: "Deleting is not something to do to tidy up a link that is still being shared. Analytics for a deleted link are no longer reachable from the app." },
    ],
  },
  {
    id: "expiry",
    category: "links",
    title: "Expire a link on a date",
    keywords: ["expiry", "expire", "expiration", "end date", "temporary", "410", "sunset"],
    blocks: [
      { kind: "p", text: "Turn on Expire after in the advanced options when creating or editing a link and pick a date. After that moment the link stops redirecting to its destination." },
      { kind: "p", text: "What a visitor sees is decided in this order: the link's own Expired URL if you set one, then the Expired URL configured for the domain, and if neither exists, a plain \"This link has expired\" page." },
      { kind: "bullets", items: [
        "Set a per-link Expired URL in the advanced options.",
        "Set a fallback for every link on a domain under Settings → Domains.",
      ] },
      { kind: "note", text: "Link expiry is a paid feature. On Free the toggle opens the upgrade panel instead." },
      { kind: "link", href: "/settings/domains", label: "Domain fallbacks" },
    ],
  },
  {
    id: "password-links",
    category: "links",
    title: "Password-protect a link",
    keywords: ["password", "private link", "protect", "gate", "secret", "locked"],
    blocks: [
      { kind: "p", text: "Enable Password protect and type the secret. Visitors get a password page before the redirect happens, and protected links are never served from the redirect cache." },
      { kind: "bullets", items: [
        "Any non-empty password is accepted. There are no complexity rules, and spaces are kept exactly as typed.",
        "Five wrong attempts lock further tries for 15 minutes, and a CAPTCHA can be required after repeated failures.",
        "You can see and change the password by editing the link.",
      ] },
      { kind: "warn", text: "A password stops casual access. It does not encrypt the destination, so do not treat it as a way to publish something confidential." },
    ],
  },
  {
    id: "device-targeting",
    category: "links",
    title: "Send iPhone, Android and desktop visitors to different places",
    keywords: ["device", "targeting", "deep link", "app store", "ios", "android", "mobile", "desktop", "os"],
    blocks: [
      { kind: "p", text: "Under advanced options, enable Device targeting and fill in the destinations you care about. Anything you leave blank falls through to the main destination." },
      { kind: "p", text: "Matching runs in this order: Android, then iOS, then Windows, then macOS, then Linux. Mobile is checked first on purpose, because an iPhone identifies itself as Mac-like and an Android device identifies itself as Linux-like." },
      { kind: "bullets", items: [
        "A common setup: App Store URL for iOS, Play Store URL for Android, your website as the main destination.",
        "Deep links into an installed app work the same way: put the app URL in the platform field.",
      ] },
      { kind: "note", text: "Device targeting is a paid feature." },
    ],
  },
  {
    id: "geo-targeting",
    category: "links",
    title: "Route visitors by country",
    keywords: ["geo", "country", "location", "region", "localise", "localize", "targeting"],
    blocks: [
      { kind: "p", text: "Enable Geo targeting and add one rule per country: pick the country, give the destination. Visitors from anywhere without a rule get the main destination." },
      { kind: "p", text: "Country comes from the visitor's IP address using a GeoIP database. It is accurate at country level for the large majority of traffic; VPN users resolve to wherever their exit node is, which no provider can see past." },
      { kind: "note", text: "Geo targeting is a paid feature." },
    ],
  },
  {
    id: "ab-testing",
    category: "links",
    title: "A/B test two destinations",
    keywords: ["ab test", "a/b", "split test", "experiment", "variant", "weight", "rotation"],
    blocks: [
      { kind: "p", text: "Enable A/B testing, give two destinations and set the split (50/50 by default). Each visitor is assigned a variant and the analytics show how each one performed." },
      { kind: "p", text: "Link rotation is the related feature: add a list of URLs and each click goes to the next one in turn. Useful for spreading traffic across landing pages or affiliate links." },
      { kind: "bullets", items: [
        "Up to 50 variants in a test.",
        "Up to 50 URLs in a rotation.",
        "Every URL is validated the same way a normal destination is, so blocked or private addresses are refused.",
      ] },
      { kind: "note", text: "A/B testing and rotation are paid features." },
    ],
  },
  {
    id: "utm",
    category: "links",
    title: "Add UTM parameters",
    keywords: ["utm", "campaign tracking", "source", "medium", "google analytics", "ga4", "attribution"],
    blocks: [
      { kind: "p", text: "Fill in the UTM fields when creating a link and they are appended to the destination URL, so your own analytics tool sees them exactly as if you had typed them by hand. The preview shows the final URL before you save." },
      { kind: "bullets", items: [
        "utm_source, where the traffic comes from (newsletter, reddit).",
        "utm_medium. The kind of channel (email, social, cpc).",
        "utm_campaign. The campaign name (spring-sale).",
        "utm_content and utm_term, for distinguishing individual creatives or keywords.",
      ] },
      { kind: "p", text: "Campaigns let you apply one set of UTMs across many links at once." },
      { kind: "link", href: "/campaigns", label: "Open Campaigns" },
    ],
  },
  {
    id: "bulk-create",
    category: "links",
    title: "Create many links at once",
    keywords: ["bulk", "batch", "many links", "multiple", "paste list", "mass"],
    blocks: [
      { kind: "steps", items: [
        "Open the create panel and switch to the Bulk tab.",
        "Paste one URL per line.",
        "Open Apply to all to set a shared folder, tags, domain, UTMs, expiry, password and safety toggles for the whole batch.",
        "Click Shorten URLs. Each row reports its own short link or its own error.",
      ] },
      { kind: "bullets", items: [
        "Up to 50 URLs per batch in the app.",
        "The API accepts up to 100 links per request.",
        "Lines that do not start with http:// or https:// are skipped.",
      ] },
      { kind: "note", text: "Bulk creation is a paid feature." },
    ],
  },
  {
    id: "csv-import",
    category: "links",
    title: "Import links from a CSV",
    keywords: ["csv", "import", "migrate", "bitly", "spreadsheet", "upload"],
    blocks: [
      { kind: "p", text: "CSV import creates links from a spreadsheet, including their aliases, so you can bring an existing set of short links across." },
      { kind: "bullets", items: [
        "One import per hour per workspace. A second attempt inside that window is refused with a rate-limit message.",
        "Rows are treated as platform-domain links, so trims.app reserved words are rejected per row rather than failing the whole file.",
        "Each failed row tells you why, for example that an alias is already taken.",
      ] },
      { kind: "note", text: "CSV import is a paid feature." },
    ],
  },
  {
    id: "tags-folders",
    category: "links",
    title: "Organise with tags and folders",
    keywords: ["tags", "folders", "organise", "organize", "group", "filter", "sort"],
    blocks: [
      { kind: "bullets", items: [
        "Folders are one-per-link and good for structure, one per client, per site, per quarter.",
        "Tags are many-per-link and good for filtering across folders: paid, launch, evergreen.",
        "Up to 100 tags on a single link.",
      ] },
      { kind: "p", text: "Both can be applied to a whole batch at creation time, and the Links page filters by either." },
    ],
  },
  {
    id: "cloaking-preview",
    category: "links",
    title: "Link cloaking and custom link previews",
    keywords: ["cloak", "mask", "proxy", "rewrite", "og image", "preview", "social card", "thumbnail"],
    blocks: [
      { kind: "p", text: "Cloaking keeps your short URL in the address bar while the destination loads underneath it. Turn on Cloak / rewrite in the advanced options." },
      { kind: "p", text: "Custom previews control the title, description and image that social apps show when your link is pasted. Set them in the advanced options rather than relying on whatever the destination page happens to expose." },
      { kind: "bullets", items: [
        "Preview fields: description, image (OG), and video.",
        "Some platforms cache previews aggressively, so a change may not show on an already-shared link.",
      ] },
      { kind: "note", text: "Cloaking and custom previews are paid features." },
    ],
  },
  {
    id: "safety-toggles",
    category: "links",
    title: "Malware scanning and bot filtering",
    keywords: ["malware", "safe browsing", "phishing", "bot", "filter", "spam", "warning page", "blocked"],
    blocks: [
      { kind: "p", text: "Both are on by default for every new link." },
      { kind: "bullets", items: [
        "Malware scanning checks the destination against threat blocklists. A match refuses the link at creation, and a destination that turns bad later sends visitors to a warning page instead of the site.",
        "Bot filtering keeps automated traffic (crawlers, scanners, link previewers) out of your click counts. Turn it off on a link and that traffic starts counting normally.",
      ] },
      { kind: "p", text: "Destinations are also checked for private and internal addresses. A URL pointing at localhost, an internal hostname or a private IP range is refused." },
    ],
  },
  {
    id: "public-stats",
    category: "links",
    title: "Share a link's stats publicly",
    keywords: ["public stats", "share analytics", "open stats", "embed", "dashboard share"],
    blocks: [
      { kind: "p", text: "Turn on Public stats for a link and its click chart becomes viewable by anyone with the URL, without signing in. Useful for a client or a public campaign." },
      ...DASHBOARD_SHARE_BLOCKS,
    ],
  },
];

const QR_ARTICLES: HelpArticle[] = [
  {
    id: "qr-create",
    category: "qr",
    title: "Create and download a QR code",
    keywords: ["qr", "qr code", "download", "print", "png", "svg", "scan"],
    blocks: [
      { kind: "steps", items: [
        "Press Q or open QR Codes.",
        "Choose a link to attach it to, or enter any URL for a standalone code.",
        "Style it: foreground and background colours, an optional gradient, and a logo in the centre.",
        "Download as PNG for screens or SVG for print.",
      ] },
      { kind: "bullets", items: [
        "PNG downloads default to 1024px; pick a larger size for anything printed big.",
        "SVG stays sharp at any size, which is what a printer will ask for.",
      ] },
      { kind: "link", href: "/qr", label: "Open QR Codes" },
    ],
  },
  {
    id: "qr-logo",
    category: "qr",
    title: "Add a logo to a QR code",
    keywords: ["logo", "brand", "image", "center", "upload", "svg logo"],
    blocks: [
      { kind: "bullets", items: [
        "Upload a file or paste an image URL.",
        "Accepted formats: PNG, JPEG, GIF and WebP. SVG logos are deliberately not accepted.",
        "Maximum file size: 256 KB.",
      ] },
      { kind: "note", text: "If a logo makes the code unreliable, raise the error-correction level to Q or H. Higher correction means the code survives more of it being covered." },
    ],
  },
  {
    id: "qr-tracking",
    category: "qr",
    title: "Do QR scans show up in analytics?",
    keywords: ["qr tracking", "scans", "analytics", "count", "dynamic", "static"],
    blocks: [
      { kind: "p", text: "Yes, when the QR code points at one of your short links. A scan is a click, so it appears in the same analytics with country, device and time." },
      { kind: "p", text: "A QR code attached to a link is dynamic: you can change where it goes later without reprinting it. A code generated from an arbitrary URL is static and cannot be changed or tracked." },
      { kind: "warn", text: "If you are printing something, always point the code at a short link. A static code baked with the final URL cannot be corrected afterwards." },
    ],
  },
  {
    id: "qr-not-scanning",
    category: "qr",
    title: "My QR code will not scan",
    keywords: ["qr broken", "wont scan", "not working", "blurry", "contrast", "camera"],
    blocks: [
      { kind: "bullets", items: [
        "Contrast: a dark code on a light background scans best. Inverted or low-contrast colour pairs often fail.",
        "Quiet zone: keep the empty margin around the code. Cropping right to the edge breaks detection.",
        "Size: for print, aim for at least 2 x 2 cm, larger if it will be scanned from a distance.",
        "Logo too big: shrink it or raise error correction to H.",
        "Use the SVG download for print so the edges stay crisp.",
      ] },
    ],
  },
];

const DOMAIN_ARTICLES: HelpArticle[] = [
  {
    id: "domain-add",
    category: "domains",
    title: "Use your own domain for short links",
    keywords: ["custom domain", "own domain", "branded", "vanity", "subdomain", "dns", "cname", "a record", "setup"],
    blocks: [
      { kind: "steps", items: [
        "Go to Settings → Domains and add the domain or subdomain you want to use, for example go.yourbrand.com.",
        "The page then shows the exact DNS record to create. Add that record at your DNS provider, always copy the values from the page rather than from a guide, because they are generated for your domain.",
        "Save the record and wait for DNS to propagate. Usually 5 to 30 minutes.",
        "Come back and click verify. Once it passes, an SSL certificate is issued automatically within a couple of minutes.",
      ] },
      { kind: "note", text: "A subdomain like go. or link. is the usual choice. Pointing your bare root domain here would take over your website's address, so only do that for a domain you are not otherwise using." },
      { kind: "link", href: "/settings/domains", label: "Open Domains" },
    ],
  },
  {
    id: "domain-cloudflare",
    category: "domains",
    title: "Setting up a domain that sits behind Cloudflare",
    keywords: ["cloudflare", "proxy", "orange cloud", "grey cloud", "dns only", "521", "ssl error"],
    blocks: [
      { kind: "p", text: "Set the record to DNS only. The grey cloud, not the orange one. With the proxy on, your domain resolves to Cloudflare's IPs rather than ours, so verification cannot see that it points at us and certificate issuance can fail." },
      { kind: "p", text: "If you must keep the proxy enabled, use the TXT record shown on the Domains page instead. That proves ownership without depending on where the domain resolves." },
      { kind: "bullets", items: [
        "TXT name: _trims-verify (or _trims-verify.<your-subdomain>)",
        "TXT value: the trims-verify=… string shown on the page",
      ] },
    ],
  },
  {
    id: "domain-not-verifying",
    category: "domains",
    title: "I added the DNS record but it will not verify",
    keywords: ["not verified", "verification failed", "dns", "propagation", "pending", "wont verify"],
    blocks: [
      { kind: "p", text: "In order of how often each one is the actual cause:" },
      { kind: "bullets", items: [
        "Not propagated yet. Wait a few minutes and click verify again. Verification queries public resolvers directly, so it is not looking at a stale local cache.",
        "The record went on the wrong host. Adding a record for go on a zone for yourbrand.com creates go.yourbrand.com: adding go.yourbrand.com creates go.yourbrand.com.yourbrand.com. Check the resulting name.",
        "Cloudflare proxy is on (orange cloud). Switch to DNS only, or use the TXT method.",
        "A conflicting record exists. A host cannot have both a CNAME and an A record. Remove the old one.",
        "You copied values from documentation rather than from the Domains page.",
      ] },
      { kind: "note", text: "Verification returns a normal response with a pending status while it is not yet satisfied. It is not an error, and clicking verify again is safe and free." },
    ],
  },
  {
    id: "domain-ssl",
    category: "domains",
    title: "SSL certificates for custom domains",
    keywords: ["ssl", "https", "tls", "certificate", "lets encrypt", "secure", "padlock"],
    blocks: [
      { kind: "p", text: "Certificates are issued automatically by Let's Encrypt once a domain is verified, and renewed automatically after that. There is nothing to buy or upload, and it is included on every plan." },
      { kind: "fields", rows: [
        { name: "SSL Active", value: "Ready. Links on this domain serve over HTTPS." },
        { name: "SSL Pending", value: "Issuance in progress. Normally a couple of minutes after verification." },
        { name: "SSL Error", value: "Issuance failed. Almost always DNS: the domain no longer points at us, or a proxy is intercepting it." },
      ] },
    ],
  },
  {
    id: "domain-limits",
    category: "domains",
    title: "How many custom domains can I add?",
    keywords: ["domain limit", "how many domains", "cap", "plan limit"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Free", value: "1 domain" },
        { name: "Pro", value: "5 domains" },
        { name: "Business (upcoming)", value: "25 domains" },
        { name: "Premium (upcoming)", value: "Unlimited" },
      ] },
      { kind: "p", text: "Free SSL is included on all of them, on every plan." },
    ],
  },
  {
    id: "domain-taken",
    category: "domains",
    title: "\"This domain is already verified on another account\"",
    keywords: ["already verified", "another account", "taken", "claimed", "409", "conflict"],
    blocks: [
      { kind: "p", text: "A domain becomes globally reserved once someone has proven ownership of it by verifying it. Two accounts cannot both serve links on the same hostname." },
      { kind: "bullets", items: [
        "Most often it is you, in another of your own workspaces. Switch workspace and remove it there first.",
        "If a colleague set it up, have them remove it, or ask us to help transfer it.",
        "An unverified registration elsewhere does not block you, only a verified one does.",
      ] },
      { kind: "p", text: "If neither applies, email info@trims.app from an address on that domain and we will sort it out." },
    ],
  },
  {
    id: "domain-fallbacks",
    category: "domains",
    title: "Set what happens for expired and unknown links on your domain",
    keywords: ["404", "not found", "fallback", "expired url", "default page", "catch all"],
    blocks: [
      { kind: "p", text: "Each domain has two optional fallbacks under Settings → Domains:" },
      { kind: "bullets", items: [
        "Expired Link URL, where visitors go when a link on this domain has expired and has no expired URL of its own.",
        "404 URL, where visitors go when the slug does not exist at all. Usually your homepage.",
      ] },
      { kind: "p", text: "Without them, visitors see a generic page. Sending them to your own site instead recovers traffic you would otherwise lose." },
      { kind: "link", href: "/settings/domains", label: "Configure fallbacks" },
    ],
  },
  {
    id: "domain-remove",
    category: "domains",
    title: "Remove a domain without breaking its links",
    keywords: ["delete domain", "remove domain", "reassign", "migrate links", "move links"],
    blocks: [
      { kind: "p", text: "When you remove a domain you are asked what to do with the links on it: reassign them to another of your domains (or back to trims.app), or delete them." },
      { kind: "warn", text: "Reassigning changes the URL those links live at, so anything already shared on the old domain stops working. There is no way to keep serving a hostname you no longer control." },
    ],
  },
];

const ANALYTICS_ARTICLES: HelpArticle[] = [
  {
    id: "analytics-what",
    category: "analytics",
    title: "What gets tracked on every click",
    keywords: ["what is tracked", "data", "collected", "country", "city", "device", "browser", "referrer", "privacy"],
    blocks: [
      { kind: "bullets", items: [
        "Time of the click, and which link it was.",
        "Country and city, from the IP address via a GeoIP database.",
        "Device type and name, operating system, browser and language.",
        "Referrer. The page the click came from, when the browser sends one.",
        "UTM parameters present on the link.",
        "Whether the visit looks like a bot, a VPN or proxy, and whether it is a returning visitor.",
      ] },
      { kind: "note", text: "IP addresses are stored as a salted hash, not in the clear. Analytics recording happens off the redirect path, so it never slows down the redirect itself." },
    ],
  },
  {
    id: "analytics-delay",
    category: "analytics",
    title: "My click is not showing up yet",
    keywords: ["delay", "not showing", "missing clicks", "realtime", "lag", "cached", "refresh"],
    blocks: [
      { kind: "p", text: "Clicks are recorded asynchronously and batched, so give it a few seconds. Summary figures are also briefly cached, so a hard refresh can be what makes a new number appear." },
      { kind: "bullets", items: [
        "Your own click may be filtered as a bot if you used a preview tool or a scanner.",
        "Bot traffic is excluded by default, so a click from an automated system will not appear at all.",
        "Check the date range: a click today is invisible if you are looking at last month.",
      ] },
    ],
  },
  {
    id: "analytics-unique",
    category: "analytics",
    title: "How unique visitors and bot filtering work",
    keywords: ["unique visitors", "unique", "dedupe", "bots", "filter", "sessions", "returning"],
    blocks: [
      { kind: "p", text: "A unique visitor is a distinct IP address within the period you are viewing. Two people behind one office network can therefore count as one visitor, and one person on mobile data and wifi can count as two. Every analytics product makes a trade-off here; this is ours, and it is stated plainly so you can read the number correctly." },
      { kind: "p", text: "Bot traffic is excluded from your counts unless you turn bot filtering off for a link. Returning visitors are recognised for 90 days." },
    ],
  },
  {
    id: "analytics-retention",
    category: "analytics",
    title: "How far back does my history go?",
    keywords: ["retention", "history", "how long", "30 days", "old data", "past", "archive"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Free", value: "30 days" },
        { name: "Pro", value: "2 years" },
        { name: "Business (upcoming)", value: "3 years" },
        { name: "Premium (upcoming)", value: "Unlimited" },
      ] },
      { kind: "p", text: "Ask for a longer window than your plan allows and the range is quietly clamped to the maximum rather than failing. Clicks themselves are never capped on any plan. This is about how much history you can look back through." },
      { kind: "link", href: "/billing", label: "See your plan" },
    ],
  },
  {
    id: "analytics-export",
    category: "analytics",
    title: "Export analytics (what is in the file)",
    keywords: ["export", "csv", "download", "zip", "excel", "spreadsheet", "raw data", "report"],
    blocks: [
      { kind: "p", text: "A report export is a ZIP containing one CSV per topic, so each file opens cleanly in Excel, Sheets or a BI tool without reshaping." },
      { kind: "bullets", items: [
        "summary.csv: headline numbers and the report's metadata.",
        "clicks.csv, one row per click with time, country, city, device, OS, browser, referrer, UTMs and bot/VPN flags. Capped at 100,000 rows, newest first.",
        "countries, cities, devices, browsers, operating_systems, referrers, languages: ranked breakdowns with each row's share.",
        "utm_sources, utm_mediums, utm_campaigns: campaign performance.",
        "daily, hourly and weekday files: time-series buckets.",
        "top_links.csv. Your best performing links for the period.",
      ] },
      { kind: "p", text: "Timestamps are ISO-8601 in UTC, booleans are TRUE/FALSE, and missing values are left empty rather than filled with \"Unknown\"." },
      { kind: "link", href: "/reports", label: "Open Reports" },
    ],
  },
  {
    id: "analytics-account-export",
    category: "analytics",
    title: "Download all of my own data",
    keywords: ["gdpr", "my data", "account export", "download data", "portability", "email export"],
    blocks: [
      { kind: "p", text: "Settings → Danger zone has a Download CSV button that exports your links and their per-day click history. It starts immediately in your browser." },
      { kind: "note", text: "Nothing is emailed to you. If the file did not appear, check your browser's download list and any blocker that may have stopped it." },
      { kind: "link", href: "/settings/danger", label: "Open Danger zone" },
    ],
  },
  {
    id: "analytics-conversions",
    category: "analytics",
    title: "Conversion tracking: upcoming",
    keywords: ["conversions", "sales", "revenue", "leads", "attribution", "roi", "customers", "postback"],
    blocks: [
      { kind: "p", text: "Conversion tracking is upcoming. Lead/sale attribution, customer revenue reporting, and ad-platform event delivery are not enabled yet." },
      { kind: "note", text: "Do not enable or depend on conversion tracking until this feature is released." },
    ],
  },
  {
    id: "analytics-geo-accuracy",
    category: "analytics",
    title: "How accurate are country and device figures?",
    keywords: ["accuracy", "geoip", "maxmind", "wrong country", "vpn", "device detection"],
    blocks: [
      { kind: "p", text: "Country comes from a GeoIP database and is reliable at country level for most traffic. City level is less certain, and is best read as a rough distribution rather than a precise count." },
      { kind: "bullets", items: [
        "VPN and proxy traffic resolves to the exit node's location. We flag it so you can see how much of your traffic it is.",
        "Device and browser come from the user agent, which a small share of clients misreport.",
      ] },
    ],
  },
];

const PLAN_ARTICLES: HelpArticle[] = [
  {
    id: "plans-what-you-get",
    category: "plans",
    title: "What is included on Free, and what Pro adds",
    keywords: ["plans", "pricing", "free", "pro", "compare", "difference", "what do i get", "upgrade"],
    blocks: [
      { kind: "p", text: "Free is genuinely useful, not a trial. The link product is given away; what you pay for is depth and history." },
      { kind: "p", text: "Free includes: unlimited short links, unlimited tracked clicks, custom back-halves, branded QR codes, one custom domain with free SSL, UTM builder, tags and folders, realtime analytics with 30 days of history." },
      { kind: "p", text: "Pro adds: password protection, link expiry, device and geo targeting, cloaking and custom previews, A/B testing and rotation, bulk creation and CSV import, the REST API and webhooks, team roles, workflows, white-label branding, advanced analytics, and 2 years of history." },
      { kind: "fields", rows: [
        { name: "Pro", value: "$19/month, or $15/month billed annually" },
        { name: "Business", value: "$39/$29: upcoming, not yet purchasable" },
        { name: "Premium", value: "$99/$79: upcoming, not yet purchasable" },
      ] },
      { kind: "link", href: "/billing", label: "Manage your plan" },
    ],
  },
  {
    id: "plans-limits",
    category: "plans",
    title: "Every limit, in one place",
    keywords: ["limits", "quota", "cap", "how many", "rate limit", "per day", "per hour", "maximum"],
    blocks: [
      { kind: "p", text: "Total links are unlimited on every plan, and redirects are never metered, throttled or stopped. A link that exists always resolves. The numbers below are anti-abuse ceilings on how fast new links can be created." },
      { kind: "fields", rows: [
        { name: "Not signed in", value: "10 new links per day, per browser" },
        { name: "Free", value: "100 new links/hour · 500/day · 1 domain · 30-day history" },
        { name: "Pro", value: "1,000/hour · 10,000/day · 5 domains · 3 workspaces · 5 members · 2-year history" },
        { name: "Business (upcoming)", value: "2,500/hour · 25,000/day · 25 domains · 10 workspaces · 20 members" },
        { name: "Premium (upcoming)", value: "5,000/hour · 50,000/day · unlimited domains, workspaces and members" },
      ] },
      { kind: "fields", rows: [
        { name: "Bulk create", value: "50 per batch in the app, 100 per API request" },
        { name: "CSV import", value: "1 per hour per workspace" },
        { name: "Tags per link", value: "100" },
        { name: "A/B variants · rotation URLs", value: "50 each" },
        { name: "API (Pro)", value: "600 requests/minute · 100,000/month per workspace" },
      ] },
    ],
  },
  {
    id: "plans-upgrade",
    category: "plans",
    title: "Upgrade, and what happens right after",
    keywords: ["upgrade", "pay", "checkout", "paddle", "card", "subscribe", "not upgraded"],
    blocks: [
      { kind: "steps", items: [
        "Open Billing, or click any locked feature to open the plan panel.",
        "Choose monthly or annual and complete checkout. Payments are handled by Paddle, who are the merchant of record.",
        "Your plan updates as soon as Paddle confirms the payment.",
      ] },
      { kind: "note", text: "If features still look locked a minute after paying, sign out and back in. Plan data is cached for up to five minutes." },
      { kind: "link", href: "/billing", label: "Open Billing" },
    ],
  },
  {
    id: "plans-downgrade",
    category: "plans",
    title: "What happens to my links if I downgrade or cancel?",
    keywords: ["downgrade", "cancel", "cancellation", "stop paying", "lose links", "expire plan"],
    blocks: [
      { kind: "p", text: "Your links keep redirecting. That does not change on any plan, ever. We will never break a link you have already shared because a subscription ended." },
      { kind: "bullets", items: [
        "Features above your new plan stop accepting changes and prompt you to upgrade if you use them again.",
        "Analytics history shortens to the new plan's window.",
        "An API token you already created keeps working on a reduced allowance rather than being cut off, so an integration degrades instead of breaking.",
      ] },
    ],
  },
  {
    id: "plans-payment-failed",
    category: "plans",
    title: "A payment failed: what now?",
    keywords: ["payment failed", "past due", "declined", "card expired", "dunning", "grace"],
    blocks: [
      { kind: "p", text: "Nothing is switched off immediately. A failed payment starts a 14-day grace period during which your plan keeps working, and you get an in-app notification asking you to update the payment method." },
      { kind: "p", text: "Update your card from Billing. If the grace period runs out, the workspace drops to Free: links keep redirecting, paid features lock." },
      { kind: "link", href: "/billing", label: "Update payment method" },
    ],
  },
  {
    id: "plans-invoices",
    category: "plans",
    title: "Invoices and receipts",
    keywords: ["invoice", "receipt", "billing history", "vat", "tax", "pdf"],
    blocks: [
      { kind: "p", text: "Your billing history is on the Billing page, with a PDF for each charge. Paddle is the merchant of record, so they handle VAT and sales tax and their name appears on your statement." },
      { kind: "p", text: "Need a company name, VAT number or address on an invoice? Email info@trims.app and we will get it reissued." },
      { kind: "link", href: "/billing", label: "Open Billing" },
    ],
  },
  {
    id: "plans-refund",
    category: "plans",
    title: "Refunds",
    keywords: ["refund", "money back", "guarantee", "cancel payment", "return"],
    blocks: [
      { kind: "p", text: "There is a 30-day money-back guarantee, and you do not have to give a reason. Email info@trims.app or use the contact form and we will refund the charge." },
      { kind: "link", href: "/contact", label: "Contact us" },
    ],
  },
  {
    id: "plans-promo",
    category: "plans",
    title: "Redeem a promo code",
    // "launch50" removed from the search keywords too: the Help Centre search
    // matches keywords, so leaving it in meant typing "launch" surfaced the article
    // and the code along with it.
    keywords: ["promo", "code", "coupon", "discount", "free pro", "redeem", "voucher"],
    blocks: [
      { kind: "p", text: "Open Billing and enter the code in the redeem box. No card is required. The plan simply ends when the code's period is up, unless you subscribe." },
      { kind: "p", text: "For a code to work:" },
      { kind: "bullets", items: [
        "Your email address must be confirmed.",
        "You must be the owner of the workspace you are applying it to, not a member.",
        "The workspace must not already have a paid subscription.",
        "You can have one active code per account at a time, across all campaigns, and each code can be used once per account.",
      ] },
      // Case-insensitivity is illustrated with a made-up code, never a real one.
      { kind: "note", text: "\"That code has been fully claimed or is no longer available\" means the seats have run out or the campaign has ended. Codes are not case-sensitive, so it does not matter whether you type yours in capitals." },
      { kind: "link", href: "/billing", label: "Redeem a code" },
    ],
  },
  {
    id: "plans-locked-feature",
    category: "plans",
    title: "A feature is locked but I am on a paid plan",
    keywords: ["locked", "upgrade required", "pro badge", "still locked", "gated", "403"],
    blocks: [
      { kind: "bullets", items: [
        "Plan data is cached for up to five minutes. Reload, or sign out and back in.",
        "Plans belong to a workspace, not to you. Check the workspace switcher. You may be in a Free workspace while another one is Pro.",
        "Only the owner's subscription counts. If you were invited into someone else's workspace, their plan applies there.",
        "Business and Premium are not purchasable yet, so any feature that names them is available on Pro during early access.",
      ] },
      { kind: "p", text: "Still stuck after that? Email info@trims.app with the workspace name and we will look at the account." },
    ],
  },
];

const TEAM_ARTICLES: HelpArticle[] = [
  {
    id: "team-invite",
    category: "team",
    title: "Invite someone to your workspace",
    keywords: ["invite", "team", "add member", "colleague", "seat", "collaborate"],
    blocks: [
      { kind: "steps", items: [
        "Open Team and click Invite.",
        "Enter their email and pick a role.",
        "They get an email with a link that is valid for 48 hours.",
      ] },
      { kind: "bullets", items: [
        "Only an owner or admin can invite.",
        "Inviting teammates is a paid feature.",
        "If the email does not arrive, the invite screen also shows the invite URL: send it to them directly.",
      ] },
      { kind: "link", href: "/team", label: "Open Team" },
    ],
  },
  {
    id: "team-roles",
    category: "team",
    title: "What each role can do",
    keywords: ["roles", "permissions", "admin", "editor", "viewer", "client", "rbac", "access"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Owner", value: "Everything, including billing. One per workspace." },
        { name: "Admin", value: "Everything except ownership: manage links, domains, settings, and invite or remove people." },
        { name: "Editor", value: "Create and edit links, campaigns and QR codes. Cannot manage people or workspace settings." },
        { name: "Viewer", value: "Read-only. Sees links and analytics, changes nothing." },
        { name: "Client", value: "Read-only, intended for sharing results with a customer." },
      ] },
      { kind: "note", text: "Someone who is not a member of a workspace does not get an access-denied message. The workspace is simply invisible to them." },
    ],
  },
  {
    id: "team-invite-google",
    category: "team",
    title: "The invite link sent me to the dashboard instead of joining",
    keywords: ["invite broken", "google sign in", "invite link", "did not join", "oauth", "accept invite"],
    blocks: [
      { kind: "p", text: "When you start from an invite link, the browser remembers it and takes you back to it after you sign in, sign up or verify your email, including with Google. That only works in the same browser, and the stored link is dropped after 7 days." },
      { kind: "p", text: "If you still end up on the dashboard (for example you signed in on another device), open the invitation link from your email again while signed in. It accepts immediately." },
      { kind: "note", text: "Sign in with the email address the invitation was sent to, or it will be refused." },
    ],
  },
  {
    id: "team-workspaces",
    category: "team",
    title: "Workspaces: what they separate",
    keywords: ["workspace", "multiple", "separate", "clients", "switch", "isolate", "projects"],
    blocks: [
      { kind: "p", text: "A workspace is a self-contained box: its own links, domains, analytics, members, settings and plan. Nothing leaks between workspaces, which is what makes them right for separating clients or brands." },
      { kind: "bullets", items: [
        "Switch with the picker at the top of the sidebar.",
        "Free includes 1 workspace, Pro 3.",
        "Each workspace's plan comes from its owner's subscription.",
      ] },
      { kind: "link", href: "/settings/workspace", label: "Workspace settings" },
    ],
  },
  {
    id: "team-remove",
    category: "team",
    title: "Remove someone, or leave a workspace yourself",
    keywords: ["remove member", "revoke", "leave", "kick", "offboard", "delete member"],
    blocks: [
      { kind: "p", text: "Owners and admins remove members from the Team page. Their access ends immediately; everything they created stays in the workspace." },
      { kind: "p", text: "To leave workspaces you were invited into, use Leave All Workspaces in Settings → Danger zone. Workspaces you own are not affected." },
      { kind: "link", href: "/settings/danger", label: "Leave workspaces" },
    ],
  },
  {
    id: "team-audit",
    category: "team",
    title: "See who changed what",
    keywords: ["audit log", "history", "activity", "who deleted", "changes", "accountability"],
    blocks: [
      { kind: "p", text: "The Audit logs page records actions taken in the workspace, who did it, what they touched and when. It is the place to look when a link changed and nobody remembers doing it." },
      { kind: "link", href: "/audit-logs", label: "Open Audit logs" },
    ],
  },
];

const DEV_ARTICLES: HelpArticle[] = [
  {
    id: "api-start",
    category: "developers",
    title: "Make your first API call",
    keywords: ["api", "rest", "curl", "token", "bearer", "authentication", "developer", "integrate"],
    blocks: [
      { kind: "steps", items: [
        "Create a token on the API tokens page and copy it. It is shown once and cannot be retrieved later.",
        "Send it as a Bearer token in the Authorization header.",
      ] },
      { kind: "code", label: "Create a link", text: `curl -X POST https://api.trims.app/api/v1/links \\
  -H "Authorization: Bearer trims_xxx" \\
  -H "Content-Type: application/json" \\
  -d '{"url":"https://example.com/launch","key":"launch"}'` },
      { kind: "p", text: "The full machine-readable specification is served at https://api.trims.app/api/v1/openapi.json." },
      { kind: "note", text: "Creating a token requires a paid plan." },
      { kind: "link", href: "/api-tokens", label: "Create a token" },
    ],
  },
  {
    id: "api-endpoints",
    category: "developers",
    title: "Available API endpoints",
    keywords: ["endpoints", "routes", "api reference", "v1", "list links", "analytics api"],
    blocks: [
      { kind: "fields", rows: [
        { name: "GET / POST /api/v1/links", value: "List and create links" },
        { name: "GET / POST /api/v1/tags", value: "List and create tags" },
        { name: "GET / POST / PATCH /api/v1/domains", value: "Manage domains" },
        { name: "GET / POST /api/v1/folders", value: "Manage folders" },
        { name: "GET /api/v1/analytics", value: "Analytics summary: 10 requests/minute" },
        { name: "GET /api/v1/qr?url=", value: "Render a QR PNG: 30 requests/minute" },
      ] },
      { kind: "link", href: "/api-reference", label: "Full API reference" },
    ],
  },
  {
    id: "api-scopes",
    category: "developers",
    title: "Token scopes",
    keywords: ["scopes", "permissions", "insufficient permissions", "403", "read write", "invalid scope"],
    blocks: [
      { kind: "p", text: "Scopes are dot-separated and space-separated in the request. Leaving them empty grants full access; narrow them for anything that runs unattended." },
      { kind: "code", label: "Valid scopes", text: `links.read      links.write
tags.read       tags.write
domains.read    domains.write
folders.read    folders.write
analytics.read
webhooks.read     webhooks.write` },
      { kind: "warn", text: "Colon-style names like read:links are not valid and will be rejected with \"invalid scope\". A token missing a scope gets 403 with the exact scope it needed." },
    ],
  },
  {
    id: "api-rate-limits",
    category: "developers",
    title: "API rate limits and 429 responses",
    keywords: ["rate limit", "429", "throttle", "quota", "too many requests", "retry after", "headers"],
    blocks: [
      { kind: "p", text: "Two limits apply together, both counted per workspace across all of its tokens. Minting extra tokens does not raise either one. On Pro: 600 requests per minute, 100,000 per month." },
      { kind: "p", text: "Every response tells you where you stand, so you never have to guess:" },
      { kind: "code", label: "Response headers", text: `X-RateLimit-Limit / -Remaining / -Reset          per-minute window
X-RateLimit-Quota-Limit / -Remaining / -Reset    the month
X-RateLimit-Quota-Warning                        appears past 80% of the month` },
      { kind: "p", text: "Both limits return 429, but they are not the same problem:" },
      { kind: "bullets", items: [
        "code: rate_limit_exceeded, a burst. Back off for the Retry-After seconds and continue.",
        "code: quota_exceeded. The month is spent. Retrying will not help; the response carries resetsAt, and the plan needs raising.",
        "code: endpoint_rate_limit_exceeded. You hit one endpoint's own tighter ceiling, like analytics at 10/minute.",
      ] },
      { kind: "note", text: "Requests refused by a limit do not consume your monthly quota." },
    ],
  },
  {
    id: "webhooks-setup",
    category: "developers",
    title: "Receive webhooks",
    keywords: ["webhook", "events", "callback", "subscribe", "https", "notify", "endpoint"],
    blocks: [
      { kind: "steps", items: [
        "Open Webhooks and add your endpoint URL. It must be HTTPS (localhost is allowed for development).",
        "Set a secret so you can verify that deliveries are really from us.",
        "Choose the events you want, or subscribe to everything by selecting none.",
        "Use the Test button to send a sample delivery, then check the delivery log.",
      ] },
      { kind: "fields", rows: [
        { name: "link.created", value: "A link was created" },
        { name: "link.clicked", value: "A link was clicked" },
        { name: "link.expired", value: "A link passed its expiry" },
      ] },
      { kind: "link", href: "/webhooks", label: "Open Webhooks" },
    ],
  },
  {
    id: "webhooks-verify",
    category: "developers",
    title: "Verify a webhook signature",
    keywords: ["signature", "hmac", "verify", "trims-signature", "security", "idempotency", "duplicate"],
    blocks: [
      { kind: "p", text: "Each delivery carries a Trims-Signature header: the lowercase hex HMAC-SHA256 of the raw request body, keyed with your webhook secret. Compute it over the raw bytes, before any JSON parsing, and compare in constant time." },
      { kind: "code", label: "Node", text: `import crypto from "crypto";

const expected = crypto
  .createHmac("sha256", process.env.TRIMS_WEBHOOK_SECRET)
  .update(rawBody)          // the raw body, not the parsed object
  .digest("hex");

const ok = crypto.timingSafeEqual(
  Buffer.from(expected),
  Buffer.from(req.headers["trims-signature"]),
);` },
      { kind: "p", text: "Trims-Event carries the event type and Trims-Event-Id carries a unique id: store it and ignore repeats, since a retry can deliver the same event twice." },
    ],
  },
  {
    id: "webhooks-failing",
    category: "developers",
    title: "My webhook stopped receiving events",
    keywords: ["webhook disabled", "not receiving", "failing", "stopped", "retry", "delivery log"],
    blocks: [
      { kind: "p", text: "Endpoints that keep failing are backed off and eventually switched off, so a dead URL does not get hammered forever." },
      { kind: "bullets", items: [
        "After 5 consecutive failures you get a \"Webhook failing\" notification.",
        "After 20 consecutive failures the webhook is disabled automatically.",
        "A single success resets the counter.",
      ] },
      { kind: "p", text: "The delivery log on the Webhooks page shows the status code and error for recent attempts. Fix the endpoint, then re-enable it and send a test." },
      { kind: "note", text: "Anything outside a 2xx response counts as a failure, including redirects and timeouts. Reply 200 quickly and do your work afterwards." },
      { kind: "link", href: "/webhooks", label: "Check deliveries" },
    ],
  },
  {
    id: "integrations-status",
    category: "developers",
    title: "Slack, Zapier and other integrations",
    keywords: ["integrations", "slack", "zapier", "make", "segment", "discord", "shopify", "marketplace", "connect"],
    blocks: [
      { kind: "warn", text: "The one-click integrations marketplace is not shipped yet. There is nothing to install from the dashboard today." },
      { kind: "p", text: "What does work right now is webhooks, and they cover most of it. Point a webhook at a Slack, Zapier, Make, Discord or Segment endpoint and we format the payload for that receiver automatically: a Slack webhook URL gets a Slack message, not raw JSON." },
      { kind: "link", href: "/webhooks", label: "Set up a webhook" },
    ],
  },
  {
    id: "postbacks",
    category: "developers",
    title: "Server-to-server postbacks",
    keywords: ["postback", "s2s", "server to server", "appsflyer", "singular", "attribution", "mmp"],
    blocks: [
      { kind: "p", text: "A postback sends a POST request with a JSON body to your URL each time a new lead or sale is recorded. Pick lead or sale when you create one." },
      { kind: "p", text: "Each postback gets a signing secret, shown once when you create it. Requests carry a Trims-Signature header, signed the same way as webhook deliveries." },
      { kind: "note", text: "Postbacks are a paid feature. Mobile attribution receivers are upcoming." },
      { kind: "link", href: "/settings/postbacks", label: "Open Postbacks" },
    ],
  },
];

const ACCOUNT_ARTICLES: HelpArticle[] = [
  {
    id: "account-signin-methods",
    category: "account",
    title: "Ways to sign in",
    keywords: ["sign in", "login", "google", "magic link", "password", "sso", "email link"],
    blocks: [
      { kind: "bullets", items: [
        "Email and password.",
        "Google, one click, and the email is already verified.",
        "Magic link. We email you a one-time sign-in link, no password needed.",
      ] },
      { kind: "p", text: "All three lead to the same account as long as the email address matches." },
    ],
  },
  {
    id: "account-verify-email",
    category: "account",
    title: "I have not received the verification email",
    keywords: ["verify email", "confirmation", "no email", "spam", "resend", "pending", "cant log in"],
    blocks: [
      { kind: "p", text: "Confirming your address is required before you can use the app, so this blocks everything until it is done." },
      { kind: "bullets", items: [
        "Check spam and promotions. The sender is no-reply@trims.app.",
        "The link is valid for 24 hours: an older one will not work, so request a fresh one.",
        "You can resend up to three times before a short cooldown.",
        "Corporate filters sometimes swallow it. A personal address, or signing in with Google, gets you moving.",
      ] },
      { kind: "p", text: "Still nothing? Email info@trims.app from the address you signed up with and we will verify it manually." },
    ],
  },
  {
    id: "account-2fa-setup",
    category: "account",
    title: "Turn on two-factor authentication",
    keywords: ["2fa", "two factor", "totp", "authenticator", "google authenticator", "authy", "mfa", "otp"],
    blocks: [
      { kind: "steps", items: [
        "Go to Settings → Security and start 2FA setup.",
        "Scan the QR code with any authenticator app: Google Authenticator, 1Password, Authy, Bitwarden all work.",
        "Enter the 6-digit code to confirm.",
        "Save your 10 recovery codes somewhere safe. They are shown once.",
      ] },
      { kind: "p", text: "Codes are 6 digits and change every 30 seconds, with a little tolerance for clock drift. You do not need a password on the account to enable 2FA, so a Google-only account can use it too." },
      { kind: "link", href: "/settings/security", label: "Open Security" },
    ],
  },
  {
    id: "account-2fa-locked-out",
    category: "account",
    title: "I have lost my authenticator and cannot sign in",
    keywords: ["lost 2fa", "locked out", "recovery code", "new phone", "cant sign in", "reset 2fa", "recover"],
    blocks: [
      { kind: "p", text: "Two ways back in:" },
      { kind: "bullets", items: [
        "Use one of your recovery codes in place of the 6-digit code. Each works once, formatted like ABCD-2345.",
        "Use the recovery link on the 2FA screen. We email you a link, valid for 30 minutes and usable once, which turns 2FA off so you can sign in and set it up again on the new device.",
      ] },
      { kind: "note", text: "Recovery needs access to your email, so keep that account secure. It is the way back into this one." },
    ],
  },
  {
    id: "account-2fa-code-rejected",
    category: "account",
    title: "My 2FA code keeps being rejected",
    keywords: ["invalid code", "2fa wrong", "code not working", "clock", "time drift", "too many codes"],
    blocks: [
      { kind: "bullets", items: [
        "Device clock: an authenticator depends on accurate time. Turn on automatic date and time on your phone.",
        "Use the current code, not one that is about to roll over.",
        "Spaces are fine. We strip them, so a pasted \"123 456\" is accepted.",
        "Check the entry is for this account if your app holds several.",
      ] },
      { kind: "p", text: "After several wrong codes, further attempts are refused for 15 minutes. Wait it out, or use a recovery code." },
    ],
  },
  {
    id: "account-password",
    category: "account",
    title: "Reset or change your password",
    keywords: ["password", "forgot", "reset", "change password", "new password"],
    blocks: [
      { kind: "p", text: "Use Forgot password on the sign-in page, or change it from Settings → Security while signed in. A password needs at least 8 characters, with upper and lowercase letters, a number and a symbol. Changing it keeps this device signed in and signs out your other devices." },
      { kind: "note", text: "If you have only ever signed in with Google, there is no password on the account. Use Forgot password to set one, or keep using Google." },
    ],
  },
  {
    id: "account-lockout",
    category: "account",
    title: "\"Too many failed attempts\" on sign-in",
    keywords: ["locked", "too many attempts", "423", "wait 15 minutes", "brute force", "blocked login"],
    blocks: [
      { kind: "p", text: "After five failed sign-in attempts, that account is locked for 15 minutes. This is deliberate and there is no way to skip it. It is what stops someone guessing your password." },
      { kind: "p", text: "While you wait, use a magic link or Google sign-in, both of which bypass the password entirely." },
    ],
  },
  {
    id: "account-sessions",
    category: "account",
    title: "See where you are signed in, and sign out everywhere",
    keywords: ["sessions", "devices", "sign out", "revoke", "logout everywhere", "stolen laptop"],
    blocks: [
      { kind: "p", text: "Settings → Security lists your active sessions and lets you revoke them one at a time. Revoking ends that session immediately." },
      { kind: "p", text: "To end every session except the one you are using, press \"Sign out all other devices\" on the same page." },
      { kind: "p", text: "If you think your account is compromised: change your password, press \"Sign out all other devices\", and turn on 2FA. In that order." },
      { kind: "link", href: "/settings/security", label: "Manage sessions" },
    ],
  },
  {
    id: "account-notifications",
    category: "account",
    title: "Control which emails and alerts you get",
    keywords: ["notifications", "emails", "unsubscribe", "digest", "mute", "alerts", "too many emails"],
    blocks: [
      { kind: "p", text: "Settings → Notifications controls both in-app notifications and the emails that go with them, per category: spikes, member activity, billing, webhook problems." },
      { kind: "note", text: "Security and billing messages are always sent. Losing access to your account because a warning was muted is worse than an unwanted email." },
      { kind: "link", href: "/settings/notifications", label: "Notification settings" },
    ],
  },
  {
    id: "account-delete",
    category: "account",
    title: "Delete your account",
    keywords: ["delete account", "close account", "remove data", "gdpr", "erase", "8 character code"],
    blocks: [
      { kind: "p", text: "Settings → Danger zone → Delete Account. Because it cannot be undone, it is confirmed by email:" },
      { kind: "steps", items: [
        "Request the code. We email an 8-character code, valid for 15 minutes.",
        "Enter it to confirm. Codes avoid ambiguous characters, so there is no 0/O or 1/I to misread.",
      ] },
      { kind: "p", text: "Deletion ends every session, removes your links, and anonymises your personal details. Every workspace you own is deleted for all of its members, and its paid subscription is cancelled. Workspaces you were invited into are left, not deleted." },
      { kind: "warn", text: "Every link you own stops resolving. If any of them are in print or in someone else's content, move them to another account first." },
      { kind: "link", href: "/settings/danger", label: "Open Danger zone" },
    ],
  },
  {
    id: "account-export-download",
    category: "account",
    title: "Data, privacy and where things are stored",
    keywords: ["privacy", "gdpr", "data", "storage", "security", "encryption", "compliance"],
    blocks: [
      { kind: "bullets", items: [
        "Visitor IP addresses are stored as a salted hash, not in the clear.",
        "Sensitive fields (2FA secrets, webhook secrets) are encrypted at rest.",
        "Traffic is served over TLS, and every custom domain gets its own certificate.",
      ] },
      { kind: "p", text: "The privacy policy and GDPR pages have the full detail, and Danger zone has a one-click export of your own data." },
      { kind: "link", href: "/gdpr", label: "GDPR & privacy" },
    ],
  },
];

// Troubleshooting is written around the exact strings the product shows, because
// that is what someone searches with: they paste the message they just got.
const FIX_ARTICLES: HelpArticle[] = [
  {
    id: "fix-alias-taken",
    category: "fixes",
    title: "\"This custom code is already taken\"",
    keywords: ["already taken", "alias taken", "409", "duplicate", "slug in use", "conflict"],
    blocks: [
      { kind: "p", text: "Someone is already using that back-half on that domain: possibly you, on a link you archived or forgot." },
      { kind: "bullets", items: [
        "Search the Links page for the alias to check whether it is one of yours.",
        "Add a distinguishing word, or use the shuffle button for a random one.",
        "The same alias is free on a different domain, so go.yourbrand.com/sale can exist even when trims.app/sale does not.",
      ] },
    ],
  },
  {
    id: "fix-alias-invalid",
    category: "fixes",
    title: "\"Custom code can only contain letters, numbers, hyphens, and underscores\"",
    keywords: ["invalid alias", "characters", "spaces", "emoji", "special characters", "3-50"],
    blocks: [
      { kind: "p", text: "Strip anything that is not a letter, number, hyphen or underscore, and keep the length between 3 and 50 characters. Spaces, dots, slashes, accented letters and emoji are all rejected." },
      { kind: "note", text: "A hyphen reads better than an underscore in something people may type by hand, and survives being underlined in an email." },
    ],
  },
  {
    id: "fix-alias-reserved",
    category: "fixes",
    title: "\"… is reserved for a Trims page and cannot be used as a link\"",
    keywords: ["reserved", "cannot be used", "blocked word", "login", "pricing", "docs"],
    blocks: [
      { kind: "p", text: "trims.app already serves a real page at that path: login, pricing, docs, settings, links, billing, dashboard, api, admin and others like them. A link there could never resolve, so it is refused at creation rather than saved and quietly broken." },
      { kind: "p", text: "On your own custom domain none of those words are reserved. If you want yourbrand.com/pricing as a short link, add the domain and create it there." },
    ],
  },
  {
    id: "fix-url-blocked",
    category: "fixes",
    title: "\"Redirect destination is blocked\" or a URL is refused",
    keywords: ["blocked", "invalid url", "malicious", "phishing", "cannot create", "refused", "safe browsing"],
    blocks: [
      { kind: "p", text: "Destinations are validated before a link is created. The usual reasons:" },
      { kind: "fields", rows: [
        { name: "Missing scheme", value: "Include https:// (example.com on its own is not a URL)." },
        { name: "Blocked destination", value: "The domain is on a threat blocklist. If you believe that is wrong, email info@trims.app with the URL." },
        { name: "Local or internal host", value: "localhost, .local, .internal and private IP ranges are refused. A short link is public, so it cannot point somewhere only your network can reach." },
        { name: "Resolves to a private IP", value: "The hostname is public but points at a private address." },
      ] },
    ],
  },
  {
    id: "fix-daily-limit",
    category: "fixes",
    title: "\"Today's limit has been reached\"",
    keywords: ["daily limit", "429", "quota", "too many links", "link_quota_exceeded", "rate limited"],
    blocks: [
      { kind: "p", text: "This is the anti-abuse ceiling on creating new links, not a cap on how many links you may own. The message carries the exact reset time, and it resets on a rolling basis." },
      { kind: "fields", rows: [
        { name: "Not signed in", value: "10 per day per browser: signing up removes it" },
        { name: "Free", value: "100 per hour, 500 per day" },
        { name: "Pro", value: "1,000 per hour, 10,000 per day" },
      ] },
      { kind: "note", text: "Existing links are unaffected. Redirects are never throttled, whatever the counter says." },
    ],
  },
  {
    id: "fix-upgrade-required",
    category: "fixes",
    title: "\"… is available on the Pro plan\"",
    keywords: ["upgrade required", "403", "pro plan", "locked", "paywall", "requires plan"],
    blocks: [
      { kind: "p", text: "The feature you used is not on your current plan. The plan panel opens automatically with the tier that unlocks it." },
      { kind: "p", text: "Features gated to paid plans: password protection, link expiry, device and geo targeting, cloaking, custom previews, bulk create, CSV import, A/B testing and rotation, API tokens, webhooks, team invites, workflows, conversions and advanced analytics." },
      { kind: "note", text: "Custom back-halves, QR codes and one custom domain are all included on Free, if one of those is refused, something else is going on and it is worth emailing us." },
      { kind: "link", href: "/billing", label: "See plans" },
    ],
  },
  {
    id: "fix-link-expired",
    category: "fixes",
    title: "Visitors see \"This link has expired\"",
    keywords: ["expired", "410", "not working", "dead link", "stopped working"],
    blocks: [
      { kind: "p", text: "The link had an expiry date and it has passed. Edit the link to clear or extend the date and it resumes immediately." },
      { kind: "p", text: "To keep the traffic next time, set an Expired URL on the link or a fallback on the domain, so visitors land on your site rather than an error page." },
      { kind: "link", href: "/links", label: "Edit the link" },
    ],
  },
  {
    id: "fix-link-not-found",
    category: "fixes",
    title: "A link shows a not-found page",
    keywords: ["404", "not found", "broken link", "deleted", "wrong slug", "does not exist"],
    blocks: [
      { kind: "bullets", items: [
        "Check the spelling and the case of the back-half.",
        "The link may have been deleted. Deleting stops it resolving; archiving does not.",
        "On a custom domain, check the domain is still verified and its DNS record is still in place.",
        "If the link was reassigned to a different domain, the old URL no longer works.",
      ] },
      { kind: "p", text: "Set a 404 URL on the domain so mistyped links go to your homepage instead of a dead end." },
    ],
  },
  {
    id: "fix-password-locked",
    category: "fixes",
    title: "\"Too many invalid password attempts\" on a protected link",
    keywords: ["password locked", "423", "captcha", "attempts", "locked out link"],
    blocks: [
      { kind: "p", text: "Five wrong attempts locks further tries for 15 minutes, per device, and a CAPTCHA may be required after that. It applies to your visitors, not to your account." },
      { kind: "p", text: "As the owner you can see the password by editing the link, and if a lot of people are getting it wrong, the password is probably being transcribed rather than pasted." },
    ],
  },
  {
    id: "fix-still-free",
    category: "fixes",
    title: "I paid but the app still says Free",
    keywords: ["paid still free", "not upgraded", "payment went through", "plan not updated", "cache"],
    blocks: [
      { kind: "steps", items: [
        "Wait a minute. The plan updates when the payment provider confirms the charge.",
        "Reload the page, or sign out and back in. Plan data is cached for up to five minutes.",
        "Check the workspace switcher: the subscription applies to the workspace you bought it for, not to every workspace you can see.",
      ] },
      { kind: "p", text: "Still Free after that, with a receipt in hand? Email info@trims.app with the receipt and the workspace name and we will fix it on our side." },
    ],
  },
  {
    id: "fix-signed-out",
    category: "fixes",
    title: "I keep getting signed out",
    keywords: ["signed out", "logged out", "session expired", "cookies", "keeps logging out", "safari"],
    blocks: [
      { kind: "bullets", items: [
        "Blocking third-party cookies for our domain will end the session on every reload. Allow cookies for trims.app.",
        "Private or incognito windows discard the session when the window closes.",
        "Strict tracking protection in Safari and some privacy extensions clear the cookie early.",
        "\"Sign out all other devices\" on the Security page, or changing your password, signs out every other device. The one you are using stays signed in.",
      ] },
    ],
  },
  {
    id: "fix-button-nothing",
    category: "fixes",
    title: "A button does nothing, or a page will not load",
    keywords: ["broken", "not working", "nothing happens", "blank page", "stuck", "loading forever", "bug"],
    blocks: [
      { kind: "steps", items: [
        "Hard refresh: Ctrl + Shift + R, or Cmd + Shift + R on a Mac. This clears a stale copy of the app.",
        "Try a private window, which rules out extensions.",
        "Disable ad and script blockers for the app: some of them block analytics and API calls, which can leave a page half-loaded.",
      ] },
      { kind: "p", text: "If it persists, email info@trims.app with the page URL, what you clicked and what you expected. Anything from your browser console helps, but the first two sentences matter more." },
      { kind: "link", href: "/contact", label: "Report it" },
    ],
  },
  {
    id: "fix-no-emails",
    category: "fixes",
    title: "Emails from TRIMS never arrive",
    keywords: ["no email", "not receiving", "spam", "invite email", "verification", "deliverability"],
    blocks: [
      { kind: "bullets", items: [
        "Everything comes from no-reply@trims.app: search your mailbox for it and mark it as not spam.",
        "Add that address to your contacts so future mail is delivered.",
        "Corporate filters are the usual culprit for invites. Send the invite URL directly instead; the invite screen shows it.",
        "Check Settings → Notifications in case a category is switched off.",
      ] },
    ],
  },
  {
    id: "fix-api-401",
    category: "fixes",
    title: "The API returns 401 or 403",
    keywords: ["401", "403", "unauthorized", "invalid api key", "insufficient permissions", "bearer"],
    blocks: [
      { kind: "fields", rows: [
        { name: "Missing or invalid Authorization header", value: "Send Authorization: Bearer trims_xxx. The word Bearer, one space, then the key." },
        { name: "Invalid API key format", value: "Keys start with trims_. You may have pasted the id shown in the list instead of the key." },
        { name: "Insufficient permissions", value: "The token lacks a scope. The message names the exact one; create a new token with it, since scopes are fixed at creation." },
        { name: "upgrade_required", value: "The endpoint needs a paid plan." },
      ] },
      { kind: "warn", text: "A key is shown once at creation and cannot be retrieved. If it was not saved, delete it and create another." },
      { kind: "link", href: "/api-tokens", label: "Manage tokens" },
    ],
  },
  {
    id: "fix-contact",
    category: "fixes",
    title: "Nothing here helped: talk to a person",
    keywords: ["support", "contact", "email us", "help", "human", "report bug", "feedback"],
    blocks: [
      { kind: "p", text: "Email info@trims.app, or use the contact form. Paid plans get priority." },
      { kind: "p", text: "What makes it fast to resolve: the short link or workspace involved, what you expected, what actually happened, and the exact message you saw. A screenshot beats a description." },
      { kind: "link", href: "/contact", label: "Contact form" },
      { kind: "link", href: "/docs", label: "Full product documentation" },
    ],
  },
];

export const HELP_ARTICLES: HelpArticle[] = [
  ...START_ARTICLES,
  ...LINK_ARTICLES,
  ...QR_ARTICLES,
  ...DOMAIN_ARTICLES,
  ...ANALYTICS_ARTICLES,
  ...PLAN_ARTICLES,
  ...TEAM_ARTICLES,
  ...DEV_ARTICLES,
  ...ACCOUNT_ARTICLES,
  ...FIX_ARTICLES,
];

/** Plain text of every block, used for search. Keep in step with the block union. */
function blockText(block: HelpBlock): string {
  switch (block.kind) {
    case "p":
    case "note":
    case "warn":
      return block.text;
    case "steps":
    case "bullets":
      return block.items.join(" ");
    case "code":
      return [block.label, block.text].filter(Boolean).join(" ");
    case "fields":
      return block.rows.map((r) => `${r.name} ${r.value}`).join(" ");
    case "link":
      return block.label;
  }
}

/**
 * Searchable text for an article: title, keywords and every rendered block.
 *
 * Indexing the blocks rather than a hand-written summary is the point of the
 * block format: a result can never match on text the reader cannot then find on
 * screen, and nobody has to remember to update a parallel field.
 */
function helpSearchText(article: HelpArticle): string {
  return [article.title, ...article.keywords, ...article.blocks.map(blockText)]
    .join(" ")
    .toLowerCase();
}

const SEARCH_INDEX = new Map<string, string>(
  HELP_ARTICLES.map((a) => [a.id, helpSearchText(a)]),
);

export type HelpHit = { article: HelpArticle; titleMatch: boolean };

/**
 * Every article matching `query`, title matches first.
 *
 * All terms must match somewhere in the article (AND, not OR): searching
 * "domain ssl" should return the certificate article, not everything mentioning
 * either word. Punctuation is stripped from the query so pasting an error
 * message complete with quotes still finds it.
 */
export function searchHelp(query: string): HelpHit[] {
  const terms = query
    .toLowerCase()
    .replace(/["'“”‘’.,:;!?()]/g, " ")
    .split(/\s+/)
    .filter(Boolean);
  if (terms.length === 0) return HELP_ARTICLES.map((article) => ({ article, titleMatch: false }));

  const hits: HelpHit[] = [];
  for (const article of HELP_ARTICLES) {
    const haystack = SEARCH_INDEX.get(article.id) || "";
    if (!terms.every((t) => haystack.includes(t))) continue;
    const title = article.title.toLowerCase();
    hits.push({ article, titleMatch: terms.some((t) => title.includes(t)) });
  }
  return hits.sort((a, b) => Number(b.titleMatch) - Number(a.titleMatch));
}
