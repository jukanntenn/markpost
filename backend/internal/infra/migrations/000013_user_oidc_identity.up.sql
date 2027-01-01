-- OpenID Connect sign-in (RFC 2026-01-01-oidc-login): a user is bound to the
-- provider identity that signs in as them by the pair (issuer, subject) —
-- the subject is only unique inside its issuer. NULL on password-only and
-- GitHub-only accounts; the partial index leaves those rows unrestricted.
ALTER TABLE users
    ADD COLUMN oidc_issuer text,
    ADD COLUMN oidc_sub text;

CREATE UNIQUE INDEX idx_users_oidc_identity
    ON users (oidc_issuer, oidc_sub)
    WHERE oidc_sub IS NOT NULL;
