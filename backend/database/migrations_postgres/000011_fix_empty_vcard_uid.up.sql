-- Fix contacts with empty vcard_uid (created before BeforeCreate hook was added)
UPDATE contacts 
SET vcard_uid = gen_random_uuid()::text
WHERE vcard_uid IS NULL OR vcard_uid = '';
