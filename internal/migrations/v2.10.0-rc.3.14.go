package migrations

import (
	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V2_10_0_RC3_14 adds the per-inbox setting that hands a conversation nobody answers to an AI assistant.
func V2_10_0_RC3_14(tx *sqlx.Tx, _ stuffbin.FileSystem, _ *koanf.Koanf) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS inbox_ai_fallbacks (
			inbox_id INT PRIMARY KEY REFERENCES inboxes(id) ON DELETE CASCADE ON UPDATE CASCADE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			enabled BOOLEAN NOT NULL DEFAULT false,
			enabled_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			assistant_id INT NULL REFERENCES ai_assistants(id) ON DELETE SET NULL,
			after_minutes INT NOT NULL DEFAULT 10,
			active_when TEXT NOT NULL DEFAULT 'always',
			scope TEXT NOT NULL DEFAULT 'unassigned',
			CONSTRAINT constraint_inbox_ai_fallbacks_on_after_minutes CHECK (after_minutes BETWEEN 1 AND 1440),
			CONSTRAINT constraint_inbox_ai_fallbacks_on_active_when CHECK (active_when IN ('always', 'outside_business_hours', 'no_agents_online')),
			CONSTRAINT constraint_inbox_ai_fallbacks_on_scope CHECK (scope IN ('unassigned', 'unanswered'))
		);
		ALTER TABLE conversations ADD COLUMN IF NOT EXISTS ai_fallback_at TIMESTAMPTZ NULL;
	`)
	return err
}
