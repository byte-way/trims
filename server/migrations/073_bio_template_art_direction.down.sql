-- 073_bio_template_art_direction.down.sql
-- Remove only the two fields introduced by 073. Template content from 072 survives.

BEGIN;

UPDATE bio_templates
   SET schema_json = (schema_json #- '{theme,pattern}') #- '{sections,0,avatarFallback}'
 WHERE name IN (
   'Creator', 'Coach', 'Musician', 'Freelancer', 'Shop', 'Personal',
   'Podcast', 'Restaurant', 'Photographer', 'Fitness', 'Nonprofit', 'Event'
 );

COMMIT;
