package user

import (
	"testing"
)

func TestUpsertChannelContact(t *testing.T) {
	u, db := newTestManager(t)
	upsert := func(identifier, email string) int {
		t.Helper()
		id, err := u.UpsertChannelContact("telegram", identifier, newContact(email, "" /** extID **/, "Ana", ""))
		if err != nil || id == 0 {
			t.Fatalf("upsert %s: %d, %v", identifier, id, err)
		}
		return id
	}
	first := upsert("100", "" /** email **/)
	if again := upsert("100", "" /** email **/); again != first {
		t.Fatalf("the same identifier made contact %d and %d", first, again)
	}

	// An email that a contact already has links the identifier to that contact.
	var known int
	if err := db.Get(&known, `INSERT INTO users (type, email, first_name) VALUES ('contact', 'ana@example.com', 'Ana') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	if id := upsert("200", "ana@example.com"); id != known {
		t.Fatalf("identifier linked to %d, want %d", id, known)
	}
	if id := upsert("200", "" /** email **/); id != known {
		t.Fatalf("linked identifier found contact %d, want %d", id, known)
	}

	// The identifier decides over the email.
	if id := upsert("100", "ana@example.com"); id != first {
		t.Fatalf("known identifier moved to %d, want %d", id, first)
	}
}
