-- Hand the note back to vcard_extra as a NOTE property before the column goes.
UPDATE contacts
SET vcard_extra = jsonb_set(
  CASE
    WHEN vcard_extra IS NULL OR vcard_extra = '' OR NOT (vcard_extra IS JSON) THEN '{"properties":{}}'::jsonb
    WHEN jsonb_typeof(vcard_extra::jsonb #> '{properties}') = 'object' THEN vcard_extra::jsonb
    ELSE (vcard_extra::jsonb || '{"properties":{}}'::jsonb)
  END,
  '{properties,NOTE}', jsonb_build_array(jsonb_build_object('Value', note)))::text
WHERE note != '';

UPDATE users
SET enabled_contact_fields = (
  SELECT COALESCE(jsonb_agg(elem ORDER BY ord)::text, '[]') FROM jsonb_array_elements(users.enabled_contact_fields::jsonb) WITH ORDINALITY AS t(elem, ord) WHERE elem #>> '{}' != 'note'
)
WHERE enabled_contact_fields IS NOT NULL AND enabled_contact_fields IS JSON
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(users.enabled_contact_fields::jsonb) elem WHERE elem #>> '{}' = 'note');

ALTER TABLE contacts DROP COLUMN note;
