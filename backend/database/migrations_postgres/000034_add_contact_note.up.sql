-- contacts.note is free text about a contact, mapped both ways to the vCard NOTE property.
-- NOTE used to be unmapped, so values that arrived over CardDAV or a VCF import sit in
-- the hidden vcard_extra blob. Move them into the new column and strip them from
-- vcard_extra: ContactToVCard skips mapped properties found there, so a NOTE left
-- behind would no longer be exported and the next sync would delete it on the phone.
--
-- Several NOTE properties (vCard allows it, clients rarely write it) are joined with a
-- blank line, the same as VCardToContact does. Values are capped at the column's
-- 5000-character limit, or every later edit of the contact would fail validation. A
-- card whose NOTEs are all blank yields NULL from group_concat, hence the COALESCE.
-- Whitespace is trimmed like strings.TrimSpace in noteFromCard (tabs and line breaks
-- too; SQLite's trim() alone strips only spaces), also after the cut.
-- vcard_extra holds the value as go-vcard decoded it, which still contains the "\;"
-- escape; it is undone here exactly as noteFromCard does for new cards.
ALTER TABLE contacts ADD COLUMN note TEXT DEFAULT '' NOT NULL;

UPDATE contacts
SET note = COALESCE(btrim(substr((
  SELECT string_agg(value_text, chr(10) || chr(10))
  FROM (
    SELECT btrim(replace(elem->>'Value', '\;', ';'), ' ' || chr(9) || chr(10) || chr(13)) AS value_text
    FROM jsonb_array_elements(vcard_extra::jsonb #> '{properties,NOTE}') WITH ORDINALITY AS t(elem, ord)
    WHERE btrim(COALESCE(elem->>'Value', ''), ' ' || chr(9) || chr(10) || chr(13)) != ''
    ORDER BY ord
  )
), 1, 5000), ' ' || chr(9) || chr(10) || chr(13)), '')
WHERE vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,NOTE}') END) = 'array';

UPDATE contacts
SET vcard_extra = ((vcard_extra::jsonb #- '{properties,NOTE}'))::text
WHERE vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,NOTE}') END) IS NOT NULL;

-- Users who saved their own field selection would not see the new field, so a note
-- that comes from their phone, now or with a later sync, would still look lost (the
-- symptom of #290). Unlike a field users type into, the note is filled by sync, so the
-- field is switched on for every saved selection. An empty selection is a deliberate
-- choice to show no extended fields and is left alone. NULL selections get the
-- frontend defaults, which include it.
UPDATE users
SET enabled_contact_fields = ((enabled_contact_fields::jsonb || '["note"]'::jsonb))::text
WHERE enabled_contact_fields IS NOT NULL AND enabled_contact_fields IS JSON
  AND (CASE WHEN enabled_contact_fields IS JSON THEN jsonb_typeof(enabled_contact_fields::jsonb) END) = 'array'
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(users.enabled_contact_fields::jsonb))
  AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(users.enabled_contact_fields::jsonb) elem WHERE elem #>> '{}' = 'note');
