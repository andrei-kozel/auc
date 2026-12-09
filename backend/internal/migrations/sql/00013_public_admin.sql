-- M5 Public pages, dashboard and admin (m5-design §2). Read models hold ids only; nicknames
-- are joined from participants at read time, so erasure never edits them (ADR-0013, V4, V7).

-- +goose Up
ALTER TABLE users
    ADD COLUMN blocked_at     timestamptz,
    ADD COLUMN blocked_reason text CONSTRAINT users_blocked_reason_len CHECK (char_length(blocked_reason) <= 500);

-- Admin sessions live on the admin host with their own cookie (m5-design §7.2).
ALTER TABLE sessions ADD COLUMN kind text NOT NULL DEFAULT 'app'
    CONSTRAINT sessions_kind_check CHECK (kind IN ('app', 'admin'));

ALTER TABLE auctions
    ADD COLUMN public_hidden     boolean NOT NULL DEFAULT false,
    ADD COLUMN history_version   smallint,     -- NULL = not projected yet
    ADD COLUMN participant_count integer;      -- set by the projection
CREATE INDEX auctions_public_idx ON auctions (streamer_id, ended_at DESC, id DESC)
    WHERE status = 'ended' AND NOT public_hidden;
CREATE INDEX auctions_public_type_idx ON auctions (streamer_id, type, ended_at DESC, id DESC)
    WHERE status = 'ended' AND NOT public_hidden;
CREATE INDEX auctions_projection_idx ON auctions (ended_at) WHERE status = 'ended';

-- Exact, case-insensitive nickname lookups (public filter, dashboard search, admin).
CREATE INDEX participants_nickname_idx ON participants (streamer_id, lower(nickname) text_pattern_ops);

CREATE TABLE public_settings (
    streamer_id         uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version             integer NOT NULL CONSTRAINT public_settings_version_positive CHECK (version > 0),
    private             boolean NOT NULL DEFAULT false,
    show_nicknames      boolean NOT NULL DEFAULT false,  -- ADR-0013 §6: off by default
    show_live_totals    boolean NOT NULL DEFAULT true,   -- PD5-2
    show_history_totals boolean NOT NULL DEFAULT false,  -- PD5-2 (Q18)
    profanity_filter    boolean NOT NULL DEFAULT true,
    updated_at          timestamptz NOT NULL DEFAULT now()
);

