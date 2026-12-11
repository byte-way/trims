-- 072_bio_templates_v2.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Rebuild the template gallery.
--
-- ── WHY THE OLD GALLERY LOOKED THE SAME SIX TIMES ────────────────────────────
-- The templates in 069 were not badly written; they were unrenderable as designed. Three
-- things they asked for never reached CSS:
--
--   theme.font          declared since 066, read by nothing. Every template rendered in the
--                       same system sans no matter what it requested.
--   theme.backgroundType validated in Go, ignored by resolveTheme. --bio-bg was always a flat
--                       colour.
--   depth               no shadow variable existed at all, so every surface was perfectly
--                       flat regardless of style.
--
-- Worse, the one template that tried a gradient wrote a raw
-- "linear-gradient(...)" into theme.background. validateColor rejects that -- correctly, it
-- is not a colour -- so the field was cleared and the Musician template had been rendering
-- as flat black since it shipped.
--
-- The renderer now implements all three, and gradients are expressed as
-- theme.backgroundStops: plain colours that the page composes into a gradient. That keeps
-- every value inside the same colour validation while letting the background actually be a
-- background. See internal/bio/schema.go and src/lib/bio/schema.ts.
--
-- So this migration is not a repaint. It is the first version of these templates that can
-- look like anything.
--
-- ── WHAT IS UNCHANGED, DELIBERATELY ──────────────────────────────────────────
-- PLACEHOLDER LINKS STILL CARRY NO URL. SaveSchema provisions a real TRIMS short link for
-- every non-empty destination, so seeding https://example.com would mint a dozen tracked
-- links pointing at nothing -- in the user's link list, their analytics and their plan quota,
-- for a page they had not finished writing. An empty url renders as non-interactive text
-- rather than a dead button, which reads as "fill this in" instead of "this is broken".
--
-- COLOUR VARIES, SHAPE DOES NOT. Every template picks from the same fixed vocabularies for
-- spacing, radius, animation and font. A template changes how a page feels, never what a
-- page is.
--
-- ── RE-RUNNABLE, KEYED ON NAME ───────────────────────────────────────────────
-- Same ON CONFLICT (name) DO UPDATE as 069, which is what lets this migration REPLACE the
-- six originals in place rather than leaving them to compete in the gallery with their own
-- replacements. 069 is already checksummed in production and is not edited.
--
-- Every schema here is asserted against PageSchema.Validate by
-- internal/biomig.TestSeededTemplatesValidate. That test is load-bearing: a template that
-- fails validation makes CreatePage fail with a message about the user's input, for a problem
-- that is entirely ours.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- Present already from 069; repeated so this migration can be applied to a database that
-- somehow has the table without it.
CREATE UNIQUE INDEX IF NOT EXISTS idx_bio_templates_name ON bio_templates(name);

