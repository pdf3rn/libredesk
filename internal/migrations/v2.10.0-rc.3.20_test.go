package migrations

import (
	"testing"

	"github.com/abhinavxd/libredesk/internal/testutil"
	"github.com/knadh/stuffbin"
)

func TestV2_10_0_RC3_20(t *testing.T) {
	db := testutil.NewDB(t, "migration_v2_10_0_rc3_20")
	fs, err := stuffbin.NewLocalFS("/", "../../i18n:/i18n")
	if err != nil {
		t.Fatal(err)
	}
	user := func(typ, first, last, email string) int {
		var id int
		if err := db.Get(&id, `INSERT INTO users (type, first_name, last_name, email) VALUES ($1, $2, $3, NULLIF($4, '')) RETURNING id`, typ, first, last, email); err != nil {
			t.Fatal(err)
		}
		return id
	}
	anonymous := user("visitor", "Visitor", "", "")
	fromEmail := user("visitor", "Visitor", "", "visitor@example.test") // named after its email
	named := user("visitor", "Visitor", "Smith", "")
	contact := user("contact", "Visitor", "", "")
	other := user("visitor", "Ana", "", "")

	run := func() {
		tx := db.MustBegin()
		defer tx.Rollback() //nolint:errcheck
		if err := V2_10_0_RC3_20(tx, fs, nil); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	name := func(id int) string {
		var n string
		if err := db.Get(&n, `SELECT first_name FROM users WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// English: nothing to rename.
	db.MustExec(`INSERT INTO settings (key, value) VALUES ('app.lang', '"en-US"') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	run()
	if got := name(anonymous); got != "Visitor" {
		t.Fatalf("en-US renamed the visitor to %q", got)
	}

	db.MustExec(`UPDATE settings SET value = '"es-ES"' WHERE key = 'app.lang'`)
	for range 2 {
		run()
	}
	want := map[int]string{anonymous: "Visitante", fromEmail: "Visitor", named: "Visitor", contact: "Visitor", other: "Ana"}
	for id, w := range want {
		if got := name(id); got != w {
			t.Errorf("user %d: first_name = %q, want %q", id, got, w)
		}
	}
}
