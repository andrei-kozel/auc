-- M3 Twitch channel points (ADR-0007, m3-design). Tokens are sealed by the application
-- (platform/crypto, AES-256-GCM, AAD = connection id + kind); the database never sees plaintext.

-- +goose Up
CREATE TABLE integration_connections (
    id                uuid PRIMARY KEY,                 -- UUIDv7; the integration actor id on events
    streamer_id       uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    provider          text NOT NULL CONSTRAINT integration_connections_provider_check CHECK (provider IN ('twitch')),
    provider_user_id  text NOT NULL,                    -- Twitch broadcaster id
    provider_login    text NOT NULL,                    -- channel login (streamer account data)
    scopes            text[] NOT NULL DEFAULT '{}',
    access_token      bytea,                            -- sealed; NULL after revoke / needs_reauth
    refresh_token     bytea,
    access_expires_at timestamptz,
    validated_at      timestamptz,
    status            text NOT NULL CONSTRAINT integration_connections_status_check
                      CHECK (status IN ('active','paused','reconnecting','error','needs_reauth')),
    error_code        text,
    listening         boolean NOT NULL DEFAULT true,
    open              boolean NOT NULL DEFAULT false,   -- live auction with a running timer (reward binding)
    config            jsonb NOT NULL,                   -- reward set config (§5.4) without the rewards
    config_version    integer NOT NULL DEFAULT 1 CONSTRAINT integration_connections_config_version_positive CHECK (config_version > 0),
    version           integer NOT NULL DEFAULT 1 CONSTRAINT integration_connections_version_positive CHECK (version > 0),
    status_since      timestamptz NOT NULL DEFAULT now(),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT integration_connections_streamer_provider_key UNIQUE (streamer_id, provider),
    CONSTRAINT integration_connections_provider_user_key UNIQUE (provider, provider_user_id),
    CONSTRAINT integration_connections_streamer_id_id_key UNIQUE (streamer_id, id),
    CONSTRAINT integration_connections_tokens_together CHECK ((access_token IS NULL) = (refresh_token IS NULL))
);

CREATE TABLE twitch_subscriptions (
    id            text PRIMARY KEY,                     -- Twitch subscription id
    connection_id uuid NOT NULL REFERENCES integration_connections (id) ON DELETE CASCADE,
    type          text NOT NULL,
    status        text NOT NULL,                        -- Twitch's status string
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX twitch_subscriptions_connection_idx ON twitch_subscriptions (connection_id);

CREATE TABLE twitch_rewards (
    id               uuid PRIMARY KEY,
    connection_id    uuid NOT NULL REFERENCES integration_connections (id) ON DELETE CASCADE,
    cost             bigint NOT NULL CONSTRAINT twitch_rewards_cost_check CHECK (cost BETWEEN 1 AND 1000000000),
    color            text NOT NULL CONSTRAINT twitch_rewards_color_check CHECK (color ~ '^#[0-9A-F]{6}$'),
    title            text NOT NULL CONSTRAINT twitch_rewards_title_len CHECK (char_length(title) BETWEEN 1 AND 45),
    position         integer NOT NULL,
    twitch_reward_id text,                              -- NULL until created, and after a delete on Twitch
    state            text NOT NULL CONSTRAINT twitch_rewards_state_check
                     CHECK (state IN ('pending','ok','error','missing','retiring')),
    error_code       text,
    is_enabled       boolean,                           -- as last seen on Twitch
    is_paused        boolean,
    synced_at        timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT twitch_rewards_connection_cost_key UNIQUE (connection_id, cost)
);
CREATE UNIQUE INDEX twitch_rewards_twitch_id_key ON twitch_rewards (twitch_reward_id) WHERE twitch_reward_id IS NOT NULL;

-- Every incoming payment (ADR-0007). The message is in bid_texts (bid_id = inbox.id); raw is the
-- provider event for debugging, nulled after 14 days. 'dropped' rows never reached an auction and
-- were refunded (no live auction, over the bid cap, canceled on Twitch before delivery, or
-- rejected by the auction for good).
CREATE TABLE inbox (
    id                  uuid PRIMARY KEY,               -- UUIDv7; the delivered bid's id
    streamer_id         uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    connection_id       uuid REFERENCES integration_connections (id) ON DELETE SET NULL,
    source              text NOT NULL,                  -- auction.Source
    external_id         text NOT NULL CONSTRAINT inbox_external_id_len CHECK (char_length(external_id) BETWEEN 1 AND 128),
    participant_id      uuid NOT NULL,
    amount              bigint NOT NULL CONSTRAINT inbox_amount_check CHECK (amount BETWEEN 1 AND 1000000000),
    original_amount     bigint,
    currency            text,
    reward_id           text,                           -- Twitch reward id (refunds are per reward)
    received_at         timestamptz NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    raw                 jsonb,
    state               text NOT NULL DEFAULT 'pending' CONSTRAINT inbox_state_check
                        CHECK (state IN ('pending','delivered','dropped')),
    reason              text CONSTRAINT inbox_reason_check CHECK (reason IN ('no_auction','cap','canceled','rejected')),
    auction_id          uuid,
    consumed_seq        bigint,
    delivered_at        timestamptz,
    redemption_status   text NOT NULL DEFAULT 'unfulfilled' CONSTRAINT inbox_redemption_status_check
                        CHECK (redemption_status IN ('unfulfilled','fulfilled','canceled','unknown')),
    status_wanted       text CONSTRAINT inbox_status_wanted_check CHECK (status_wanted IN ('fulfilled','canceled')),
    status_requested_by uuid,                           -- user id; NULL = automatic
    status_requested_at timestamptz,
    status_error        text,
    status_updated_at   timestamptz,
    CONSTRAINT inbox_external_key UNIQUE (streamer_id, source, external_id),
    CONSTRAINT inbox_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT inbox_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE SET NULL (auction_id),
    CONSTRAINT inbox_connection_same_streamer_fkey FOREIGN KEY (streamer_id, connection_id)
        REFERENCES integration_connections (streamer_id, id) ON DELETE SET NULL (connection_id),
    CONSTRAINT inbox_delivered_has_seq CHECK (state <> 'delivered' OR consumed_seq IS NOT NULL),
    CONSTRAINT inbox_reason_when_dropped CHECK ((state = 'dropped') = (reason IS NOT NULL))
);
CREATE INDEX inbox_pending_idx ON inbox (created_at) WHERE state = 'pending';
CREATE INDEX inbox_auction_idx ON inbox (auction_id) WHERE auction_id IS NOT NULL;
CREATE INDEX inbox_wanted_idx ON inbox (connection_id) WHERE status_wanted IS NOT NULL;
CREATE INDEX inbox_reward_open_idx ON inbox (connection_id, reward_id) WHERE redemption_status = 'unfulfilled';
CREATE INDEX inbox_recent_idx ON inbox (streamer_id, received_at DESC, id DESC);
CREATE INDEX inbox_raw_idx ON inbox (created_at) WHERE raw IS NOT NULL;
-- connection_id ON DELETE SET NULL: a disconnect must not scan the whole table.
CREATE INDEX inbox_connection_idx ON inbox (connection_id) WHERE connection_id IS NOT NULL;
-- The unsettled count of the redemptions page and the top bar (m3-design §6.6).
CREATE INDEX inbox_unsettled_idx ON inbox (streamer_id, auction_id)
    WHERE state = 'delivered' AND redemption_status = 'unfulfilled' AND status_wanted IS NULL;

-- +goose Down
DROP TABLE inbox;
DROP TABLE twitch_rewards;
DROP TABLE twitch_subscriptions;
DROP TABLE integration_connections;