-- ── Creator ──────────────────────────────────────────────────────────────────
-- Animated gradient. The one archetype where a page that moves slightly is on-brand rather
-- than a distraction.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Creator', 'creator',
    'Latest upload up top, then every place people can follow you.',
    TRUE, 10,
    $json${
      "version": "1.0",
      "theme": {
        "style": "bold", "mode": "dark",
        "background": "#0A0A0C", "backgroundType": "animated_gradient",
        "backgroundStops": ["#140B2E", "#0A0A0C", "#1B0B24"],
        "accent": "#F3F1EC", "text": "#F6F5F8", "textSecondary": "#A6A3B4",
        "surface": "rgba(255,255,255,0.05)", "border": "rgba(255,255,255,0.12)",
        "font": { "heading": "condensed", "body": "system", "weight": "bold" },
        "spacing": "normal", "borderRadius": "lg", "animation": "subtle"
      },
      "meta": { "title": "Your name", "description": "Everything I make, in one place." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "What you make, in one line. The clearer this is, the more taps everything below gets.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "xl", "verifiedBadge": false },
        { "type": "announcement", "visible": true, "text": "New video every Tuesday", "icon": "sparkles" },
        { "type": "featured_link", "visible": true, "title": "Watch the latest video",
          "description": "Put the one thing you most want people to see here.",
          "ctaText": "Watch now", "style": "card", "url": "" },
        { "type": "link", "visible": true, "title": "Join the newsletter", "subtitle": "One email a week, no filler", "url": "", "style": "filled" },
        { "type": "link", "visible": true, "title": "Shop my presets", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Work with me", "badge": "Open", "url": "", "style": "outlined" },
        { "type": "divider", "visible": true, "style": "line" },
        { "type": "email_capture", "visible": true, "title": "Get the next one first",
          "description": "Subscribers see uploads a day early.",
          "placeholder": "you@email.com", "ctaText": "Subscribe",
          "successMessage": "You are in. Check your inbox.", "nameField": false, "style": "card" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [
            { "platform": "instagram", "url": "" },
            { "platform": "youtube", "url": "" },
            { "platform": "tiktok", "url": "" },
            { "platform": "twitter", "url": "" }
          ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Coach ────────────────────────────────────────────────────────────────────
-- Warm light gradient and a serif display face. Testimonials and an FAQ, because the two
-- objections that stop somebody booking are "does this work" and "what exactly happens".
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Coach', 'coach',
    'A clear promise, proof it works, then one obvious way to book.',
    TRUE, 20,
    $json${
      "version": "1.0",
      "theme": {
        "style": "warm", "mode": "light",
        "background": "#FBF9F6", "backgroundType": "gradient",
        "backgroundStops": ["#FFFDF9", "#F6EFE6"],
        "accent": "#1F1D1A", "text": "#1A1A1A", "textSecondary": "#6B665F",
        "surface": "#FFFFFF", "border": "rgba(0,0,0,0.09)",
        "font": { "heading": "serif", "body": "system", "weight": "medium" },
        "spacing": "relaxed", "borderRadius": "lg", "animation": "subtle"
      },
      "meta": { "title": "Your name", "description": "Coaching that gets you a specific result." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "Who you help and what changes for them. Name the result, not the method.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg",
          "badgeText": "Taking clients", "verifiedBadge": false },
        { "type": "heading", "visible": true, "text": "Start here", "level": 2, "align": "left", "dividerBelow": false },
        { "type": "text", "visible": true,
          "content": "One short paragraph on who this is for. Being specific about who it is NOT for is what makes the right people book.",
          "align": "left", "size": "md" },
        { "type": "link", "visible": true, "title": "Book a free 20-minute call",
          "subtitle": "No pitch, just a look at where you are", "url": "", "style": "filled" },
        { "type": "link", "visible": true, "title": "The 8-week programme", "badge": "Popular", "url": "", "style": "default" },
        { "type": "testimonials", "visible": true, "columns": 1, "style": "card",
          "testimonials": [
            { "author": "Client name", "role": "What they do", "content": "Replace this with one sentence about what changed. A specific number beats an adjective.", "rating": 5 },
            { "author": "Client name", "role": "What they do", "content": "Two testimonials is enough. Ten reads as filler.", "rating": 5 }
          ] },
        { "type": "faq", "visible": true, "title": "Before you book", "style": "accordion",
          "items": [
            { "question": "How long is the programme?", "answer": "Say the length, the format and what happens each week." },
            { "question": "What does it cost?", "answer": "Put the number here. A page that hides the price loses the people who could afford it." },
            { "question": "What if it is not a fit?", "answer": "Say what happens then. Removing the risk is what closes the call." }
          ] },
        { "type": "whatsapp", "visible": true, "title": "Ask me a question",
          "description": "Usually reply the same day.",
          "phoneNumber": "", "prefilledMessage": "Hi! I found your page and wanted to ask about " },
        { "type": "social_icons", "visible": true, "style": "rounded", "size": "sm",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "linkedin", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Musician ─────────────────────────────────────────────────────────────────
-- The template that was silently flat black. Now an actual gradient, plus the Spotify embed
-- so the release is playable on the page rather than one tap away.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Musician', 'musician',
    'The new release plays on the page. Every service one tap away.',
    TRUE, 30,
    $json${
      "version": "1.0",
      "theme": {
        "style": "neon", "mode": "dark",
        "background": "#08060F", "backgroundType": "animated_gradient",
        "backgroundStops": ["#1A0B3D", "#08060F", "#2B0A3A"],
        "accent": "#C6B4FF", "text": "#F6F5FF", "textSecondary": "#A9A2C8",
        "surface": "rgba(255,255,255,0.06)", "border": "rgba(198,180,255,0.22)",
        "font": { "heading": "condensed", "body": "system", "weight": "bold" },
        "spacing": "compact", "borderRadius": "xl", "animation": "playful"
      },
      "meta": { "title": "Artist name", "description": "New single out now." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Artist name", "bio": "Genre, city, one line of attitude.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "xl", "verifiedBadge": false },
        { "type": "spotify", "visible": true, "title": "Out now", "spotifyUrl": "", "compact": false },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "Spotify", "url": "" },
            { "title": "Apple Music", "url": "" },
            { "title": "YouTube", "url": "" },
            { "title": "Bandcamp", "url": "" }
          ] },
        { "type": "link", "visible": true, "title": "Tour dates", "badge": "New", "url": "", "style": "filled" },
        { "type": "link", "visible": true, "title": "Merch", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Book me", "subtitle": "Bookings and press", "url": "", "style": "outlined" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [
            { "platform": "spotify", "url": "" },
            { "platform": "instagram", "url": "" },
            { "platform": "tiktok", "url": "" },
            { "platform": "youtube", "url": "" }
          ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Freelancer ───────────────────────────────────────────────────────────────
-- Stays deliberately austere: no gradient, no shadow, mono headings. The archetype whose
-- credibility comes from restraint, and the control that proves the gallery's variety is a
-- choice rather than a coat of paint applied to everything.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Freelancer', 'freelancer',
    'Portfolio up front, availability stated, one way to enquire.',
    TRUE, 40,
    $json${
      "version": "1.0",
      "theme": {
        "style": "minimal", "mode": "dark",
        "background": "#08080A", "backgroundType": "solid",
        "accent": "#F3F1EC", "text": "#F4F4F5", "textSecondary": "#A1A1AA",
        "surface": "#101014", "border": "rgba(255,255,255,0.09)",
        "font": { "heading": "mono", "body": "system", "weight": "medium" },
        "spacing": "normal", "borderRadius": "md", "animation": "none"
      },
      "meta": { "title": "Your name", "description": "Freelance work, currently taking projects." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "What you do, for whom. Two clauses, no adjectives.",
          "avatarShape": "rounded", "layout": "left", "nameSize": "md",
          "badgeText": "Available from next month", "verifiedBadge": false },
        { "type": "featured_link", "visible": true, "title": "See the work",
          "description": "Three case studies beats thirty thumbnails.",
          "ctaText": "Open portfolio", "style": "banner", "url": "" },
        { "type": "heading", "visible": true, "text": "What I can help with", "level": 3, "align": "left", "dividerBelow": true },
        { "type": "link", "visible": true, "title": "Project enquiry", "subtitle": "Fixed scope, fixed price", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Book a paid consult", "subtitle": "60 minutes, straight answers", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Rates and process", "url": "", "style": "minimal" },
        { "type": "quote", "visible": true,
          "text": "One line a client said about working with you. Specific, not flattering.",
          "author": "Client name, company", "style": "default" },
        { "type": "whatsapp", "visible": true, "title": "Message me",
          "phoneNumber": "", "prefilledMessage": "Hi! I saw your page and wanted to talk about a project." },
        { "type": "social_icons", "visible": true, "style": "minimal", "size": "sm",
          "icons": [
            { "platform": "linkedin", "url": "" },
            { "platform": "github", "url": "" },
            { "platform": "email", "url": "" }
          ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Shop ─────────────────────────────────────────────────────────────────────
-- Editorial, light, square corners, a countdown for the offer and a real product block.
-- checkoutUrl is empty for the same reason every other URL is: it is the creator's own
-- checkout and we do not invent one.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Shop', 'store',
    'An offer with a deadline, then the collections people actually browse.',
    TRUE, 50,
    $json${
      "version": "1.0",
      "theme": {
        "style": "editorial", "mode": "light",
        "background": "#FFFFFF", "backgroundType": "gradient",
        "backgroundStops": ["#FFFFFF", "#F2F1EE"],
        "accent": "#111111", "text": "#141414", "textSecondary": "#6E6E73",
        "surface": "#FFFFFF", "border": "rgba(0,0,0,0.10)",
        "font": { "heading": "serif", "body": "system", "weight": "semibold" },
        "spacing": "normal", "borderRadius": "sm", "animation": "subtle"
      },
      "meta": { "title": "Shop name", "description": "Shop the new collection." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Shop name", "bio": "What you sell, and who it is for.",
          "avatarShape": "square", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "announcement", "visible": true, "text": "Free shipping over your threshold", "icon": "truck" },
        { "type": "featured_link", "visible": true, "title": "New in",
          "description": "The collection you want people to see first.",
          "ctaText": "Shop new in", "style": "card", "url": "" },
        { "type": "product", "visible": true, "name": "Your best seller",
          "description": "One sentence on why this one. Not a spec list.",
          "priceMinor": 0, "currency": "USD", "showPrice": false,
          "ctaText": "Buy now", "style": "card", "checkoutUrl": "" },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "Best sellers", "url": "" },
            { "title": "Sale", "url": "" },
            { "title": "Gift cards", "url": "" },
            { "title": "Size guide", "url": "" }
          ] },
        { "type": "faq", "visible": true, "title": "Shipping and returns", "style": "accordion",
          "items": [
            { "question": "How long does delivery take?", "answer": "Give a range and a country. Vague delivery copy is the most common reason a basket is abandoned." },
            { "question": "Can I return it?", "answer": "State the window and who pays the postage." }
          ] },
        { "type": "link", "visible": true, "title": "Track my order", "url": "", "style": "minimal" },
        { "type": "social_icons", "visible": true, "style": "square", "size": "sm",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "website", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Personal ─────────────────────────────────────────────────────────────────
-- The simplest one, and it stays simple. Pill buttons, generous spacing, nothing else.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Personal', 'personal',
    'The simplest one. You, a sentence, and a few links.',
    FALSE, 60,
    $json${
      "version": "1.0",
      "theme": {
        "style": "minimal", "mode": "dark",
        "background": "#0B0B0D", "backgroundType": "gradient",
        "backgroundStops": ["#121216", "#0B0B0D"],
        "accent": "#F3F1EC", "text": "#F4F4F5", "textSecondary": "#A1A1AA",
        "surface": "#141418", "border": "rgba(255,255,255,0.10)",
        "font": { "heading": "system", "body": "system", "weight": "regular" },
        "spacing": "relaxed", "borderRadius": "full", "animation": "subtle"
      },
      "meta": { "title": "Your name", "description": "A few links." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name", "bio": "One sentence. Anything longer gets skipped.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "link", "visible": true, "title": "What I am working on", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Writing", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Say hello", "url": "", "style": "default" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [
            { "platform": "instagram", "url": "" },
            { "platform": "twitter", "url": "" },
            { "platform": "email", "url": "" }
          ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ─────────────────────────────────────────────────────────────────────────────
-- New archetypes.
--
-- Six was too few to be a gallery. It was also the wrong six: every one of them was a
-- creator or a service seller, so anybody arriving with a restaurant, a podcast or a charity
-- had to start from Blank -- and Blank is the option people pick when nothing fits, not the
-- one they want.
--
-- Each of these uses a block the old set never touched, because the reason to have twelve
-- templates rather than twelve palettes is that the SHAPE of the page differs: a restaurant
-- needs a menu and a booking line, a podcast needs an episode that plays.
-- ─────────────────────────────────────────────────────────────────────────────

-- ── Podcast ──────────────────────────────────────────────────────────────────
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Podcast', 'podcast',
    'Newest episode plays on the page, then every app it is on.',
    TRUE, 70,
    $json${
      "version": "1.0",
      "theme": {
        "style": "bold", "mode": "dark",
        "background": "#0C0A10", "backgroundType": "gradient",
        "backgroundStops": ["#161022", "#0C0A10"],
        "accent": "#FFD166", "text": "#F7F5F2", "textSecondary": "#A8A2B0",
        "surface": "rgba(255,255,255,0.05)", "border": "rgba(255,209,102,0.20)",
        "font": { "heading": "condensed", "body": "system", "weight": "bold" },
        "spacing": "normal", "borderRadius": "lg", "animation": "subtle"
      },
      "meta": { "title": "Show name", "description": "A new episode every week." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Show name",
          "bio": "Who it is for and what they get. Not what the show is about -- what it does for them.",
          "avatarShape": "rounded", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "spotify", "visible": true, "title": "Latest episode", "spotifyUrl": "", "compact": true },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "Apple Podcasts", "url": "" },
            { "title": "Spotify", "url": "" },
            { "title": "YouTube", "url": "" },
            { "title": "RSS", "url": "" }
          ] },
        { "type": "email_capture", "visible": true, "title": "Episode notes by email",
          "description": "The links and the one idea worth keeping, every Thursday.",
          "placeholder": "you@email.com", "ctaText": "Join",
          "successMessage": "Done. First one arrives Thursday.", "nameField": false, "style": "card" },
        { "type": "link", "visible": true, "title": "Come on the show", "subtitle": "Guest pitches", "url": "", "style": "outlined" },
        { "type": "link", "visible": true, "title": "Sponsor an episode", "url": "", "style": "default" },
        { "type": "social_icons", "visible": true, "style": "rounded", "size": "md",
          "icons": [
            { "platform": "spotify", "url": "" },
            { "platform": "youtube", "url": "" },
            { "platform": "twitter", "url": "" }
          ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Restaurant ───────────────────────────────────────────────────────────────
-- Earthy and light. The only archetype where WhatsApp is the primary action rather than a
-- fallback: people book a table by message, not by form.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Restaurant', 'restaurant',
    'Menu, hours and a table booking, in that order.',
    TRUE, 80,
    $json${
      "version": "1.0",
      "theme": {
        "style": "earthy", "mode": "light",
        "background": "#FAF7F1", "backgroundType": "gradient",
        "backgroundStops": ["#FCFAF5", "#EFE6D8"],
        "accent": "#7A3E1D", "text": "#211C16", "textSecondary": "#6A6055",
        "surface": "#FFFFFF", "border": "rgba(122,62,29,0.16)",
        "font": { "heading": "serif", "body": "system", "weight": "semibold" },
        "spacing": "normal", "borderRadius": "md", "animation": "none"
      },
      "meta": { "title": "Restaurant name", "description": "Menu, hours and bookings." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Restaurant name",
          "bio": "The kind of food and the kind of room. One line each.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg",
          "location": "Street, city", "verifiedBadge": false },
        { "type": "whatsapp", "visible": true, "title": "Book a table",
          "description": "Message us and we will confirm.",
          "phoneNumber": "", "prefilledMessage": "Hi! I would like a table for " },
        { "type": "link", "visible": true, "title": "See the menu", "url": "", "style": "filled" },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "Order delivery", "url": "" },
            { "title": "Directions", "url": "" },
            { "title": "Set menus", "url": "" },
            { "title": "Private hire", "url": "" }
          ] },
        { "type": "heading", "visible": true, "text": "Opening hours", "level": 3, "align": "left", "dividerBelow": true },
        { "type": "text", "visible": true,
          "content": "Mon to Thu, 12:00 to 22:00. Fri and Sat, 12:00 to 23:30. Sunday, 12:00 to 18:00. Replace with yours -- and keep it accurate, this is the single most-read line on the page.",
          "align": "left", "size": "sm" },
        { "type": "faq", "visible": true, "title": "Good to know", "style": "accordion",
          "items": [
            { "question": "Do you cater for dietary requirements?", "answer": "Say which, and whether to mention it when booking. This is the question you answer most by phone." },
            { "question": "Do you take walk-ins?", "answer": "Say yes or no plainly, and give the quiet times if yes." }
          ] },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "sm",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "website", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Photographer ─────────────────────────────────────────────────────────────
-- The one template built around an image background, which is why the renderer's legibility
-- scrim exists. Gallery first: nobody hires a photographer off a paragraph.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Photographer', 'photographer',
    'The work fills the screen. Enquiries one tap under it.',
    FALSE, 90,
    $json${
      "version": "1.0",
      "theme": {
        "style": "luxury", "mode": "dark",
        "background": "#0A0A0A", "backgroundType": "gradient",
        "backgroundStops": ["#141414", "#000000"],
        "accent": "#E8E2D6", "text": "#F5F3EF", "textSecondary": "#9E9A93",
        "surface": "rgba(255,255,255,0.06)", "border": "rgba(255,255,255,0.14)",
        "font": { "heading": "serif", "body": "system", "weight": "light" },
        "spacing": "relaxed", "borderRadius": "none", "animation": "subtle"
      },
      "meta": { "title": "Your name", "description": "Photography, on commission." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "What you shoot and where. Two words is enough.",
          "avatarShape": "square", "layout": "left", "nameSize": "lg",
          "location": "City, available worldwide", "verifiedBadge": false },
        { "type": "featured_link", "visible": true, "title": "Recent work",
          "description": "Link the one series you want to be hired off. Add your own images to this block once uploaded.",
          "ctaText": "View the series", "style": "banner", "url": "" },
        { "type": "link", "visible": true, "title": "Full portfolio", "url": "", "style": "outlined" },
        { "type": "link", "visible": true, "title": "Enquire about a shoot", "subtitle": "Rates on request", "url": "", "style": "filled" },
        { "type": "link", "visible": true, "title": "Prints", "url": "", "style": "minimal" },
        { "type": "quote", "visible": true,
          "text": "One line from a client or a publication. Attribution matters more than the words.",
          "author": "Publication or client", "style": "default" },
        { "type": "social_icons", "visible": true, "style": "minimal", "size": "sm",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "email", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Fitness ──────────────────────────────────────────────────────────────────
-- Glass surfaces over a saturated gradient. A countdown, because a programme that starts on
-- a date converts differently from one that is always available.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Fitness', 'fitness',
    'Next intake with a deadline, plans underneath, proof at the bottom.',
    FALSE, 100,
    $json${
      "version": "1.0",
      "theme": {
        "style": "glass", "mode": "dark",
        "background": "#06121A", "backgroundType": "animated_gradient",
        "backgroundStops": ["#062A33", "#06121A", "#0B2545"],
        "accent": "#4ADE80", "text": "#F2FBF6", "textSecondary": "#9CB3AD",
        "surface": "rgba(255,255,255,0.08)", "border": "rgba(255,255,255,0.16)",
        "font": { "heading": "condensed", "body": "system", "weight": "bold" },
        "spacing": "compact", "borderRadius": "xl", "animation": "playful"
      },
      "meta": { "title": "Your name", "description": "Training programmes and coaching." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "Who you train and what they achieve. A number in this line does more than a qualification.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "xl",
          "badgeText": "Next intake open", "verifiedBadge": false },
        { "type": "countdown", "visible": true, "title": "Next intake closes",
          "description": "Set the date and the page counts down to it.",
          "targetDate": "", "style": "card", "expiredMessage": "This intake is closed. Join the waitlist below." },
        { "type": "link", "visible": true, "title": "12-week programme", "subtitle": "Training, nutrition, weekly check-in", "url": "", "style": "filled" },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "1:1 coaching", "url": "" },
            { "title": "Free workout", "url": "" },
            { "title": "Meal guide", "url": "" },
            { "title": "Results", "url": "" }
          ] },
        { "type": "testimonials", "visible": true, "columns": 1, "style": "card",
          "testimonials": [
            { "author": "Client name", "role": "12-week programme", "content": "Replace with a specific outcome and how long it took.", "rating": 5 }
          ] },
        { "type": "email_capture", "visible": true, "title": "Join the waitlist",
          "description": "First to know when the next intake opens.",
          "placeholder": "you@email.com", "ctaText": "Notify me",
          "successMessage": "You are on the list.", "nameField": true, "style": "card" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "tiktok", "url": "" }, { "platform": "youtube", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Nonprofit ────────────────────────────────────────────────────────────────
-- Donate is the only filled button on the page. Everything else is deliberately quieter,
-- because a page with four equally loud asks collects fewer donations than one with a single
-- obvious one.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Nonprofit', 'nonprofit',
    'One ask, stated plainly, with the work shown underneath.',
    FALSE, 110,
    $json${
      "version": "1.0",
      "theme": {
        "style": "warm", "mode": "light",
        "background": "#FFFDF8", "backgroundType": "gradient",
        "backgroundStops": ["#FFFFFF", "#FFF4E4"],
        "accent": "#B4530A", "text": "#1E1A15", "textSecondary": "#6B6257",
        "surface": "#FFFFFF", "border": "rgba(180,83,10,0.16)",
        "font": { "heading": "serif", "body": "system", "weight": "medium" },
        "spacing": "relaxed", "borderRadius": "lg", "animation": "none"
      },
      "meta": { "title": "Organisation name", "description": "What we do and how to help." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Organisation name",
          "bio": "What changes because you exist. One sentence, no mission-statement language.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "text", "visible": true,
          "content": "Say what a specific amount buys. \"£25 feeds a family for a week\" raises more than \"every donation helps\", because it turns a decision into a purchase.",
          "align": "center", "size": "md" },
        { "type": "link", "visible": true, "title": "Donate", "subtitle": "Any amount, one tap", "url": "", "style": "filled" },
        { "type": "link", "visible": true, "title": "Volunteer with us", "url": "", "style": "outlined" },
        { "type": "link", "visible": true, "title": "Where the money goes", "url": "", "style": "minimal" },
        { "type": "link", "visible": true, "title": "This year in numbers", "url": "", "style": "minimal" },
        { "type": "email_capture", "visible": true, "title": "Monthly update",
          "description": "One email a month. What happened, and what it cost.",
          "placeholder": "you@email.com", "ctaText": "Subscribe",
          "successMessage": "Thank you. First update at the end of the month.", "nameField": false, "style": "default" },
        { "type": "social_icons", "visible": true, "style": "rounded", "size": "sm",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "linkedin", "url": "" }, { "platform": "website", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

-- ── Event ────────────────────────────────────────────────────────────────────
-- Built around the countdown, which is the whole mechanic of an event page: the page's job
-- changes the day after it happens, and the expired message is what covers that.
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Event', 'event',
    'A countdown, tickets, and everything a guest asks the night before.',
    FALSE, 120,
    $json${
      "version": "1.0",
      "theme": {
        "style": "bold", "mode": "dark",
        "background": "#0B0B12", "backgroundType": "animated_gradient",
        "backgroundStops": ["#2A0B3F", "#0B0B12", "#0B2540"],
        "accent": "#FF5CA8", "text": "#F8F6FB", "textSecondary": "#A9A3B8",
        "surface": "rgba(255,255,255,0.07)", "border": "rgba(255,92,168,0.24)",
        "font": { "heading": "condensed", "body": "system", "weight": "bold" },
        "spacing": "normal", "borderRadius": "lg", "animation": "playful"
      },
      "meta": { "title": "Event name", "description": "Date, place, tickets." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Event name",
          "bio": "One line: what it is and who it is for.",
          "avatarShape": "rounded", "layout": "centered", "nameSize": "xl",
          "location": "Venue, city", "verifiedBadge": false },
        { "type": "countdown", "visible": true, "title": "Doors open in",
          "description": "Set the date and time. The page counts itself down.",
          "targetDate": "", "style": "card",
          "expiredMessage": "That is a wrap. Next date announced soon -- join the list below." },
        { "type": "link", "visible": true, "title": "Get tickets", "badge": "Selling fast", "url": "", "style": "filled" },
        { "type": "link_grid", "visible": true, "columns": "2",
          "links": [
            { "title": "Line-up", "url": "" },
            { "title": "Getting there", "url": "" },
            { "title": "Timings", "url": "" },
            { "title": "House rules", "url": "" }
          ] },
        { "type": "faq", "visible": true, "title": "Before you come", "style": "accordion",
          "items": [
            { "question": "What time should I arrive?", "answer": "Give a time, not a range. People plan travel around this line." },
            { "question": "Is there an age limit?", "answer": "Say it plainly and say what ID counts." },
            { "question": "Can I get a refund?", "answer": "State the policy. Ambiguity here becomes a message you have to answer individually." }
          ] },
        { "type": "email_capture", "visible": true, "title": "Next event, first",
          "description": "We announce dates here before anywhere else.",
          "placeholder": "you@email.com", "ctaText": "Notify me",
          "successMessage": "You are on the list.", "nameField": false, "style": "card" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [ { "platform": "instagram", "url": "" }, { "platform": "tiktok", "url": "" } ] }
      ],
      "footer": { "showPoweredBy": true }
    }$json$::jsonb
)
ON CONFLICT (name) DO UPDATE SET
    archetype = EXCLUDED.archetype, description = EXCLUDED.description,
    is_featured = EXCLUDED.is_featured, sort_order = EXCLUDED.sort_order,
    schema_json = EXCLUDED.schema_json;

COMMIT;
