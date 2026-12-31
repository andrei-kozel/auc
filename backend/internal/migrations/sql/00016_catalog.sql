-- M6 title catalogue (m6-design §4): our own copy of Wikidata and Steam titles. No personal
-- data. api catalog import and the jobs catalog.refresh and catalog.steam fill it.

-- +goose Up
CREATE TABLE catalog_items (
    id         text PRIMARY KEY CONSTRAINT catalog_items_id_format CHECK (id ~ '^(Q|steam:)[0-9]+$'),
    kind       text NOT NULL CONSTRAINT catalog_items_kind_check CHECK (kind IN ('games', 'movies', 'series', 'anime')),
    title_en   text NOT NULL DEFAULT '',
    title_ru   text NOT NULL DEFAULT '',
    title_orig text NOT NULL DEFAULT '',
    year       integer,                       -- the same as facts.year; NULL = unknown
    facts      jsonb NOT NULL DEFAULT '{}',   -- catalog.Facts
    ids        jsonb NOT NULL DEFAULT '{}',   -- catalog.IDs, the ids links are built from
    popularity integer NOT NULL DEFAULT 0,
    source     text NOT NULL CONSTRAINT catalog_items_source_check CHECK (source IN ('wikidata', 'steam')),
    updated_at timestamptz NOT NULL DEFAULT now(), -- the last change of the content
    CONSTRAINT catalog_items_title_check CHECK (title_en <> '' OR title_ru <> '' OR title_orig <> '')
);

-- norm is textnorm.Title of a title or alias.
CREATE TABLE catalog_names (
    kind    text NOT NULL,
    norm    text NOT NULL CONSTRAINT catalog_names_norm_len CHECK (octet_length(norm) BETWEEN 1 AND 300),
    item_id text NOT NULL REFERENCES catalog_items (id) ON DELETE CASCADE,
    PRIMARY KEY (kind, norm, item_id)
);
CREATE INDEX catalog_names_norm_idx ON catalog_names (norm, kind);
CREATE INDEX catalog_names_item_idx ON catalog_names (item_id);

-- Every known store id, also those of further editions that catalog_items.ids leaves out.
CREATE TABLE catalog_ids (
    store    text NOT NULL,
    store_id text NOT NULL,
    item_id  text NOT NULL REFERENCES catalog_items (id) ON DELETE CASCADE,
    PRIMARY KEY (store, store_id, item_id)
);
CREATE INDEX catalog_ids_item_idx ON catalog_ids (item_id);

-- One row per source: the current or the last import.
CREATE TABLE catalog_sync (
    source      text PRIMARY KEY CONSTRAINT catalog_sync_source_check CHECK (source IN ('wikidata', 'steam')),
    cursor      text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL,
    finished_at timestamptz,                  -- NULL = running or interrupted
    items       bigint NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE catalog_sync;
DROP TABLE catalog_ids;
DROP TABLE catalog_names;
DROP TABLE catalog_items;
