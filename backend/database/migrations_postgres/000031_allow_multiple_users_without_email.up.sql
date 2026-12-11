-- OIDC providers need not supply an email, so several accounts can have an empty one.
-- Postgres equivalent of the SQLite table rebuild: drop the inline UNIQUE
-- constraint on email and replace it with a partial unique index. The rebuilt
-- table's other indexes are recreated here only where the rebuild changed them.
DROP INDEX IF EXISTS idx_users_email;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_email_key;
CREATE UNIQUE INDEX idx_users_email ON users(email) WHERE email <> '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_oidc_subject ON users(oidc_subject, oidc_provider)
    WHERE oidc_subject IS NOT NULL;
