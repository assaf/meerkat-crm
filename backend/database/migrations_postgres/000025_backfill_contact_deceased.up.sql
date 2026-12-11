-- Backfill is_deceased for any contact with a "Deceased" custom field
-- (set by the old Monica-import path). Value is either "yes" (date
-- unknown) or a Meerkat-format date string ("YYYY-MM-DD" or "--MM-DD",
-- the latter of which cannot be represented in deceased_date and is
-- dropped, leaving is_deceased true with no date).
--
-- Custom fields are free-text and user-editable (not exclusively
-- Monica-import output), so we only match values within the documented
-- "Deceased" value domain: "yes", a full YYYY-MM-DD date, or a
-- year-unknown --MM-DD date. Values like "no" or "" must NOT mark a
-- contact deceased.
UPDATE contacts
SET is_deceased = true,
    deceased_date = CASE
        WHEN (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
            THEN (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END)
        ELSE ''
    END
WHERE custom_fields IS JSON
  AND ((CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) = 'yes'
       OR (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
       OR (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) ~ '^--[0-9]{2}-[0-9]{2}$');

-- Remove the now-redundant custom field key.
UPDATE contacts
SET custom_fields = ((custom_fields::jsonb #- '{Deceased}'))::text
WHERE custom_fields IS JSON
  AND ((CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) = 'yes'
       OR (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
       OR (CASE WHEN custom_fields IS JSON THEN custom_fields::jsonb ->> 'Deceased' END) ~ '^--[0-9]{2}-[0-9]{2}$');

-- Remove the stale "Deceased" entry from each user's custom_field_names
-- list so the contact-detail UI stops offering a free-text "Deceased"
-- field that duplicates/contradicts the new structured is_deceased field.
UPDATE users
SET custom_field_names = (
    SELECT COALESCE(jsonb_agg(elem ORDER BY ord)::text, '[]') FROM jsonb_array_elements(users.custom_field_names::jsonb) WITH ORDINALITY AS t(elem, ord) WHERE elem #>> '{}' <> 'Deceased'
)
WHERE custom_field_names IS JSON
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(users.custom_field_names::jsonb) elem WHERE elem #>> '{}' = 'Deceased');
