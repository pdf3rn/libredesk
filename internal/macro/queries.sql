-- name: get
SELECT
    id, created_at, updated_at, name, actions, visibility, visible_when, message_content,
    user_id, team_id, usage_count, COALESCE(shortcut, '') AS shortcut, category, inbox_ids
FROM
    macros
WHERE
    id = $1;

-- name: get-all
SELECT
    id, created_at, updated_at, name, actions, visibility, visible_when, message_content,
    user_id, team_id, usage_count, COALESCE(shortcut, '') AS shortcut, category, inbox_ids
FROM
    macros
ORDER BY
    updated_at DESC;

-- name: get-all-compact
-- $5 limits the list to the personal macros of that user when not 0.
SELECT
    COUNT(*) OVER() AS total,
    id, created_at, updated_at, name, actions, visibility, visible_when,
    message_content != '' AS has_message_content,
    user_id, team_id, usage_count, COALESCE(shortcut, '') AS shortcut, category, inbox_ids,
    LEFT(TRIM(regexp_replace(regexp_replace(message_content, '<[^>]*>', ' ', 'g'), '\s+', ' ', 'g')), 160) AS preview,
    COALESCE((SELECT json_agg(json_build_object('content_type', md.content_type, 'size', md.size, 'filename', md.filename) ORDER BY md.id)
        FROM media md WHERE md.model_type = 'macros' AND md.model_id = macros.id), '[]'::json) AS attachments
FROM
    macros
WHERE
    ($1 = '' OR name ILIKE $4 ESCAPE '\' OR shortcut ILIKE $4 ESCAPE '\' OR category ILIKE $4 ESCAPE '\')
    AND ($5 = 0 OR (visibility = 'user' AND user_id = $5))
ORDER BY
    updated_at DESC
LIMIT NULLIF($2, 0) OFFSET $3;

-- name: search-compact
-- $6 is the inbox of the conversation, 0 for none: macros limited to other inboxes are left out.
-- An exact shortcut comes first, then shortcuts that start with the query, then the most used.
SELECT
    id, created_at, updated_at, name, actions, visibility, visible_when,
    message_content != '' AS has_message_content,
    user_id, team_id, usage_count, COALESCE(shortcut, '') AS shortcut, category, inbox_ids,
    LEFT(TRIM(regexp_replace(regexp_replace(message_content, '<[^>]*>', ' ', 'g'), '\s+', ' ', 'g')), 160) AS preview,
    COALESCE((SELECT json_agg(json_build_object('content_type', md.content_type, 'size', md.size, 'filename', md.filename) ORDER BY md.id)
        FROM media md WHERE md.model_type = 'macros' AND md.model_id = macros.id), '[]'::json) AS attachments
FROM
    macros
WHERE
    ($1 = '' OR name ILIKE $5 ESCAPE '\' OR shortcut ILIKE $5 ESCAPE '\' OR category ILIKE $5 ESCAPE '\' OR message_content ILIKE $5 ESCAPE '\')
    AND ($2 = '' OR $2 = ANY(visible_when::text[]))
    AND (
        visibility = 'all'
        OR (visibility = 'user' AND user_id = $3)
        OR (visibility = 'team' AND team_id = ANY($4::bigint[]))
    )
    AND ($6 = 0 OR cardinality(inbox_ids) = 0 OR $6 = ANY(inbox_ids))
ORDER BY
    (shortcut IS NOT NULL AND $1 != '' AND lower(shortcut) = lower($1)) DESC,
    (shortcut IS NOT NULL AND $1 != '' AND lower(shortcut) LIKE lower($7) ESCAPE '\') DESC,
    usage_count DESC,
    updated_at DESC
LIMIT 30;

-- name: create
INSERT INTO
    macros (name, message_content, user_id, team_id, visibility, visible_when, actions, shortcut, category, inbox_ids)
VALUES
    ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9, $10)
RETURNING id;

-- name: update
UPDATE
    macros
SET
    name = $2,
    message_content = $3,
    user_id = $4,
    team_id = $5,
    visibility = $6,
    visible_when = $7,
    actions = $8,
    shortcut = NULLIF($9, ''),
    category = $10,
    inbox_ids = $11,
    updated_at = NOW()
WHERE
    id = $1
RETURNING id;

-- name: delete
DELETE FROM
    macros
WHERE
    id = $1;

-- name: increment-usage-count
UPDATE
    macros
SET
    usage_count = usage_count + 1
WHERE
    id = $1;

-- name: insert-usage
INSERT INTO macro_usages (macro_id, user_id, conversation_id) VALUES ($1, NULLIF($2, 0), NULLIF($3, 0));

-- name: link-attachments
-- Files uploaded for macros by the editor (or already the macro's) become the macro's; the
-- macro's other files are released, and the unlinked media sweep removes them.
WITH released AS (
    UPDATE media SET model_id = 0
    WHERE model_type = 'macros' AND model_id = $1 AND NOT (id = ANY($2::INT[]))
)
UPDATE media SET model_id = $1, updated_at = NOW()
WHERE id = ANY($2::INT[])
  AND model_type = 'macros'
  AND (COALESCE(model_id, 0) = 0 OR model_id = $1)
  AND (model_id = $1 OR uploaded_by IS NOT DISTINCT FROM NULLIF($3::INT, 0));

-- name: usage-stats
SELECT
    m.id AS macro_id,
    m.name,
    COALESCE(m.shortcut, '') AS shortcut,
    COUNT(u.id) AS uses,
    MAX(u.created_at) AS last_used_at,
    COALESCE((
        SELECT json_agg(a ORDER BY a.uses DESC) FROM (
            SELECT u2.user_id, TRIM(COALESCE(us.first_name, '') || ' ' || COALESCE(us.last_name, '')) AS name, COUNT(*) AS uses
            FROM macro_usages u2 LEFT JOIN users us ON us.id = u2.user_id
            WHERE u2.macro_id = m.id AND u2.created_at >= $1 AND u2.created_at < $2
            GROUP BY u2.user_id, us.first_name, us.last_name
            ORDER BY uses DESC
            LIMIT 5
        ) a
    ), '[]'::json) AS agents
FROM
    macros m
    LEFT JOIN macro_usages u ON u.macro_id = m.id AND u.created_at >= $1 AND u.created_at < $2
GROUP BY
    m.id
ORDER BY
    uses DESC, m.name;
