-- +goose Up

-- Invitations are organization-scoped. Only a hash of the high-entropy
-- one-time token is persisted; the plaintext token is returned once by the
-- application service and must never be logged or stored.
CREATE TABLE tenancy.invitations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE RESTRICT,

    email VARCHAR(254) NOT NULL,

    role_id UUID NOT NULL,
    scope_type TEXT NOT NULL DEFAULT 'organization'
        CHECK (scope_type = 'organization'),

    token_hash BYTEA NOT NULL,

    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'accepted', 'revoked', 'expired')),

    invited_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,
    accepted_by_user_id UUID
        REFERENCES identity.users(id) ON DELETE RESTRICT,
    revoked_by_user_id UUID
        REFERENCES identity.users(id) ON DELETE RESTRICT,

    expires_at TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    expired_at TIMESTAMPTZ,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT fk_invitations_organization_role
        FOREIGN KEY (role_id, scope_type)
        REFERENCES iam.roles(id, scope_type)
        ON DELETE RESTRICT,

    CONSTRAINT ck_invitations_email_normalized
        CHECK (
            email = LOWER(BTRIM(email))
            AND CHAR_LENGTH(email) BETWEEN 3 AND 254
            AND POSITION('@' IN email) > 1
            AND email !~ '[[:space:]]'
        ),

    CONSTRAINT ck_invitations_token_hash_length
        CHECK (OCTET_LENGTH(token_hash) = 32),

    CONSTRAINT ck_invitations_expiry_after_creation
        CHECK (expires_at > created_at),

    -- Small tolerance accounts for the application timestamp being captured
    -- immediately before the INSERT transaction reaches PostgreSQL.
    CONSTRAINT ck_invitations_maximum_lifetime
        CHECK (expires_at <= created_at + INTERVAL '7 days 1 minute'),

    CONSTRAINT ck_invitations_terminal_state
        CHECK (
            (
                status = 'pending'
                AND accepted_by_user_id IS NULL
                AND accepted_at IS NULL
                AND revoked_by_user_id IS NULL
                AND revoked_at IS NULL
                AND expired_at IS NULL
            )
            OR
            (
                status = 'accepted'
                AND accepted_by_user_id IS NOT NULL
                AND accepted_at IS NOT NULL
                AND accepted_at <= expires_at
                AND revoked_by_user_id IS NULL
                AND revoked_at IS NULL
                AND expired_at IS NULL
            )
            OR
            (
                status = 'revoked'
                AND accepted_by_user_id IS NULL
                AND accepted_at IS NULL
                AND revoked_by_user_id IS NOT NULL
                AND revoked_at IS NOT NULL
                AND expired_at IS NULL
            )
            OR
            (
                status = 'expired'
                AND accepted_by_user_id IS NULL
                AND accepted_at IS NULL
                AND revoked_by_user_id IS NULL
                AND revoked_at IS NULL
                AND expired_at IS NOT NULL
                AND expired_at >= expires_at
            )
        )
);

-- At most one unexpired/pending invitation per organization and normalized
-- email. The repository first transitions stale pending rows to expired so a
-- new invitation can be created after the previous invitation expires.
CREATE UNIQUE INDEX uq_invitations_pending_org_email
    ON tenancy.invitations (organization_id, email)
    WHERE status = 'pending';

-- A token hash must identify exactly one invitation.
CREATE UNIQUE INDEX uq_invitations_token_hash
    ON tenancy.invitations (token_hash);

CREATE INDEX idx_invitations_org_id_id
    ON tenancy.invitations (organization_id, id);

CREATE INDEX idx_invitations_pending_expiry
    ON tenancy.invitations (expires_at, id)
    WHERE status = 'pending';

CREATE INDEX idx_invitations_invited_by
    ON tenancy.invitations (invited_by_user_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS tenancy.invitations;
