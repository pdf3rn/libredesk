package aifallback

import (
	"errors"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/testutil"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/jmoiron/sqlx"
	"github.com/zerodha/logf"
)

type recordingAssigner struct {
	db       *sqlx.DB
	assigned map[string]int
	err      error
}

func (a *recordingAssigner) UpdateConversationUserAssignee(uuid string, assigneeID int, _ umodels.User) error {
	if a.err != nil {
		return a.err
	}
	a.assigned[uuid] = assigneeID
	a.db.MustExec(`UPDATE conversations SET assigned_user_id = $1 WHERE uuid = $2`, assigneeID, uuid)
	return nil
}

type systemUsers struct{}

func (systemUsers) GetSystemUser() (umodels.User, error) { return umodels.User{ID: 1}, nil }

type fixture struct {
	db          *sqlx.DB
	m           *Manager
	assigner    *recordingAssigner
	inboxID     int
	assistantID int
	botUserID   int
	agentID     int
	contactID   int
}

func newFixture(t *testing.T, name string) fixture {
	t.Helper()
	f := fixture{db: testutil.NewDB(t, name)}
	f.db.MustExec(`UPDATE users SET availability_status = 'offline'`)
	must := func(dest any, q string, args ...any) {
		t.Helper()
		if err := f.db.Get(dest, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(&f.inboxID, `INSERT INTO inboxes (name, channel) VALUES ('Web', 'api') RETURNING id`)
	must(&f.botUserID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('ai_assistant', 'bot@example.com', 'Lola', '') RETURNING id`)
	must(&f.assistantID, `INSERT INTO ai_assistants (user_id) VALUES ($1) RETURNING id`, f.botUserID)
	must(&f.agentID, `INSERT INTO users (type, email, first_name, last_name, availability_status) VALUES ('agent', 'agent@example.com', 'Ana', '', 'offline') RETURNING id`)
	must(&f.contactID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('contact', 'c@example.com', 'Cliente', '') RETURNING id`)
	lo := logf.New(logf.Opts{})
	f.assigner = &recordingAssigner{db: f.db, assigned: map[string]int{}}
	var err error
	f.m, err = New(Opts{DB: f.db, Assigner: f.assigner, Users: systemUsers{}, Lo: &lo, I18n: testutil.NewI18n(t)})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) enable(t *testing.T, c Config) {
	t.Helper()
	c.Enabled = true
	c.AssistantID = f.assistantID
	if c.AfterMinutes == 0 {
		c.AfterMinutes = 10
	}
	if c.ActiveWhen == "" {
		c.ActiveWhen = WhenAlways
	}
	if c.Scope == "" {
		c.Scope = ScopeUnassigned
	}
	if _, err := f.m.Save(f.inboxID, c); err != nil {
		t.Fatal(err)
	}
	// Turned on an hour ago, so the waits below ran out after it.
	f.db.MustExec(`UPDATE inbox_ai_fallbacks SET enabled_at = NOW() - INTERVAL '1 hour' WHERE inbox_id = $1`, f.inboxID)
}

// conversation creates an open conversation whose customer has waited the given minutes.
func (f fixture) conversation(t *testing.T, waited int) string {
	t.Helper()
	var uuid string
	if err := f.db.Get(&uuid, `INSERT INTO conversations (contact_id, inbox_id, status_id, waiting_since)
		VALUES ($1, $2, (SELECT id FROM conversation_statuses WHERE name = 'Open'), NOW() - make_interval(mins => $3)) RETURNING uuid`,
		f.contactID, f.inboxID, waited); err != nil {
		t.Fatal(err)
	}
	return uuid
}

func (f fixture) handOver(t *testing.T) int {
	t.Helper()
	n, err := f.m.HandOver()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHandOverAfterTheWait(t *testing.T) {
	f := newFixture(t, "ai_fallback_wait")
	f.enable(t, Config{AfterMinutes: 10})
	late := f.conversation(t, 12)
	early := f.conversation(t, 5)
	answered := f.conversation(t, 30)
	f.db.MustExec(`UPDATE conversations SET waiting_since = NULL WHERE uuid = $1`, answered)
	resolved := f.conversation(t, 30)
	f.db.MustExec(`UPDATE conversations SET status_id = (SELECT id FROM conversation_statuses WHERE name = 'Resolved') WHERE uuid = $1`, resolved)
	taken := f.conversation(t, 30)
	f.db.MustExec(`UPDATE conversations SET assigned_user_id = $1 WHERE uuid = $2`, f.agentID, taken)

	if n := f.handOver(t); n != 1 {
		t.Fatalf("handed over %d, want 1", n)
	}
	if f.assigner.assigned[late] != f.botUserID {
		t.Fatalf("assigned = %v, want the late conversation to the assistant", f.assigner.assigned)
	}

	// Once per conversation: after the assistant hands it back the customer may still be waiting.
	f.db.MustExec(`UPDATE conversations SET assigned_user_id = NULL WHERE uuid = $1`, late)
	f.db.MustExec(`UPDATE conversations SET waiting_since = NOW() - INTERVAL '20 minutes' WHERE uuid = $1`, early)
	if n := f.handOver(t); n != 1 || f.assigner.assigned[early] != f.botUserID {
		t.Fatalf("second round handed %d: %v", n, f.assigner.assigned)
	}
	if n := f.handOver(t); n != 0 {
		t.Fatalf("a conversation was handed over twice")
	}
}

func TestHandOverUnansweredAgentConversations(t *testing.T) {
	f := newFixture(t, "ai_fallback_unanswered")
	f.enable(t, Config{Scope: ScopeUnanswered})
	taken := f.conversation(t, 30)
	f.db.MustExec(`UPDATE conversations SET assigned_user_id = $1 WHERE uuid = $2`, f.agentID, taken)
	if n := f.handOver(t); n != 1 || f.assigner.assigned[taken] != f.botUserID {
		t.Fatalf("handed %d: %v", n, f.assigner.assigned)
	}
}

func TestHandOverSkipsTheBacklogAndDisabledSetups(t *testing.T) {
	f := newFixture(t, "ai_fallback_backlog")
	f.enable(t, Config{})
	f.db.MustExec(`UPDATE inbox_ai_fallbacks SET enabled_at = NOW() WHERE inbox_id = $1`, f.inboxID)
	backlog := f.conversation(t, 180)
	if n := f.handOver(t); n != 0 {
		t.Fatal("turning the setting on swept a wait that had already run out")
	}
	// A new wait that runs out after it was turned on.
	f.db.MustExec(`UPDATE inbox_ai_fallbacks SET enabled_at = NOW() - INTERVAL '5 minutes' WHERE inbox_id = $1`, f.inboxID)
	f.db.MustExec(`UPDATE conversations SET waiting_since = NOW() - INTERVAL '11 minutes' WHERE uuid = $1`, backlog)

	f.db.MustExec(`UPDATE ai_assistants SET enabled = false WHERE id = $1`, f.assistantID)
	if n := f.handOver(t); n != 0 {
		t.Fatal("handed to a disabled assistant")
	}
	f.db.MustExec(`UPDATE ai_assistants SET enabled = true WHERE id = $1`, f.assistantID)
	f.db.MustExec(`UPDATE inbox_ai_fallbacks SET enabled = false WHERE inbox_id = $1`, f.inboxID)
	if n := f.handOver(t); n != 0 {
		t.Fatal("handed over with the setting off")
	}
	f.db.MustExec(`UPDATE inbox_ai_fallbacks SET enabled = true WHERE inbox_id = $1`, f.inboxID)
	if n := f.handOver(t); n != 1 {
		t.Fatalf("handed %d, want 1", n)
	}
}

func TestHandOverOutsideBusinessHours(t *testing.T) {
	f := newFixture(t, "ai_fallback_hours")
	f.enable(t, Config{ActiveWhen: WhenOutsideBusinessHours})
	f.conversation(t, 30)
	var bhID int
	if err := f.db.Get(&bhID, `INSERT INTO business_hours (name, is_always_open, hours) VALUES ('Siempre', true, '{}') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	f.db.MustExec(`UPDATE settings SET value = to_jsonb($1::TEXT) WHERE key = 'app.business_hours_id'`, bhID)
	f.db.MustExec(`UPDATE settings SET value = '"Europe/Madrid"' WHERE key = 'app.timezone'`)
	if n := f.handOver(t); n != 0 {
		t.Fatal("handed over while open")
	}
	// Closed every day.
	f.db.MustExec(`UPDATE business_hours SET is_always_open = false, hours = '{}' WHERE id = $1`, bhID)
	if n := f.handOver(t); n != 1 {
		t.Fatalf("handed %d while closed, want 1", n)
	}
}

func TestHandOverWithoutBusinessHoursNeverApplies(t *testing.T) {
	f := newFixture(t, "ai_fallback_no_hours")
	f.enable(t, Config{ActiveWhen: WhenOutsideBusinessHours})
	f.db.MustExec(`UPDATE settings SET value = '""' WHERE key = 'app.business_hours_id'`)
	f.conversation(t, 30)
	if n := f.handOver(t); n != 0 {
		t.Fatal("without business hours the business counts as open")
	}
}

func TestHandOverWhenNoAgentsOnline(t *testing.T) {
	f := newFixture(t, "ai_fallback_online")
	f.enable(t, Config{ActiveWhen: WhenNoAgentsOnline})
	uuid := f.conversation(t, 30)
	f.db.MustExec(`UPDATE users SET availability_status = 'online' WHERE id = $1`, f.agentID)
	if n := f.handOver(t); n != 0 {
		t.Fatal("handed over with an agent online")
	}
	// The conversation's team decides: an online agent of another team does not count.
	var teamID int
	if err := f.db.Get(&teamID, `INSERT INTO teams (name, conversation_assignment_type, timezone) VALUES ('Ventas', 'Manual', 'UTC') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	f.db.MustExec(`UPDATE conversations SET assigned_team_id = $1 WHERE uuid = $2`, teamID, uuid)
	if n := f.handOver(t); n != 1 {
		t.Fatalf("handed %d, want 1", n)
	}
}

func TestHandOverRetriesWhenAssigningFails(t *testing.T) {
	f := newFixture(t, "ai_fallback_assign_error")
	f.enable(t, Config{})
	f.conversation(t, 30)
	f.assigner.err = errors.New("database unavailable")
	if n := f.handOver(t); n != 0 {
		t.Fatal("counted a failed assignment")
	}
	f.assigner.err = nil
	if n := f.handOver(t); n != 1 {
		t.Fatalf("handed %d after the failure, want 1", n)
	}
}

func TestSaveValidates(t *testing.T) {
	f := newFixture(t, "ai_fallback_save")
	base := Config{Enabled: true, AssistantID: f.assistantID, AfterMinutes: 10, ActiveWhen: WhenAlways, Scope: ScopeUnassigned}
	for name, mutate := range map[string]func(*Config){
		"too few minutes":   func(c *Config) { c.AfterMinutes = 0 },
		"too many minutes":  func(c *Config) { c.AfterMinutes = 1441 },
		"unknown when":      func(c *Config) { c.ActiveWhen = "sometimes" },
		"unknown scope":     func(c *Config) { c.Scope = "all" },
		"missing assistant": func(c *Config) { c.AssistantID = 0 },
		"unknown assistant": func(c *Config) { c.AssistantID = 9999 },
	} {
		c := base
		mutate(&c)
		if _, err := f.m.Save(f.inboxID, c); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	f.db.MustExec(`UPDATE ai_assistants SET enabled = false WHERE id = $1`, f.assistantID)
	if _, err := f.m.Save(f.inboxID, base); err == nil {
		t.Error("enabled with a disabled assistant")
	}
	// Off, it can be saved without an assistant.
	off := base
	off.Enabled, off.AssistantID = false, 0
	if _, err := f.m.Save(f.inboxID, off); err != nil {
		t.Fatal(err)
	}

	f.db.MustExec(`UPDATE ai_assistants SET enabled = true WHERE id = $1`, f.assistantID)
	saved, err := f.m.Save(f.inboxID, base)
	if err != nil || saved != (Config{InboxID: f.inboxID, Enabled: true, AssistantID: f.assistantID, AfterMinutes: 10, ActiveWhen: WhenAlways, Scope: ScopeUnassigned}) {
		t.Fatalf("saved = %+v err=%v", saved, err)
	}
	got, err := f.m.Get(f.inboxID)
	if err != nil || got != saved {
		t.Fatalf("got = %+v err=%v", got, err)
	}
	// Saving again keeps the moment it was turned on.
	var before, after time.Time
	f.db.Get(&before, `SELECT enabled_at FROM inbox_ai_fallbacks WHERE inbox_id = $1`, f.inboxID)
	if _, err := f.m.Save(f.inboxID, base); err != nil {
		t.Fatal(err)
	}
	f.db.Get(&after, `SELECT enabled_at FROM inbox_ai_fallbacks WHERE inbox_id = $1`, f.inboxID)
	if !after.Equal(before) {
		t.Fatal("saving an enabled setting moved enabled_at")
	}
}

func TestGetDefault(t *testing.T) {
	f := newFixture(t, "ai_fallback_default")
	got, err := f.m.Get(f.inboxID)
	if err != nil || got != (Config{InboxID: f.inboxID, AfterMinutes: 10, ActiveWhen: WhenAlways, Scope: ScopeUnassigned}) {
		t.Fatalf("got = %+v err=%v", got, err)
	}
}
