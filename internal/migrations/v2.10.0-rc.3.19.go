package migrations

import (
	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V2_10_0_RC3_19 turns macros into quick replies: a shortcut typed after "/" in the reply box,
// a category, the inboxes they are offered in, and a log of who used them and where.
func V2_10_0_RC3_19(tx *sqlx.Tx, _ stuffbin.FileSystem, _ *koanf.Koanf) error {
	_, err := tx.Exec(`
		ALTER TABLE macros ADD COLUMN IF NOT EXISTS shortcut TEXT NULL;
		ALTER TABLE macros ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT '';
		ALTER TABLE macros ADD COLUMN IF NOT EXISTS inbox_ids INT[] NOT NULL DEFAULT '{}';
		ALTER TABLE macros DROP CONSTRAINT IF EXISTS constraint_macros_on_shortcut;
		ALTER TABLE macros ADD CONSTRAINT constraint_macros_on_shortcut CHECK (shortcut IS NULL OR shortcut ~ '^[a-z0-9_-]{2,25}$');
		ALTER TABLE macros DROP CONSTRAINT IF EXISTS constraint_macros_on_category;
		ALTER TABLE macros ADD CONSTRAINT constraint_macros_on_category CHECK (length(category) <= 60);
		CREATE UNIQUE INDEX IF NOT EXISTS index_uniq_macros_on_shortcut
			ON macros (shortcut, visibility, COALESCE(user_id, 0), COALESCE(team_id, 0)) WHERE shortcut IS NOT NULL;

		CREATE TABLE IF NOT EXISTS macro_usages (
			id BIGSERIAL PRIMARY KEY,
			created_at TIMESTAMPTZ DEFAULT NOW() NOT NULL,
			macro_id INT NOT NULL REFERENCES macros(id) ON DELETE CASCADE ON UPDATE CASCADE,
			user_id BIGINT NULL REFERENCES users(id) ON DELETE SET NULL ON UPDATE CASCADE,
			conversation_id BIGINT NULL REFERENCES conversations(id) ON DELETE SET NULL ON UPDATE CASCADE
		);
		CREATE INDEX IF NOT EXISTS index_macro_usages_on_macro_id_and_created_at ON macro_usages (macro_id, created_at);
		CREATE INDEX IF NOT EXISTS index_macro_usages_on_created_at ON macro_usages (created_at);
	`)
	return err
}
