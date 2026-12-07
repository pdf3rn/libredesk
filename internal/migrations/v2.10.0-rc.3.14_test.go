package migrations

import (
	"testing"

	"github.com/abhinavxd/libredesk/internal/testutil"
)

func TestV2_10_0_RC3_14(t *testing.T) {
	db := testutil.NewDB(t, "migration_v2_10_0_rc3_14")
	columns := func() string {
		var cols string
		if err := db.Get(&cols, `SELECT string_agg(column_name || ':' || data_type || ':' || is_nullable || ':' || COALESCE(column_default, ''), ',' ORDER BY column_name)
			FROM information_schema.columns WHERE table_name = 'inbox_ai_fallbacks'`); err != nil {
			t.Fatal(err)
		}
		return cols
	}
	fresh := columns()

	db.MustExec(`DROP TABLE inbox_ai_fallbacks; ALTER TABLE conversations DROP COLUMN ai_fallback_at`)
	for range 2 {
		tx := db.MustBegin()
		if err := V2_10_0_RC3_14(tx, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	if got := columns(); got != fresh {
		t.Fatalf("upgraded table differs from schema.sql:\n%s\n%s", got, fresh)
	}
	var n int
	if err := db.Get(&n, `SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'conversations' AND column_name = 'ai_fallback_at'`); err != nil || n != 1 {
		t.Fatalf("ai_fallback_at columns = %d err=%v", n, err)
	}
}
