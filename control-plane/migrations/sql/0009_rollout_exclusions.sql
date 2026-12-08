-- +goose Up
ALTER TABLE agent_rollouts ADD COLUMN historical_exclusions jsonb NOT NULL DEFAULT '[]'::jsonb
    CHECK (jsonb_typeof(historical_exclusions) = 'array' AND jsonb_array_length(historical_exclusions) <= 500);

-- Preserve the original JSONB value and its 1-based position when it cannot
-- fit the typed model without losing information. Text also preserves numeric
-- precision when evidence is displayed by a JavaScript client.
WITH classified AS (
    SELECT r.id, entry.value, entry.ordinality,
        CASE WHEN jsonb_typeof(entry.value) = 'object' THEN
            jsonb_typeof(entry.value->'node_id') = 'string'
            AND (entry.value->>'node_id') ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-7[0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$'
            AND jsonb_typeof(entry.value->'reason') = 'string'
            AND entry.value - 'node_id' - 'reason' = '{}'::jsonb
        ELSE false END AS typed
    FROM agent_rollouts r
    CROSS JOIN LATERAL jsonb_array_elements(r.exclusions) WITH ORDINALITY AS entry(value, ordinality)
), normalized AS (
    SELECT id,
        COALESCE(jsonb_agg(value ORDER BY ordinality) FILTER (WHERE typed IS TRUE), '[]'::jsonb) AS exclusions,
        jsonb_agg(jsonb_build_object('ordinal', ordinality, 'raw', value::text) ORDER BY ordinality)
            FILTER (WHERE typed IS NOT TRUE) AS history
    FROM classified GROUP BY id
)
UPDATE agent_rollouts r SET exclusions = n.exclusions, historical_exclusions = n.history
FROM normalized n WHERE r.id = n.id AND n.history IS NOT NULL;
