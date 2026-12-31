-- M6 AI checks (m6-design §7): the operator's switches, the streamers' settings and rules,
-- caches, usage and one row per check. No column holds a message, a nickname or a title taken
-- from a message (rule A2).

-- +goose Up
-- The operator's switches; one without a row is off.
CREATE TABLE app_features (
    name       text PRIMARY KEY CONSTRAINT app_features_name_check CHECK (name IN ('ai', 'aiAutoRefund')),
    enabled    boolean NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now(),
    changed_by uuid REFERENCES users (id) ON DELETE SET NULL -- NULL = the server CLI
);

CREATE TABLE ai_settings (
    streamer_id  uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version      integer NOT NULL,
    enabled      boolean NOT NULL,
    add_from     integer NOT NULL,
    reject_up_to integer NOT NULL,
    min_amount   bigint NOT NULL CONSTRAINT ai_settings_min_amount_check CHECK (min_amount BETWEEN 0 AND 1000000000),
    auto_refund  boolean NOT NULL,
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ai_settings_thresholds_check CHECK (1 <= reject_up_to AND reject_up_to < add_from AND add_from <= 10)
);

CREATE TABLE ai_rules (
    streamer_id uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    kind        text NOT NULL CONSTRAINT ai_rules_kind_check CHECK (kind IN ('games', 'movies', 'series', 'anime')),
    version     integer NOT NULL,
    rules       jsonb NOT NULL,          -- aicheck.storedRule[]
    hash        text NOT NULL,           -- '' = no rules
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (streamer_id, kind)
);

-- One row per started check; run is the seq of the event that started it.
CREATE TABLE ai_checks (
    inbox_id      uuid NOT NULL REFERENCES inbox (id) ON DELETE CASCADE,
    run           bigint NOT NULL,
    auction_id    uuid NOT NULL REFERENCES auctions (id) ON DELETE CASCADE,
    streamer_id   uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    item_id       text NOT NULL DEFAULT '',  -- a title a person chose
    state         text NOT NULL DEFAULT 'checking' CONSTRAINT ai_checks_state_check
                  CHECK (state IN ('checking', 'done', 'unavailable', 'dropped')),
    reason        text NOT NULL DEFAULT '',
    provider      text NOT NULL DEFAULT '',
    model         text NOT NULL DEFAULT '',
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    cost_micros   bigint NOT NULL DEFAULT 0, -- millionths of a US dollar
    created_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    PRIMARY KEY (inbox_id, run)
);
CREATE INDEX ai_checks_open_idx ON ai_checks (created_at) WHERE state = 'checking';
CREATE INDEX ai_checks_auction_idx ON ai_checks (auction_id);
CREATE INDEX ai_checks_streamer_idx ON ai_checks (streamer_id);

-- What a message meant, by the hash of its cleaned text.
CREATE TABLE ai_identify_cache (
    hash       bytea NOT NULL CONSTRAINT ai_identify_cache_hash_len CHECK (octet_length(hash) = 32),
    kind       text NOT NULL,
    item_ids   text[] NOT NULL,          -- catalogue ids, the best first
    sure       boolean NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (hash, kind)
);
CREATE INDEX ai_identify_cache_expires_idx ON ai_identify_cache (expires_at);

-- The verdicts of a set of rules about a title as it was at item_updated_at.
CREATE TABLE ai_score_cache (
    rules_hash      text NOT NULL,
    item_id         text NOT NULL REFERENCES catalog_items (id) ON DELETE CASCADE,
    item_updated_at timestamptz NOT NULL,
    verdicts        jsonb NOT NULL,      -- aicheck.storedVerdict[]
    expires_at      timestamptz NOT NULL,
    PRIMARY KEY (rules_hash, item_id)
);
CREATE INDEX ai_score_cache_item_idx ON ai_score_cache (item_id);
CREATE INDEX ai_score_cache_expires_idx ON ai_score_cache (expires_at);

-- Used checks per allowance period (a calendar month, or a whole trial).
CREATE TABLE ai_usage (
    streamer_id  uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL,
    checks       integer NOT NULL DEFAULT 0,
    cost_micros  bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (streamer_id, period_start)
);

-- What all checks cost per UTC day, for the daily cap.
CREATE TABLE ai_spend (
    day         date PRIMARY KEY,
    cost_micros bigint NOT NULL DEFAULT 0
);

-- Progress of the current or last import; 0 = not known yet.
ALTER TABLE catalog_sync ADD COLUMN done integer NOT NULL DEFAULT 0,
                         ADD COLUMN total integer NOT NULL DEFAULT 0;

-- The console a game is exclusive to, for ended auctions and popular lots.
ALTER TABLE history_lots ADD COLUMN exclusive text NOT NULL DEFAULT ''
    CONSTRAINT history_lots_exclusive_check CHECK (exclusive IN ('', 'playstation', 'xbox'));

-- +goose Down
ALTER TABLE history_lots DROP COLUMN exclusive;
ALTER TABLE catalog_sync DROP COLUMN done, DROP COLUMN total;
DROP TABLE ai_spend;
DROP TABLE ai_usage;
DROP TABLE ai_score_cache;
DROP TABLE ai_identify_cache;
DROP TABLE ai_checks;
DROP TABLE ai_rules;
DROP TABLE ai_settings;
DROP TABLE app_features;
