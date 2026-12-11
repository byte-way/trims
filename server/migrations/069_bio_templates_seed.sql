-- 069_bio_templates_seed.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Seed the starter templates.
--
-- WHY THESE MATTER MORE THAN THEY LOOK. Templates are the only path to a finished page
-- that needs no API key, so on a deployment without one they are the product's entire
-- on-ramp. They are also the fallback whenever AI generation is unavailable or refused.
--
-- ── PLACEHOLDER LINKS CARRY NO URL, DELIBERATELY ─────────────────────────────
-- Every link block here has a real title and an EMPTY url. It is tempting to seed
-- https://example.com so the template looks complete, and that would be a bug: SaveSchema
-- provisions a real TRIMS short link for every non-empty destination, so using a template
-- would mint half a dozen tracked links pointing at example.com. They would appear in the
-- user's link list, in their analytics, and in their plan quota, for pages they had not
-- finished writing.
--
-- An empty url renders as non-interactive text rather than a dead button (see LinkBlock),
-- which reads as "fill this in" instead of "this is broken", and provisionLinks skips it
-- entirely. So the template is a shape to fill, and it costs nothing until it is real.
--
-- ── COLOUR VARIES, SHAPE DOES NOT ────────────────────────────────────────────
-- Each template picks its own palette from the TRIMS tokens outward, but spacing, radius
-- and animation stay in the fixed vocabularies. A template changes how a page feels, never
-- what a page is, which is the same rule the theme system enforces everywhere else.
--
-- ── RE-RUNNABLE, AND UPDATES IN PLACE ────────────────────────────────────────
-- Keyed on name via a unique index, with ON CONFLICT DO UPDATE. Templates are content, so
-- a later deploy that improves one should replace it rather than insert a duplicate that
-- silently competes with the original in the gallery.
--
-- Every schema below is asserted against PageSchema.Validate by
-- internal/biomig.TestSeededTemplatesValidate. That test is load-bearing: a template that
-- fails validation makes CreatePage fail with a message about the user's input, for a
-- problem that is entirely ours.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- The natural key for the upsert. Templates are addressed by name in the gallery and two
-- rows sharing one name is never intended.
CREATE UNIQUE INDEX IF NOT EXISTS idx_bio_templates_name ON bio_templates(name);

