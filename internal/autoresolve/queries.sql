-- name: get-config
SELECT enabled, after_minutes, mode, only_unassigned, exclude_tag_ids, unassign, add_tags, add_tag_ids,
    remove_tags, remove_tag_ids, add_note, note, send_csat
FROM conversation_auto_resolve WHERE id;

-- name: save-config
INSERT INTO conversation_auto_resolve (id, enabled, after_minutes, mode, only_unassigned, exclude_tag_ids, unassign,
    add_tags, add_tag_ids, remove_tags, remove_tag_ids, add_note, note, send_csat)
VALUES (true, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET
    enabled = EXCLUDED.enabled,
    after_minutes = EXCLUDED.after_minutes,
    mode = EXCLUDED.mode,
    only_unassigned = EXCLUDED.only_unassigned,
    exclude_tag_ids = EXCLUDED.exclude_tag_ids,
    unassign = EXCLUDED.unassign,
    add_tags = EXCLUDED.add_tags,
    add_tag_ids = EXCLUDED.add_tag_ids,
    remove_tags = EXCLUDED.remove_tags,
    remove_tag_ids = EXCLUDED.remove_tag_ids,
    add_note = EXCLUDED.add_note,
    note = EXCLUDED.note,
    send_csat = EXCLUDED.send_csat,
    updated_at = NOW()
RETURNING enabled, after_minutes, mode, only_unassigned, exclude_tag_ids, unassign, add_tags, add_tag_ids,
    remove_tags, remove_tag_ids, add_note, note, send_csat;

-- name: existing-tag-ids
-- Keeps the tags that still exist, in the order given.
SELECT t.id FROM UNNEST($1::INT[]) WITH ORDINALITY AS g(id, n) JOIN tags t ON t.id = g.id ORDER BY g.n;

-- name: tag-names
SELECT name FROM tags WHERE id = ANY($1::INT[]) ORDER BY name;

-- name: get-candidates
-- Open conversations that have been inactive longer than the setting allows. The last interaction is
-- the last message the customer could see, from either side: private notes and activity do not count.
-- With mode 'waiting_customer' only conversations whose last message came from our side count, so a
-- customer's unanswered question is never resolved. A reply from an AI assistant only counts while the
-- assistant still holds the conversation: once it hands off (or someone takes it over), the customer is
-- waiting for a person, not the other way round. Conversations with a reply scheduled to go out, or
-- with an excluded tag, are left alone. $2 limits the check to one conversation, to recheck it right
-- before acting.
SELECT c.id, c.uuid, c.assigned_user_id
FROM conversation_auto_resolve r
JOIN conversations c ON ($2::BIGINT = 0 OR c.id = $2)
JOIN conversation_statuses s ON s.id = c.status_id AND s.category = 'open'
WHERE r.enabled
  AND CASE r.mode
      WHEN 'waiting_customer' THEN c.last_interaction_sender = 'agent'
          AND c.last_interaction_at <= NOW() - make_interval(mins => r.after_minutes)
          AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = c.last_interaction_sender_id
              AND u.type = 'ai_assistant' AND c.assigned_user_id IS DISTINCT FROM u.id)
      ELSE COALESCE(c.last_interaction_at, c.created_at) <= NOW() - make_interval(mins => r.after_minutes)
  END
  AND (NOT r.only_unassigned OR c.assigned_user_id IS NULL)
  AND NOT EXISTS (SELECT 1 FROM conversation_tags ct WHERE ct.conversation_id = c.id AND ct.tag_id = ANY(r.exclude_tag_ids))
  AND NOT EXISTS (SELECT 1 FROM conversation_messages m WHERE m.conversation_id = c.id AND m.status = 'pending' AND m.scheduled_at IS NOT NULL)
ORDER BY COALESCE(c.last_interaction_at, c.created_at)
LIMIT $1;
