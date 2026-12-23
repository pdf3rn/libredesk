package autoresolve

import (
	"errors"
	"slices"
	"strings"
	"testing"

	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	mmodels "github.com/abhinavxd/libredesk/internal/media/models"
	"github.com/abhinavxd/libredesk/internal/testutil"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/zerodha/logf"
)

// fakeConversations records the changes and resolves in the database, like the real manager.
type fakeConversations struct {
	db         *sqlx.DB
	resolved   []string
	csat       map[string]bool
	notes      map[string]string
	added      map[string][]string
	removed    map[string][]string
	unassigned []string
	resolveErr error
}

func (f *fakeConversations) AutoResolveConversation(uuid string, _ umodels.User, sendCSAT bool) error {
	if f.resolveErr != nil {
		return f.resolveErr
	}
	f.resolved = append(f.resolved, uuid)
	f.csat[uuid] = sendCSAT
	f.db.MustExec(`UPDATE conversations SET status_id = (SELECT id FROM conversation_statuses WHERE name = 'Resolved') WHERE uuid = $1`, uuid)
	return nil
}

func (f *fakeConversations) RemoveConversationAssignee(uuid, typ string, _ umodels.User) error {
	if typ != cmodels.AssigneeTypeUser {
		return errors.New("unexpected assignee type " + typ)
	}
	f.unassigned = append(f.unassigned, uuid)
	return nil
}

func (f *fakeConversations) SetConversationTags(uuid, action string, names []string, _ umodels.User) error {
	switch action {
	case "add_tags":
		f.added[uuid] = names
	case "remove_tags":
		f.removed[uuid] = names
	default:
		return errors.New("unexpected tag action " + action)
	}
	return nil
}

func (f *fakeConversations) SendPrivateNote(_ []mmodels.Media, senderID int, uuid, content string, _ []cmodels.MentionInput) (cmodels.Message, error) {
	if senderID != 1 {
		return cmodels.Message{}, errors.New("note not sent by the system user")
	}
	f.notes[uuid] = content
	return cmodels.Message{}, nil
}

type systemUsers struct{}

func (systemUsers) GetSystemUser() (umodels.User, error) { return umodels.User{ID: 1}, nil }

type fixture struct {
	db        *sqlx.DB
	m         *Manager
	convs     *fakeConversations
	inboxID   int
	agentID   int
	contactID int
}

