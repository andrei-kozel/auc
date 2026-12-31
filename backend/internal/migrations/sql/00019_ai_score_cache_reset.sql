-- +goose Up
-- Answers from before every rule had to be answered can hold rules left out as "unknown" and
-- wrong number comparisons. It is only a cache: titles are judged again when they come up.
DELETE FROM ai_score_cache;

-- +goose Down
SELECT 1;
