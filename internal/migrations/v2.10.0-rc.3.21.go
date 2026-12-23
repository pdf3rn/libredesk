package migrations

import (
	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V2_10_0_RC3_21 drops the two-factor tables of v2.10.0-rc.3.4, so v2.11.0-rc.2 can create the ones
// that replace them. Agents who had two-factor on must set it up again.
func V2_10_0_RC3_21(tx *sqlx.Tx, _ stuffbin.FileSystem, _ *koanf.Koanf) error {
	_, err := tx.Exec(`
		DO $$ BEGIN
			-- Only the old table has this column: a table with the new layout is kept.
			IF EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'user_two_factor' AND column_name = 'enabled_at'
			) THEN
				DROP TABLE user_two_factor;
			END IF;
		END $$;
		DROP TABLE IF EXISTS user_recovery_codes;
	`)
	return err
}