func newFixture(t *testing.T, name string) fixture {
	t.Helper()
	f := fixture{db: testutil.NewDB(t, name)}
	must := func(dest any, q string, args ...any) {
		t.Helper()
		if err := f.db.Get(dest, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(&f.inboxID, `INSERT INTO inboxes (name, channel) VALUES ('Web', 'api') RETURNING id`)
	must(&f.agentID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('agent', 'agent@example.com', 'Ana', '') RETURNING id`)
	must(&f.contactID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('contact', 'c@example.com', 'Cliente', '') RETURNING id`)
	lo := logf.New(logf.Opts{})
	f.convs = &fakeConversations{db: f.db, csat: map[string]bool{}, notes: map[string]string{}, added: map[string][]string{}, removed: map[string][]string{}}
	var err error
	f.m, err = New(Opts{DB: f.db, Conversations: f.convs, Users: systemUsers{}, Lo: &lo, I18n: testutil.NewI18n(t)})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) save(t *testing.T, c Config) Config {
	t.Helper()
	if c.AfterMinutes == 0 {
		c.AfterMinutes = 24 * 60
	}
	if c.Mode == "" {
		c.Mode = ModeWaitingCustomer
	}
	saved, err := f.m.Save(c)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// conversation creates an open conversation whose last visible message was sent hoursAgo by sender
// ("agent" or "contact"); an empty sender means no message at all, created hoursAgo.
func (f fixture) conversation(t *testing.T, sender string, hoursAgo int) string {
	t.Helper()
	var uuid string
	if err := f.db.Get(&uuid, `INSERT INTO conversations (contact_id, inbox_id, status_id, created_at, last_interaction_sender, last_interaction_at)
		VALUES ($1, $2, (SELECT id FROM conversation_statuses WHERE name = 'Open'), NOW() - make_interval(hours => $3),
			NULLIF($4, '')::message_sender_type, CASE WHEN $4 = '' THEN NULL ELSE NOW() - make_interval(hours => $3) END)
		RETURNING uuid`, f.contactID, f.inboxID, hoursAgo, sender); err != nil {
		t.Fatal(err)
	}
	return uuid
}

func (f fixture) resolve(t *testing.T) int {
	t.Helper()
	n, err := f.m.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f fixture) tag(t *testing.T, name string) int64 {
	t.Helper()
	var id int64
	if err := f.db.Get(&id, `INSERT INTO tags (name) VALUES ($1) RETURNING id`, name); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDefaultsAreOffWaitingForTheCustomerAfterADay(t *testing.T) {
	f := newFixture(t, "auto_resolve_defaults")
	c, err := f.m.Get()
	if err != nil {
		t.Fatal(err)
	}
	if c.Enabled || c.AfterMinutes != 1440 || c.Mode != ModeWaitingCustomer || !c.Unassign || c.SendCSAT {
		t.Fatalf("defaults = %+v", c)
	}
	f.conversation(t, "agent", 100)
	if n := f.resolve(t); n != 0 {
		t.Fatalf("resolved %d while turned off", n)
	}
}

func TestWaitingCustomerNeverResolvesAnUnansweredQuestion(t *testing.T) {
	f := newFixture(t, "auto_resolve_waiting")
	f.save(t, Config{Enabled: true, Unassign: true})
	late := f.conversation(t, "agent", 25)
	early := f.conversation(t, "agent", 23)
	question := f.conversation(t, "contact", 100)
	empty := f.conversation(t, "", 100)
	snoozed := f.conversation(t, "agent", 100)
	f.db.MustExec(`UPDATE conversations SET status_id = (SELECT id FROM conversation_statuses WHERE name = 'Snoozed') WHERE uuid = $1`, snoozed)

	if n := f.resolve(t); n != 1 || !slices.Equal(f.convs.resolved, []string{late}) {
		t.Fatalf("resolved %d: %v, want only %s", n, f.convs.resolved, late)
	}
	if f.convs.csat[late] {
		t.Fatal("the survey went out although the setting keeps it off")
	}
	for _, uuid := range []string{early, question, empty, snoozed} {
		if slices.Contains(f.convs.resolved, uuid) {
			t.Fatalf("%s should stay open", uuid)
		}
	}
	if n := f.resolve(t); n != 0 {
		t.Fatalf("a resolved conversation was resolved again (%d)", n)
	}
}

func TestWaitingCustomerKeepsWhatABotHandedOff(t *testing.T) {
	f := newFixture(t, "auto_resolve_bot_handoff")
	f.save(t, Config{Enabled: true})
	var botID int
	if err := f.db.Get(&botID, `INSERT INTO users (type, email, first_name, last_name) VALUES ('ai_assistant', 'bot@example.com', 'Bot', '') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	// wroteLast sets who sent the last visible message and who holds the conversation now.
	wroteLast := func(uuid string, senderID int, assignedID any) {
		f.db.MustExec(`UPDATE conversations SET last_interaction_sender_id = $2, assigned_user_id = $3 WHERE uuid = $1`, uuid, senderID, assignedID)
	}
	handedToTeam := f.conversation(t, "agent", 25)
	wroteLast(handedToTeam, botID, nil)
	handedToAgent := f.conversation(t, "agent", 25)
	wroteLast(handedToAgent, botID, f.agentID)
	botWaits := f.conversation(t, "agent", 25)
	wroteLast(botWaits, botID, botID)
	agentWaits := f.conversation(t, "agent", 25)
	wroteLast(agentWaits, f.agentID, f.agentID)

	f.resolve(t)
	slices.Sort(f.convs.resolved)
	want := []string{botWaits, agentWaits}
	slices.Sort(want)
	if !slices.Equal(f.convs.resolved, want) {
		t.Fatalf("resolved %v, want only the ones still waiting on the customer %v", f.convs.resolved, want)
	}
}

func TestAnyInactiveResolvesWhoeverWroteLast(t *testing.T) {
	f := newFixture(t, "auto_resolve_any")
	f.save(t, Config{Enabled: true, Mode: ModeAnyInactive, AfterMinutes: 60, SendCSAT: true})
	question := f.conversation(t, "contact", 2)
	empty := f.conversation(t, "", 2)
	recent := f.conversation(t, "contact", 0)
	if n := f.resolve(t); n != 2 {
		t.Fatalf("resolved %d: %v", n, f.convs.resolved)
	}
	if !slices.Contains(f.convs.resolved, question) || !slices.Contains(f.convs.resolved, empty) || slices.Contains(f.convs.resolved, recent) {
		t.Fatalf("resolved %v", f.convs.resolved)
	}
	if !f.convs.csat[question] {
		t.Fatal("the survey setting was not passed on")
	}
}

func TestExceptions(t *testing.T) {
	f := newFixture(t, "auto_resolve_exceptions")
	vip := f.tag(t, "vip")
	f.save(t, Config{Enabled: true, OnlyUnassigned: true, ExcludeTagIDs: pq.Int64Array{vip}})
	free := f.conversation(t, "agent", 30)
	assigned := f.conversation(t, "agent", 30)
	f.db.MustExec(`UPDATE conversations SET assigned_user_id = $1 WHERE uuid = $2`, f.agentID, assigned)
	tagged := f.conversation(t, "agent", 30)
	f.db.MustExec(`INSERT INTO conversation_tags (conversation_id, tag_id) SELECT id, $1 FROM conversations WHERE uuid = $2`, vip, tagged)
	scheduled := f.conversation(t, "agent", 30)
	f.db.MustExec(`INSERT INTO conversation_messages (conversation_id, type, status, content, sender_id, sender_type, scheduled_at)
		SELECT id, 'outgoing', 'pending', 'Seguimiento', $1, 'agent', NOW() + INTERVAL '1 day' FROM conversations WHERE uuid = $2`, f.agentID, scheduled)

	if n := f.resolve(t); n != 1 || f.convs.resolved[0] != free {
		t.Fatalf("resolved %v, want only %s", f.convs.resolved, free)
	}
}

func TestExtraChangesWhenResolving(t *testing.T) {
	f := newFixture(t, "auto_resolve_changes")
	closed := f.tag(t, "cerrado-auto")
	pending := f.tag(t, "pendiente")
	f.save(t, Config{
		Enabled: true, Unassign: true,
		AddTags: true, AddTagIDs: pq.Int64Array{closed},
		RemoveTags: true, RemoveTagIDs: pq.Int64Array{pending},
		AddNote: true, Note: "Sin respuesta del cliente.\n<b>24 h</b>",
	})
	assigned := f.conversation(t, "agent", 30)
	f.db.MustExec(`UPDATE conversations SET assigned_user_id = $1 WHERE uuid = $2`, f.agentID, assigned)
	free := f.conversation(t, "agent", 30)

	if n := f.resolve(t); n != 2 {
		t.Fatalf("resolved %d", n)
	}
	if !slices.Equal(f.convs.unassigned, []string{assigned}) {
		t.Fatalf("unassigned %v, want only the assigned conversation", f.convs.unassigned)
	}
	for _, uuid := range []string{assigned, free} {
		if !slices.Equal(f.convs.added[uuid], []string{"cerrado-auto"}) || !slices.Equal(f.convs.removed[uuid], []string{"pendiente"}) {
			t.Fatalf("tags of %s: added %v removed %v", uuid, f.convs.added[uuid], f.convs.removed[uuid])
		}
		if f.convs.notes[uuid] != "<p>Sin respuesta del cliente.</p><p>&lt;b&gt;24 h&lt;/b&gt;</p>" {
			t.Fatalf("note = %q", f.convs.notes[uuid])
		}
	}
}

func TestFailedResolveChangesNothingElse(t *testing.T) {
	f := newFixture(t, "auto_resolve_failure")
	f.save(t, Config{Enabled: true, AddNote: true, Note: "Resuelto"})
	f.conversation(t, "agent", 30)
	f.convs.resolveErr = errors.New("db down")
	if n := f.resolve(t); n != 0 || len(f.convs.notes) != 0 {
		t.Fatalf("resolved %d with notes %v", n, f.convs.notes)
	}
}

func TestSaveValidates(t *testing.T) {
	f := newFixture(t, "auto_resolve_validation")
	kept := f.tag(t, "kept")
	for name, c := range map[string]Config{
		"too short":        {AfterMinutes: 30, Mode: ModeWaitingCustomer},
		"too long":         {AfterMinutes: MaxMinutes + 1, Mode: ModeWaitingCustomer},
		"unknown mode":     {AfterMinutes: 60, Mode: "whenever"},
		"note missing":     {AfterMinutes: 60, Mode: ModeWaitingCustomer, AddNote: true, Note: "   "},
		"note too long":    {AfterMinutes: 60, Mode: ModeWaitingCustomer, Note: strings.Repeat("a", MaxNoteChars+1)},
		"no tags to add":   {AfterMinutes: 60, Mode: ModeWaitingCustomer, AddTags: true, AddTagIDs: pq.Int64Array{999}},
		"no tags to clear": {AfterMinutes: 60, Mode: ModeWaitingCustomer, RemoveTags: true},
	} {
		_, err := f.m.Save(c)
		var e envelope.Error
		if !errors.As(err, &e) || e.ErrorType != envelope.InputError {
			t.Errorf("%s: err = %v, want an input error", name, err)
		}
	}

	saved := f.save(t, Config{ExcludeTagIDs: pq.Int64Array{kept, 999, kept}, Note: "  hola  "})
	if !slices.Equal([]int64(saved.ExcludeTagIDs), []int64{kept}) || saved.Note != "hola" {
		t.Fatalf("saved %+v, want unknown and repeated tags dropped and the note trimmed", saved)
	}
}
