package macro

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
)

func TestShortcutsAndInboxes(t *testing.T) {
	mgr, db := newTestManager(t)
	var agentID, otherID int
	_ = db.Get(&agentID, `INSERT INTO users (type, email, first_name) VALUES ('agent', 'a@example.com', 'A') RETURNING id`)
	_ = db.Get(&otherID, `INSERT INTO users (type, email, first_name) VALUES ('agent', 'b@example.com', 'B') RETURNING id`)
	var inboxA, inboxB int
	_ = db.Get(&inboxA, `INSERT INTO inboxes (channel, config, name, "from") VALUES ('api', '{}', 'A', '') RETURNING id`)
	_ = db.Get(&inboxB, `INSERT INTO inboxes (channel, config, name, "from") VALUES ('api', '{}', 'B', '') RETURNING id`)
	create := func(f Fields) (int, error) {
		f.VisibleWhen = []string{"replying"}
		f.Actions = json.RawMessage(`[]`)
		m, err := mgr.Create(f)
		return m.ID, err
	}
	envio, err := create(Fields{Name: "Envíos", MessageContent: "<p>Enviamos en <b>24 h</b></p>", Visibility: "all", Shortcut: "/Envio", Category: " Logística "})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := mgr.Get(envio)
	if got.Shortcut != "envio" || got.Category != "Logística" || len(got.InboxIDs) != 0 {
		t.Fatalf("stored %+v", got)
	}
	envioExpress, _ := create(Fields{Name: "Express", MessageContent: "<p>urgente</p>", Visibility: "all", Shortcut: "envio-express"})
	onlyB, _ := create(Fields{Name: "Solo B", MessageContent: "<p>b</p>", Visibility: "all", InboxIDs: []int{inboxB}})
	popular, _ := create(Fields{Name: "Popular envio info", MessageContent: "<p>p</p>", Visibility: "all"})
	for i := 0; i < 5; i++ {
		_ = mgr.RecordUse(popular, agentID, 0)
	}

	// A taken shortcut in the same scope is refused; personal shortcuts of different agents may repeat.
	if _, err := create(Fields{Name: "dup", MessageContent: "x", Visibility: "all", Shortcut: "envio"}); !isConflict(err) {
		t.Fatalf("duplicate shortcut: %v", err)
	}
	if _, err := create(Fields{Name: "mine", MessageContent: "x", Visibility: "user", UserID: &agentID, Shortcut: "hola"}); err != nil {
		t.Fatal(err)
	}
	if _, err := create(Fields{Name: "theirs", MessageContent: "x", Visibility: "user", UserID: &otherID, Shortcut: "hola"}); err != nil {
		t.Fatal(err)
	}
	if _, err := create(Fields{Name: "bad", MessageContent: "x", Visibility: "all", Shortcut: "no spaces"}); err == nil {
		t.Fatal("a shortcut with spaces was stored")
	}

	// The exact shortcut comes first, then shortcuts starting with it, then the rest by use.
	res, err := mgr.SearchCompact("/envio", "replying", agentID, nil, inboxA)
	if err != nil {
		t.Fatal(err)
	}
	var order []int
	for _, m := range res {
		order = append(order, m.ID)
	}
	if len(order) != 3 || order[0] != envio || order[1] != envioExpress || order[2] != popular {
		t.Fatalf("order %v, want %v", order, []int{envio, envioExpress, popular})
	}
	if res[0].Preview != "Enviamos en 24 h" || string(res[0].Attachments) != "[]" {
		t.Fatalf("preview %q attachments %s", res[0].Preview, res[0].Attachments)
	}
	// Content matches too, and inbox-limited macros only show in their inbox.
	ids := func(rows []int) map[int]bool {
		m := map[int]bool{}
		for _, r := range rows {
			m[r] = true
		}
		return m
	}
	all, _ := mgr.SearchCompact("", "replying", agentID, nil, inboxA)
	var allIDs []int
	for _, m := range all {
		allIDs = append(allIDs, m.ID)
	}
	if ids(allIDs)[onlyB] {
		t.Fatal("a macro limited to inbox B showed in inbox A")
	}
	inB, _ := mgr.SearchCompact("", "replying", agentID, nil, inboxB)
	var bIDs []int
	for _, m := range inB {
		bIDs = append(bIDs, m.ID)
	}
	if !ids(bIDs)[onlyB] {
		t.Fatal("a macro limited to inbox B is missing there")
	}
	urgent, _ := mgr.SearchCompact("urgente", "replying", agentID, nil, 0)
	if len(urgent) != 1 || urgent[0].ID != envioExpress {
		t.Fatalf("content search: %+v", urgent)
	}

	// Personal list.
	mineList, _ := mgr.GetAllCompact("", 0, 0, agentID)
	if len(mineList) != 1 || mineList[0].Name != "mine" {
		t.Fatalf("personal list: %+v", mineList)
	}

	// Usage stats.
	from := time.Now().Add(-time.Hour)
	stats, err := mgr.UsageStats(from, time.Now().Add(time.Hour))
	if err != nil || len(stats) == 0 || stats[0].MacroID != popular || stats[0].Uses != 5 || !strings.Contains(string(stats[0].Agents), `"uses":5`) {
		t.Fatalf("stats %+v %v", stats, err)
	}
	if stats, _ := mgr.UsageStats(time.Now().Add(time.Hour), time.Now().Add(2*time.Hour)); stats[0].Uses != 0 {
		t.Fatalf("future stats %+v", stats[0])
	}
}

