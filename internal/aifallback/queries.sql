-- name: get-config
SELECT inbox_id, enabled, COALESCE(assistant_id, 0) AS assistant_id, after_minutes, active_when, scope
FROM inbox_ai_fallbacks WHERE inbox_id = $1;

-- name: upsert-config
-- enabled_at moves only when the setting is turned on, so waits that ran out while it was off are left alone.
INSERT INTO inbox_ai_fallbacks (inbox_id, enabled, assistant_id, after_minutes, active_when, scope, enabled_at)
VALUES ($1, $2, NULLIF($3, 0), $4, $5, $6, NOW())
ON CONFLICT (inbox_id) DO UPDATE SET
    enabled = EXCLUDED.enabled,
    assistant_id = EXCLUDED.assistant_id,
    after_minutes = EXCLUDED.after_minutes,
    active_when = EXCLUDED.active_when,
    scope = EXCLUDED.scope,
    enabled_at = CASE WHEN inbox_ai_fallbacks.enabled THEN inbox_ai_fallbacks.enabled_at ELSE NOW() END,
    updated_at = NOW()
RETURNING inbox_id, enabled, COALESCE(assistant_id, 0) AS assistant_id, after_minutes, active_when, scope;

-- name: assistant-enabled
SELECT a.enabled AND u.enabled AND u.deleted_at IS NULL
FROM ai_assistants a JOIN users u ON u.id = a.user_id
WHERE a.id = $1;

-- name: get-candidates
-- Open conversations whose customer has waited longer than the inbox allows, nobody has replied and
-- the assistant has not stepped in yet. With scope 'unanswered' a conversation an agent holds but
-- has not answered also counts.
SELECT c.id, c.uuid, c.assigned_user_id, c.assigned_team_id, f.active_when, a.user_id AS assistant_user_id,
    f.after_minutes, t.business_hours_id AS team_business_hours_id, COALESCE(t.timezone, '') AS team_timezone
FROM inbox_ai_fallbacks f
JOIN inboxes i ON i.id = f.inbox_id AND i.enabled AND i.deleted_at IS NULL
JOIN ai_assistants a ON a.id = f.assistant_id AND a.enabled
JOIN users au ON au.id = a.user_id AND au.enabled AND au.deleted_at IS NULL
JOIN conversations c ON c.inbox_id = f.inbox_id
JOIN conversation_statuses s ON s.id = c.status_id AND s.category = 'open'
LEFT JOIN users assignee ON assignee.id = c.assigned_user_id
LEFT JOIN teams t ON t.id = c.assigned_team_id
WHERE f.enabled
  AND c.ai_fallback_at IS NULL
  AND c.waiting_since IS NOT NULL
  AND c.waiting_since <= NOW() - make_interval(mins => f.after_minutes)
  AND c.waiting_since + make_interval(mins => f.after_minutes) >= f.enabled_at
  AND (c.assigned_user_id IS NULL OR (f.scope = 'unanswered' AND assignee.type = 'agent'))
ORDER BY c.waiting_since
LIMIT $1;

-- name: claim-conversation
-- Marks the conversation as handed over, only if it is still waiting and nobody took it meanwhile.
UPDATE conversations SET ai_fallback_at = NOW()
WHERE id = $1 AND ai_fallback_at IS NULL AND waiting_since IS NOT NULL
  AND assigned_user_id IS NOT DISTINCT FROM $2
RETURNING id;

-- name: release-conversation
-- Undoes a claim whose assignment failed, so the next round tries again.
UPDATE conversations SET ai_fallback_at = NULL WHERE id = $1;

-- name: count-online-agents
-- Human agents online: the team's members, or everyone when the conversation has no team.
SELECT COUNT(*) FROM users u
WHERE u.type = 'agent' AND u.enabled AND u.deleted_at IS NULL AND u.email != 'System'
  AND u.availability_status = 'online'
  AND ($1::INT IS NULL OR EXISTS (SELECT 1 FROM team_members tm WHERE tm.team_id = $1 AND tm.user_id = u.id));

-- name: get-business-hours
SELECT id, created_at, updated_at, name, description, is_always_open, holidays, hours
FROM business_hours WHERE id = $1;

-- name: get-default-business-hours
SELECT COALESCE((SELECT value #>> '{}' FROM settings WHERE key = 'app.business_hours_id'), '') AS business_hours_id,
    COALESCE((SELECT value #>> '{}' FROM settings WHERE key = 'app.timezone'), '') AS timezone;