-- ── Creator ──────────────────────────────────────────────────────────────────
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Creator', 'creator',
    'Latest upload up top, then the places people can follow you.',
    TRUE, 10,
    $json${
      "version": "1.0",
      "theme": {
        "style": "bold", "mode": "dark",
        "background": "#0A0A0C", "backgroundType": "solid",
        "accent": "#F3F1EC", "text": "#F4F4F5", "textSecondary": "#A1A1AA",
        "surface": "#15151A", "border": "rgba(255,255,255,0.10)",
        "font": { "heading": "system", "body": "system", "weight": "semibold" },
        "spacing": "normal", "borderRadius": "lg", "animation": "subtle"
      },
      "meta": { "title": "Your name", "description": "Everything I make, in one place." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Your name",
          "bio": "What you make, in one line. The clearer this is, the more taps everything below gets.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "featured_link", "visible": true, "title": "Watch the latest video",
          "description": "Put the thing you most want people to see here.",
          "ctaText": "Watch now", "style": "card", "url": "" },
        { "type": "link", "visible": true, "title": "Join the newsletter", "subtitle": "One email a week", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Shop my presets", "url": "", "style": "default" },
        { "type": "link", "visible": true, "title": "Work with me", "badge": "Open", "url": "", "style": "outlined" },
        { "type": "divider", "visible": true, "style": "line" },
        { "type": "social_icons", "visible": true, "style": "circle", "size": "md",
          "icons": [
            { "platform": "instagram", "url": "" },
            { "platform": "youtube", "url": "" },
            { "platform": "tiktok", "url": "" }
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
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Coach', 'coach',
    'A clear promise, then one obvious way to book you.',
    TRUE, 20,
    $json${
      "version": "1.0",
      "theme": {
        "style": "warm", "mode": "light",
        "background": "#FBF9F6", "backgroundType": "solid",
        "accent": "#1F1D1A", "text": "#1A1A1A", "textSecondary": "#6B665F",
        "surface": "#FFFFFF", "border": "rgba(0,0,0,0.10)",
        "font": { "heading": "system", "body": "system", "weight": "medium" },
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
        { "type": "link", "visible": true, "title": "Read client results", "url": "", "style": "outlined" },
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
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Musician', 'musician',
    'New release first, every streaming service one tap away.',
    FALSE, 30,
    $json${
      "version": "1.0",
      "theme": {
        "style": "neon", "mode": "dark",
        "background": "linear-gradient(180deg, #0B0713 0%, #08080A 60%)", "backgroundType": "gradient",
        "accent": "#C6B4FF", "text": "#F6F5FF", "textSecondary": "#A29CC0",
        "surface": "#151122", "border": "rgba(198,180,255,0.16)",
        "font": { "heading": "system", "body": "system", "weight": "bold" },
        "spacing": "compact", "borderRadius": "xl", "animation": "playful"
      },
      "meta": { "title": "Artist name", "description": "New single out now." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Artist name", "bio": "Genre, city, one line of attitude.",
          "avatarShape": "circle", "layout": "centered", "nameSize": "lg", "verifiedBadge": false },
        { "type": "featured_link", "visible": true, "title": "New single out now",
          "description": "Name the track. Say where to hear it.",
          "ctaText": "Listen", "style": "card", "url": "" },
        { "type": "link_grid", "visible": true, "columns": 2,
          "links": [
            { "title": "Spotify", "url": "" },
            { "title": "Apple Music", "url": "" },
            { "title": "YouTube", "url": "" },
            { "title": "Bandcamp", "url": "" }
          ] },
        { "type": "link", "visible": true, "title": "Tour dates", "badge": "New", "url": "", "style": "outlined" },
        { "type": "link", "visible": true, "title": "Merch", "url": "", "style": "default" },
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
        "font": { "heading": "system", "body": "system", "weight": "regular" },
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
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Shop', 'store',
    'An offer at the top, then the collections people actually browse.',
    FALSE, 50,
    $json${
      "version": "1.0",
      "theme": {
        "style": "editorial", "mode": "light",
        "background": "#FFFFFF", "backgroundType": "solid",
        "accent": "#111111", "text": "#141414", "textSecondary": "#6E6E73",
        "surface": "#F6F6F4", "border": "rgba(0,0,0,0.09)",
        "font": { "heading": "system", "body": "system", "weight": "semibold" },
        "spacing": "normal", "borderRadius": "sm", "animation": "subtle"
      },
      "meta": { "title": "Shop name", "description": "Shop the new collection." },
      "sections": [
        { "type": "profile", "visible": true, "name": "Shop name", "bio": "What you sell, and who it is for.",
          "avatarShape": "square", "layout": "centered", "nameSize": "md", "verifiedBadge": false },
        { "type": "text", "visible": true, "content": "Free shipping over your threshold. Say the offer plainly here.",
          "align": "center", "size": "sm" },
        { "type": "featured_link", "visible": true, "title": "New in",
          "description": "The collection you want people to see first.",
          "ctaText": "Shop new in", "style": "card", "url": "" },
        { "type": "link_grid", "visible": true, "columns": 2,
          "links": [
            { "title": "Best sellers", "url": "" },
            { "title": "Sale", "url": "" },
            { "title": "Gift cards", "url": "" },
            { "title": "Size guide", "url": "" }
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
INSERT INTO bio_templates (name, archetype, description, is_featured, sort_order, schema_json)
VALUES (
    'Personal', 'personal',
    'The simplest one. You, a sentence, and a few links.',
    FALSE, 60,
    $json${
      "version": "1.0",
      "theme": {
        "style": "minimal", "mode": "dark",
        "background": "#08080A", "backgroundType": "solid",
        "accent": "#F3F1EC", "text": "#F4F4F5", "textSecondary": "#A1A1AA",
        "surface": "#101014", "border": "rgba(255,255,255,0.09)",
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

COMMIT;
