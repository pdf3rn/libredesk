package migrations

import (
	"slices"
	"testing"

	"github.com/abhinavxd/libredesk/internal/testutil"
)

// An install with the old two-factor tables ends up with the ones in schema.sql.
func TestV2_10_0_RC3_21ReplacesOldTwoFactorTables(t *testing.T) {
	db := testutil.NewDB(t, "migration_v2_10_0_rc3_21")
	columns := func() []string {
		var out []string
		if err := db.Select(&out, `SELECT table_name || '.' || column_name || ':' || data_type || ':' || is_nullable || ':' || COALESCE(column_default, '')
			FROM information_schema.columns
			WHERE table_name IN ('user_two_factor', 'user_recovery_codes')
			ORDER BY table_name, column_name`); err != nil {
			t.Fatal(err)
		}
		return out
	}
	dropOld := func() {
		tx := db.MustBegin()
		if err := V2_10_0_RC3_21(tx, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	want := columns()

	var id int
	if err := db.Get(&id, `INSERT INTO users (type, email, first_name) VALUES ('agent', 'ana@example.com', 'Ana') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	db.MustExec(`DROP TABLE user_two_factor`)
	if err := V2_10_0_RC3_4(db, nil, nil); err != nil {
		t.Fatal(err)
	}
	db.MustExec(`INSERT INTO user_two_factor (user_id, secret, enabled_at) VALUES ($1, 'x', NOW())`, id)
	dropOld()
	if err := V2_11_0_RC2(db, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := columns(); !slices.Equal(got, want) {
		t.Fatalf("migrations made %v, schema.sql has %v", got, want)
	}

	// Running it again must not touch the new table.
	db.MustExec(`INSERT INTO user_two_factor (user_id, secret, enabled) VALUES ($1, 'x', true)`, id)
	dropOld()
	var rows int
	if err := db.Get(&rows, `SELECT COUNT(*) FROM user_two_factor`); err != nil || rows != 1 {
		t.Fatalf("new two-factor rows = %d, %v", rows, err)
	}
}
