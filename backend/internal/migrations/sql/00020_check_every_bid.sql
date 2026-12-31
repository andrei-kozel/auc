-- +goose Up
-- AI checks every bid with a message, also one typed by hand: inbox_id is then the bid's id,
-- which has no inbox row. The rows still go with their auction, or after 90 days.
ALTER TABLE ai_checks DROP CONSTRAINT ai_checks_inbox_id_fkey;

-- What AI thinks the message names when the catalogue does not have it: {title, type, year}.
-- It is made from the message, so it lives and is erased with it (m6-design A3).
ALTER TABLE bid_texts ADD COLUMN guess jsonb;

-- +goose Down
ALTER TABLE bid_texts DROP COLUMN guess;
DELETE FROM ai_checks c WHERE NOT EXISTS (SELECT 1 FROM inbox i WHERE i.id = c.inbox_id);
ALTER TABLE ai_checks ADD CONSTRAINT ai_checks_inbox_id_fkey FOREIGN KEY (inbox_id) REFERENCES inbox (id) ON DELETE CASCADE;
