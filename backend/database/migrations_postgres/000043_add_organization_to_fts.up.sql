-- Add organization to the contacts full-text vector (see 000041): replace the
-- trigger function with one that includes organization, widen the UPDATE OF
-- column list, then recompute existing vectors.
CREATE OR REPLACE FUNCTION contacts_fts_update() RETURNS trigger AS $$
BEGIN
    NEW.fts_vec := to_tsvector('simple_unaccent',
        coalesce(NEW.firstname, '') || ' ' || coalesce(NEW.lastname, '') || ' ' ||
        coalesce(NEW.nickname, '') || ' ' || coalesce(NEW.email, '') || ' ' ||
        coalesce(NEW.phone, '') || ' ' || coalesce(NEW.organization, '') || ' ' ||
        coalesce((SELECT string_agg(e->>'value', ' ') FROM jsonb_array_elements(CASE WHEN NEW.emails IS JSON AND jsonb_typeof(NEW.emails::jsonb) = 'array' THEN NEW.emails::jsonb ELSE '[]'::jsonb END) AS e), '') || ' ' ||
        coalesce((SELECT string_agg(e->>'value', ' ') FROM jsonb_array_elements(CASE WHEN NEW.phones IS JSON AND jsonb_typeof(NEW.phones::jsonb) = 'array' THEN NEW.phones::jsonb ELSE '[]'::jsonb END) AS e), ''));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS contacts_fts_au ON contacts;
CREATE TRIGGER contacts_fts_au BEFORE UPDATE OF firstname, lastname, nickname, email, phone, emails, phones, organization ON contacts
    FOR EACH ROW EXECUTE FUNCTION contacts_fts_update();

UPDATE contacts SET organization = organization;
