-- 073_bio_template_art_direction.sql
--
-- Add the decorative layer that makes the twelve presets visually distinct.
--
-- 072 is already checksummed in production and MUST NOT be edited. It established the
-- templates and their palettes; this migration adds a fixed pattern key and a generated
-- profile treatment to each schema.
--
-- Pattern and avatarFallback are vocabulary KEYS, not CSS or markup. The renderer owns the
-- implementation. That is how the gallery gets real art direction without allowing a user,
-- stored template or model response to inject background-image or HTML on the public origin.
--
-- jsonb_set updates only these two fields. Every block, destination and piece of copy from
-- 072 remains byte-for-byte equivalent.

BEGIN;

WITH presets(name, pattern, avatar_fallback) AS (
  VALUES
    ('Creator'::text,      'mesh'::text,    'spark'::text),
    ('Coach',              'paper',         'initials'),
    ('Musician',           'rays',          'rings'),
    ('Freelancer',         'grid',          'initials'),
    ('Shop',               'checker',       'spark'),
    ('Personal',           'dots',          'initials'),
    ('Podcast',            'waves',         'rings'),
    ('Restaurant',         'paper',         'initials'),
    ('Photographer',       'grid',          'initials'),
    ('Fitness',            'bubbles',       'spark'),
    ('Nonprofit',          'aura',          'initials'),
    ('Event',              'stars',         'spark')
)
UPDATE bio_templates AS template
   SET schema_json = jsonb_set(
         jsonb_set(
           template.schema_json,
           '{theme,pattern}',
           to_jsonb(presets.pattern),
           true
         ),
         '{sections,0,avatarFallback}',
         to_jsonb(presets.avatar_fallback),
         true
       )
  FROM presets
 WHERE template.name = presets.name;

COMMIT;