func TestLinkAttachments(t *testing.T) {
	mgr, db := newTestManager(t)
	var agentID, otherID int
	_ = db.Get(&agentID, `INSERT INTO users (type, email, first_name) VALUES ('agent', 'a@example.com', 'A') RETURNING id`)
	_ = db.Get(&otherID, `INSERT INTO users (type, email, first_name) VALUES ('agent', 'b@example.com', 'B') RETURNING id`)
	m, _ := mgr.Create(Fields{Name: "m", MessageContent: "x", Visibility: "all", VisibleWhen: []string{"replying"}, Actions: json.RawMessage(`[]`)})
	media := func(model string, by int) int {
		var id int
		if err := db.Get(&id, `INSERT INTO media (store, filename, content_type, size, model_type, uuid, uploaded_by, private) VALUES ('fs', 'a.png', 'image/png', 10, NULLIF($1, ''), gen_random_uuid(), $2, true) RETURNING id`, model, by); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine, theirs, message := media("macros", agentID), media("macros", otherID), media("", agentID)
	if err := mgr.LinkAttachments(m.ID, []int{mine, theirs, message}, agentID); err != nil {
		t.Fatal(err)
	}
	linked := func() []int {
		var out []int
		_ = db.Select(&out, `SELECT id FROM media WHERE model_type = 'macros' AND model_id = $1 ORDER BY id`, m.ID)
		return out
	}
	if got := linked(); len(got) != 1 || got[0] != mine {
		t.Fatalf("linked %v, want only the agent's own macro upload %d", got, mine)
	}
	// Dropping it releases it for the sweep.
	if err := mgr.LinkAttachments(m.ID, nil, agentID); err != nil {
		t.Fatal(err)
	}
	if got := linked(); len(got) != 0 {
		t.Fatalf("still linked %v", got)
	}
}

func TestRender(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 5, 0, 0, time.UTC)
	d := VarData{
		Contact:         &Contact{FirstName: "Ana <b>", LastName: "López", Email: "", Phone: "+34 600", Attributes: json.RawMessage(`{"plan":"pro","vip":true,"orders":3}`)},
		Agent:           Agent{FirstName: "Luis", LastName: "Pérez", Email: "luis@x.test"},
		ReferenceNumber: "1042", InboxName: "Tienda", Now: now, Lang: "es-ES",
	}
	r := Render(`<p>Hola {{contact.first_name}} {{ contact.last_name }}, soy {{agent.full_name}}. Plan {{contact.attr.plan}} {{attr.vip}} {{contact.attr.orders}}. Ticket #{{conversation.reference_number}} en {{inbox.name}}, {{date}} {{time}}. Correo: {{contact.email|sin correo}} {{contact.email}} {{nope}} {{first_name}}</p>`, d)
	want := `<p>Hola Ana &lt;b&gt; López, soy Luis Pérez. Plan pro true 3. Ticket #1042 en Tienda, 13/12/2026 09:05. Correo: sin correo  {{nope}} Ana &lt;b&gt;</p>`
	if r.Content != want {
		t.Fatalf("got\n%s\nwant\n%s", r.Content, want)
	}
	if strings.Join(r.Missing, ",") != "contact.email" || strings.Join(r.Unknown, ",") != "nope" {
		t.Fatalf("missing %v unknown %v", r.Missing, r.Unknown)
	}
	d.Lang = "en-US"
	if r := Render("{{date}} {{time}}", d); r.Content != "12/13/2026 9:05 AM" {
		t.Fatal(r.Content)
	}
	// A name that is only a phone number reads as empty; without a conversation contact
	// variables are empty.
	d.Contact.FirstName = "+34 600 111 222"
	if r := Render("Hola {{contact.first_name|cliente}}", d); r.Content != "Hola cliente" {
		t.Fatal(r.Content)
	}
	d.Contact = nil
	if r := Render("{{contact.first_name}}{{contact.attr.plan}}", d); r.Content != "" || len(r.Missing) != 2 {
		t.Fatalf("%+v", r)
	}
	known, unknown := UsedVariables("{{contact.first_name}} {{attr.x}} {{bad}} {{date|hoy}}")
	if strings.Join(known, ",") != "contact.attr.x,contact.first_name,date" || strings.Join(unknown, ",") != "bad" {
		t.Fatal(known, unknown)
	}
}

func isConflict(err error) bool {
	var e envelope.Error
	return errors.As(err, &e) && e.ErrorType == envelope.ConflictError
}
