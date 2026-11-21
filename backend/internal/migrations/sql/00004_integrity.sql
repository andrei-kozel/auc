-- Integrity constraints from the M0 code review (M1, L7).
-- Numbered 00004 because 00003 is the M1 auctions migration (docs/architecture/m1-design.md
-- §3, already on the m1-backend branch). The two are independent of each other.

-- +goose Up
-- An empty provider or subject would merge unrelated logins into one account.
ALTER TABLE user_logins
    ADD CONSTRAINT user_logins_identity_nonempty CHECK (provider <> '' AND provider_user_id <> '');

-- A bid message may only reference a participant of the same streamer.
ALTER TABLE participants
    ADD CONSTRAINT participants_streamer_id_id_key UNIQUE (streamer_id, id);
ALTER TABLE bid_texts
    ADD CONSTRAINT bid_texts_participant_same_streamer_fkey
    FOREIGN KEY (streamer_id, participant_id) REFERENCES participants (streamer_id, id) ON DELETE CASCADE;
-- Streamer deletion cascades and per-streamer queries filter on streamer_id.
CREATE INDEX bid_texts_streamer_id_idx ON bid_texts (streamer_id);

-- +goose Down
DROP INDEX bid_texts_streamer_id_idx;
ALTER TABLE bid_texts DROP CONSTRAINT bid_texts_participant_same_streamer_fkey;
ALTER TABLE participants DROP CONSTRAINT participants_streamer_id_id_key;
ALTER TABLE user_logins DROP CONSTRAINT user_logins_identity_nonempty;
