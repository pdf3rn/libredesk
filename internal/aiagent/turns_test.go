package aiagent

import (
	"testing"
)

// A customer who writes again after a resolve starts a new session: the assistant's replies from
// before the resolve no longer count toward its turn cap, so it doesn't hand off on the first message.
func TestTurnCapStartsOverAfterAResolve(t *testing.T) {
	m := newBotTestManager(t)
	var inboxID, botID, contactID, convID int
	must := func(dest any, q string, args ...any) {
		t.Helper()
		if err := m.db.Get(dest, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(&inboxID, `INSERT INTO inboxes (name, channel) VALUES ('WhatsApp', 'api') RETURNING id`)
	must(&botID, `INSERT INTO users (type, first_name, last_name, enabled) VALUES ('ai_assistant', 'Bot', '', true) RETURNING id`)
	must(&contactID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('contact', 'c@example.com', 'Cliente', '') RETURNING id`)
	must(&convID, `INSERT INTO conversations (contact_id, inbox_id, status_id, assigned_user_id)
		VALUES ($1, $2, (SELECT id FROM conversation_statuses WHERE name = 'Open'), $3) RETURNING id`, contactID, inboxID, botID)

	addAt := func(typ string, senderID int, senderType, meta string, hoursAgo int) {
		t.Helper()
		m.db.MustExec(`INSERT INTO conversation_messages (type, status, conversation_id, sender_id, sender_type, content, meta, created_at)
			VALUES ($1::message_type, 'sent', $2, $3, $4::message_sender_type, 'x', $5::jsonb, NOW() - make_interval(hours => $6))`,
			typ, convID, senderID, senderType, meta, hoursAgo)
	}
	turns := func() int {
		t.Helper()
		var n int
		if err := m.q.CountAITurns.Get(&n, convID, botID); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The assistant was assigned, then replied three times.
	addAt("activity", 1, "agent", `{"activity_type":"assigned_user_change"}`, 10)
	for _, h := range []int{9, 8, 7} {
		addAt("outgoing", botID, "agent", `{}`, h)
	}
	if got := turns(); got != 3 {
		t.Fatalf("turns before resolve = %d, want 3", got)
	}

	// Resolved and reopened while still assigned to the assistant: the earlier replies no longer count.
	m.db.MustExec(`UPDATE conversations SET last_resolved_at = NOW() - make_interval(hours => 5) WHERE id = $1`, convID)
	if got := turns(); got != 0 {
		t.Fatalf("turns after resolve = %d, want 0", got)
	}

	// Replies in the new session count as usual.
	addAt("outgoing", botID, "agent", `{}`, 2)
	if got := turns(); got != 1 {
		t.Fatalf("turns in the new session = %d, want 1", got)
	}

	// A later assignment still resets the count, as before.
	addAt("activity", 1, "agent", `{"activity_type":"assigned_user_change"}`, 1)
	if got := turns(); got != 0 {
		t.Fatalf("turns after a new assignment = %d, want 0", got)
	}
}
