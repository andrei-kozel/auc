-- Viewer personal data lives here and nowhere else (ADR-0004, ADR-0013).
-- Auction events and snapshots reference participant_id and bid_id; nicknames and bid
-- messages are joined in when DTOs are built. A GDPR erasure updates these two tables only,
-- so the event log is never edited.

-- +goose Up
CREATE TABLE participants (
    id              uuid PRIMARY KEY,                 -- UUIDv7
    streamer_id     uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    source          text NOT NULL,                    -- twitch, donationalerts, manual, ...
    source_user_key text NOT NULL,                    -- provider user id, or a normalised name
    nickname        text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    erased_at       timestamptz,                      -- set when the nickname became "Anonymous"
    CONSTRAINT participants_identity_key UNIQUE (streamer_id, source, source_user_key)
);
-- Erasure "everywhere" resolves one source identity across all streamers.
CREATE INDEX participants_source_identity_idx ON participants (source, source_user_key);

-- Bid messages, kept 12 months from receipt and deleted by the retention job (ADR-0013 §3).
CREATE TABLE bid_texts (
    bid_id         uuid PRIMARY KEY,
    streamer_id    uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    participant_id uuid NOT NULL REFERENCES participants (id) ON DELETE CASCADE,
    message        text NOT NULL,
    received_at    timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL,
    CONSTRAINT bid_texts_expiry_check CHECK (expires_at > received_at)
);
CREATE INDEX bid_texts_participant_id_idx ON bid_texts (participant_id);
CREATE INDEX bid_texts_expires_at_idx ON bid_texts (expires_at);

-- +goose Down
DROP TABLE bid_texts;
DROP TABLE participants;
