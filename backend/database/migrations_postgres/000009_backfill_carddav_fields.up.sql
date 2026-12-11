-- Backfill etag for existing contacts that don't have one
-- Format: e-{id}-{updated_at_unix}
UPDATE contacts
SET etag = 'e-' || id::text || '-' || CAST(EXTRACT(EPOCH FROM updated_at) AS BIGINT)::text
WHERE etag IS NULL OR etag = '';

-- Backfill vcard_uid for existing contacts that don't have one
-- Using a UUID-like format based on id to ensure uniqueness
UPDATE contacts
SET vcard_uid = gen_random_uuid()::text
WHERE vcard_uid IS NULL OR vcard_uid = '';