-- Nicknames and lot names hidden from public pages, by the streamer or by an admin (report).
CREATE TABLE public_redactions (
    id             uuid PRIMARY KEY,
    streamer_id    uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    kind           text NOT NULL CONSTRAINT public_redactions_kind_check CHECK (kind IN ('participant', 'lot')),
    participant_id uuid,
    auction_id     uuid,
    lot_id         uuid,
    by_admin       boolean NOT NULL DEFAULT false,      -- the streamer cannot lift an admin's
    created_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT public_redactions_shape CHECK (
        (kind = 'participant' AND participant_id IS NOT NULL AND auction_id IS NULL AND lot_id IS NULL)
     OR (kind = 'lot' AND participant_id IS NULL AND auction_id IS NOT NULL AND lot_id IS NOT NULL)),
    CONSTRAINT public_redactions_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT public_redactions_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX public_redactions_participant_key ON public_redactions (streamer_id, participant_id) WHERE kind = 'participant';
CREATE UNIQUE INDEX public_redactions_lot_key ON public_redactions (auction_id, lot_id) WHERE kind = 'lot';

-- Read models (§2.2). Rows of an auction are replaced as a whole by history.project.
CREATE TABLE history_lots (
    auction_id   uuid NOT NULL,
    lot_id       uuid NOT NULL,
    streamer_id  uuid NOT NULL,
    ended_at     timestamptz NOT NULL,
    number       integer NOT NULL,
    name         text NOT NULL,
    type         text NOT NULL,            -- lot.Type, else the auction's type
    links        jsonb NOT NULL DEFAULT '[]',
    lot_key      text NOT NULL CONSTRAINT history_lots_key_len CHECK (octet_length(lot_key) <= 300),
    total        bigint NOT NULL,
    effective    bigint NOT NULL,
    place        integer NOT NULL CONSTRAINT history_lots_place_positive CHECK (place > 0),
    won          boolean NOT NULL,
    bid_count    integer NOT NULL,
    bidder_count integer NOT NULL,
    PRIMARY KEY (auction_id, lot_id),
    CONSTRAINT history_lots_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_lots_key_idx ON history_lots (streamer_id, type, lot_key);
CREATE INDEX history_lots_place_idx ON history_lots (auction_id, place);

CREATE TABLE history_bids (
    auction_id      uuid NOT NULL,
    bid_id          uuid NOT NULL,
    streamer_id     uuid NOT NULL,
    lot_id          uuid NOT NULL,
    participant_id  uuid NOT NULL,
    text_key        uuid NOT NULL,
    source          text NOT NULL,
    amount          bigint NOT NULL,       -- may be negative (manual set-amount correction)
    original_amount bigint,
    currency        text,
    staff           boolean NOT NULL,
    created_at      timestamptz NOT NULL,
    ended_at        timestamptz NOT NULL,
    PRIMARY KEY (auction_id, bid_id),
    CONSTRAINT history_bids_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT history_bids_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_bids_participant_idx ON history_bids (streamer_id, participant_id, created_at DESC, bid_id DESC);
CREATE INDEX history_bids_time_idx ON history_bids (streamer_id, ended_at, created_at);

CREATE TABLE history_participants (
    auction_id     uuid NOT NULL,
    participant_id uuid NOT NULL,
    streamer_id    uuid NOT NULL,
    ended_at       timestamptz NOT NULL,
    auction_type   text NOT NULL,
    bids           integer NOT NULL,       -- distinct text_key
    amount         bigint NOT NULL,
    lots           integer NOT NULL,
    won            boolean NOT NULL,       -- has a bid record in the winning lot
    staff          boolean NOT NULL,
    PRIMARY KEY (auction_id, participant_id),
    CONSTRAINT history_participants_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT history_participants_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_participants_streamer_idx ON history_participants (streamer_id, participant_id, ended_at DESC);
CREATE INDEX history_participants_time_idx ON history_participants (streamer_id, ended_at) WHERE NOT staff;

-- Cloudflare purge queue, coalesced per tag (m5-design §4.3).
-- claim_id / claimed_at let the purge job send Cloudflare requests outside a DB transaction
-- without blocking concurrent Queue writes; re-queuing clears claim_id so the tag stays queued.
CREATE TABLE cdn_purges (
    tag        text PRIMARY KEY CONSTRAINT cdn_purges_tag_len CHECK (char_length(tag) BETWEEN 1 AND 64),
    queued_at  timestamptz NOT NULL DEFAULT now(),
    claim_id   uuid,
    claimed_at timestamptz
);

-- Plans before M9 (ADR-0012, revised M5): admin grants and trials; M9 adds subscriptions.
CREATE TABLE plan_overrides (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL CONSTRAINT plan_overrides_kind_check CHECK (kind IN ('grant', 'trial')),
    plan       text NOT NULL CONSTRAINT plan_overrides_plan_check CHECK (plan IN ('free', 'pro')),
    starts_at  timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,                      -- NULL = no end
    reason     text NOT NULL CONSTRAINT plan_overrides_reason_len CHECK (char_length(reason) BETWEEN 1 AND 500),
    created_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    revoked_by uuid REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT plan_overrides_period CHECK (expires_at IS NULL OR expires_at > starts_at)
);
CREATE INDEX plan_overrides_user_idx ON plan_overrides (user_id, created_at DESC) WHERE revoked_at IS NULL;

-- Public Report link (security.md "Reports"). No reporter IP or identity is stored.
CREATE TABLE reports (
    id          uuid PRIMARY KEY,
    streamer_id uuid REFERENCES streamers (user_id) ON DELETE CASCADE,
    target_kind text NOT NULL CONSTRAINT reports_target_kind_check
                CHECK (target_kind IN ('page', 'live', 'auction', 'lot', 'nickname')),
    auction_id  uuid,                           -- no FK: the report outlives a deleted auction
    lot_number  integer,
    target_text text CONSTRAINT reports_target_text_len CHECK (char_length(target_text) <= 200),
    category    text NOT NULL CONSTRAINT reports_category_check
                CHECK (category IN ('offensive', 'impersonation', 'other')),
    message     text NOT NULL DEFAULT '' CONSTRAINT reports_message_len CHECK (char_length(message) <= 1000),
    locale      text NOT NULL DEFAULT 'en' CONSTRAINT reports_locale_check CHECK (locale IN ('en', 'ru')),
    status      text NOT NULL DEFAULT 'open' CONSTRAINT reports_status_check CHECK (status IN ('open', 'actioned', 'dismissed')),
    resolution  text CONSTRAINT reports_resolution_check
                CHECK (resolution IN ('dismiss', 'hide_lot_name', 'hide_nickname', 'block_streamer')),
    resolved_by uuid REFERENCES users (id) ON DELETE SET NULL,
    resolved_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT reports_resolved_shape CHECK ((status = 'open') = (resolved_at IS NULL))
);
CREATE INDEX reports_open_idx ON reports (created_at) WHERE status = 'open';
CREATE INDEX reports_target_idx ON reports (streamer_id, target_kind, auction_id, lot_number);
CREATE INDEX reports_closed_idx ON reports (resolved_at) WHERE status <> 'open';

-- Privacy requests (ADR-0013 §2). Personal fields are nulled 30 days after closing (PD5-18).
CREATE TABLE privacy_requests (
    id                uuid PRIMARY KEY,
    kind              text NOT NULL CONSTRAINT privacy_requests_kind_check CHECK (kind IN ('erasure', 'access')),
    status            text NOT NULL DEFAULT 'open' CONSTRAINT privacy_requests_status_check
                      CHECK (status IN ('open', 'running', 'done', 'rejected', 'failed')),
    status_token_hash bytea NOT NULL CONSTRAINT privacy_requests_token_len CHECK (octet_length(status_token_hash) = 32),
    handles           text[],                       -- ≤ 10, as typed
    nicknames         text[],                       -- ≤ 10, as typed
    details           text CONSTRAINT privacy_requests_details_len CHECK (char_length(details) <= 1000),
    twitch_user_id    text,                         -- proven by logging in (PD5-15)
    requester_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    scope             uuid[],                       -- participant ids chosen by the admin
    decided_by        uuid REFERENCES users (id) ON DELETE SET NULL,
    decision_reason   text CONSTRAINT privacy_requests_reason_len CHECK (char_length(decision_reason) <= 500),
    created_at        timestamptz NOT NULL DEFAULT now(),
    closed_at         timestamptz,
    redacted_at       timestamptz                   -- personal fields nulled
);
CREATE INDEX privacy_requests_open_idx ON privacy_requests (created_at) WHERE status IN ('open', 'running', 'failed');
CREATE INDEX privacy_requests_closed_idx ON privacy_requests (closed_at) WHERE closed_at IS NOT NULL AND redacted_at IS NULL;

-- ADR-0013 §1: participant ids and scope, never the erased nickname. Kept for the life of the
-- service; the restore runbook re-applies it.
CREATE TABLE erasure_log (
    id               uuid PRIMARY KEY,
    request_id       uuid REFERENCES privacy_requests (id) ON DELETE SET NULL,
    participant_id   uuid NOT NULL,                 -- no FK: survives the participant
    streamer_id      uuid NOT NULL,
    messages_deleted integer NOT NULL,
    executed_by      uuid,                          -- admin user id; no FK
    executed_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX erasure_log_participant_idx ON erasure_log (participant_id);

-- Admin audit (security.md): append-only for the application, 2 years.
CREATE TABLE admin_audit (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    admin_id    uuid,                                -- no FK: kept after the account goes
    action      text NOT NULL,                       -- e.g. user.view, plan.grant, user.block, report.resolve
    target_kind text NOT NULL,                       -- user | report | privacy_request | plan_override | audit
    target_id   text NOT NULL DEFAULT '',
    reason      text NOT NULL DEFAULT '' CONSTRAINT admin_audit_reason_len CHECK (char_length(reason) <= 500),
    summary     jsonb NOT NULL DEFAULT '{}',         -- before/after summary; never messages or nicknames
    at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX admin_audit_at_idx ON admin_audit (at DESC);
CREATE INDEX admin_audit_target_idx ON admin_audit (target_kind, target_id, at DESC);
CREATE INDEX admin_audit_admin_idx ON admin_audit (admin_id, at DESC);

-- +goose StatementBegin
CREATE FUNCTION admin_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND OLD.at < now() - interval '2 years' THEN
        RETURN OLD;                                  -- the retention job
    END IF;
    RAISE EXCEPTION 'admin_audit is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER admin_audit_append_only BEFORE UPDATE OR DELETE ON admin_audit
    FOR EACH ROW EXECUTE FUNCTION admin_audit_append_only();

-- +goose Down
DROP TRIGGER admin_audit_append_only ON admin_audit;
DROP FUNCTION admin_audit_append_only();
DROP TABLE admin_audit;
DROP TABLE erasure_log;
DROP TABLE privacy_requests;
DROP TABLE reports;
DROP TABLE plan_overrides;
DROP TABLE cdn_purges;
DROP TABLE history_participants;
DROP TABLE history_bids;
DROP TABLE history_lots;
DROP TABLE public_redactions;
DROP TABLE public_settings;
DROP INDEX participants_nickname_idx;
DROP INDEX auctions_projection_idx;
DROP INDEX auctions_public_type_idx;
DROP INDEX auctions_public_idx;
ALTER TABLE auctions DROP COLUMN participant_count, DROP COLUMN history_version, DROP COLUMN public_hidden;
ALTER TABLE sessions DROP COLUMN kind;
ALTER TABLE users DROP COLUMN blocked_reason, DROP COLUMN blocked_at;
