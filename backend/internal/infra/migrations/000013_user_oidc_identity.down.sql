DROP INDEX IF EXISTS idx_users_oidc_identity;
ALTER TABLE users DROP COLUMN oidc_sub, DROP COLUMN oidc_issuer;
