-- Restore the plain UNIQUE constraint on email (fails if duplicate empty
-- emails exist, matching the SQLite rebuild's constraint).
DROP INDEX IF EXISTS idx_users_oidc_subject;
DROP INDEX IF EXISTS idx_users_email;
CREATE INDEX idx_users_email ON users(email);
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
CREATE INDEX idx_users_deleted_at ON users(deleted_at);
CREATE INDEX idx_users_username ON users(username);
CREATE INDEX idx_users_password_reset_token_hash ON users(password_reset_token_hash);
