-- M4 Moderators (ADR-0011, m4-design). Invite tokens are stored as SHA-256 only. Pending imports
-- hold a Twitch user id and display name of a person who has not used auc yet: kept 30 days.

-- +goose Up
CREATE TABLE moderator_grants (
    id             uuid PRIMARY KEY,                       -- UUIDv7
    streamer_id    uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    user_id        uuid REFERENCES users (id) ON DELETE CASCADE,   -- NULL while pending
    twitch_user_id text CONSTRAINT moderator_grants_twitch_id_format CHECK (twitch_user_id ~ '^[0-9]{1,32}$'),
    pending_name   text CONSTRAINT moderator_grants_pending_name_len CHECK (char_length(pending_name) <= 64),
    source         text NOT NULL CONSTRAINT moderator_grants_source_check CHECK (source IN ('invite','twitch')),
    preset         text NOT NULL CONSTRAINT moderator_grants_preset_check
                   CHECK (preset IN ('helper','moderator','cohost','custom')),
    permissions    integer NOT NULL CONSTRAINT moderator_grants_permissions_check CHECK (permissions >= 0),
    status         text NOT NULL CONSTRAINT moderator_grants_status_check CHECK (status IN ('pending','active')),
    version        integer NOT NULL DEFAULT 1 CONSTRAINT moderator_grants_version_positive CHECK (version > 0),
    expires_at     timestamptz,                            -- pending only
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    activated_at   timestamptz,
    CONSTRAINT moderator_grants_user_key UNIQUE (streamer_id, user_id),
    CONSTRAINT moderator_grants_twitch_key UNIQUE (streamer_id, twitch_user_id),
    CONSTRAINT moderator_grants_pending_shape CHECK (
        (status = 'pending') = (user_id IS NULL)
        AND (status <> 'pending' OR (twitch_user_id IS NOT NULL AND expires_at IS NOT NULL))),
    CONSTRAINT moderator_grants_not_self CHECK (user_id IS DISTINCT FROM streamer_id)
);
CREATE INDEX moderator_grants_user_idx ON moderator_grants (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX moderator_grants_pending_idx ON moderator_grants (twitch_user_id) WHERE status = 'pending';
CREATE INDEX moderator_grants_expires_idx ON moderator_grants (expires_at) WHERE status = 'pending';

CREATE TABLE moderator_invites (
    id          uuid PRIMARY KEY,
    streamer_id uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    token_hash  bytea NOT NULL CONSTRAINT moderator_invites_token_hash_len CHECK (octet_length(token_hash) = 32),
    preset      text NOT NULL CONSTRAINT moderator_invites_preset_check
                CHECK (preset IN ('helper','moderator','cohost','custom')),
    permissions integer NOT NULL CONSTRAINT moderator_invites_permissions_check CHECK (permissions >= 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    used_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    revoked_at  timestamptz,
    CONSTRAINT moderator_invites_token_key UNIQUE (token_hash),
    CONSTRAINT moderator_invites_one_end CHECK (used_at IS NULL OR revoked_at IS NULL)
);
CREATE INDEX moderator_invites_streamer_idx ON moderator_invites (streamer_id, created_at DESC);
CREATE INDEX moderator_invites_expires_idx ON moderator_invites (expires_at);

-- First seq of the command that produced the event (log grouping and "undo this action").
-- NULL for events written before M4; the log falls back to (client_user_id, client_cmd_id).
ALTER TABLE auction_events ADD COLUMN cmd_seq bigint;

-- +goose Down
ALTER TABLE auction_events DROP COLUMN cmd_seq;
DROP TABLE moderator_invites;
DROP TABLE moderator_grants;
