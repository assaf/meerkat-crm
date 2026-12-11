-- Restore the custom field key for any contact currently marked deceased
-- (best-effort: any deceased contact without a full date is restored as "yes").
UPDATE contacts
SET custom_fields = ((COALESCE(NULLIF(custom_fields, ''), '{}'))::jsonb
    || jsonb_build_object('Deceased', CASE WHEN deceased_date != '' THEN deceased_date ELSE 'yes' END))::text
WHERE is_deceased = true;

UPDATE users
SET custom_field_names = ((COALESCE(NULLIF(custom_field_names, ''), '[]'))::jsonb || '["Deceased"]'::jsonb)::text
WHERE EXISTS (
    SELECT 1 FROM contacts WHERE contacts.user_id = users.id AND contacts.is_deceased = true
)
AND NOT EXISTS (
    SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(users.custom_field_names, ''), '[]')::jsonb) elem WHERE elem #>> '{}' = 'Deceased'
);

UPDATE contacts SET is_deceased = false, deceased_date = '' WHERE is_deceased = true;
