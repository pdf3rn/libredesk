package migrations

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V2_10_0_RC3_20 renames the visitors that were saved as "Visitor" (no name and no email in
// the chat form) to the word for visitor in the app language. New visitors already get it.
func V2_10_0_RC3_20(tx *sqlx.Tx, fs stuffbin.FileSystem, _ *koanf.Koanf) error {
	var lang string
	err := tx.Get(&lang, `SELECT value #>> '{}' FROM settings WHERE key = 'app.lang'`)
	if errors.Is(err, sql.ErrNoRows) || lang == "" || lang == "en-US" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading app language: %w", err)
	}
	b, err := fs.Read("/i18n/" + lang + ".json")
	if err != nil {
		// A language without a file falls back to English, which already says "Visitor".
		return nil
	}
	var messages map[string]string
	if err := json.Unmarshal(b, &messages); err != nil {
		return fmt.Errorf("reading %s: %w", lang, err)
	}
	name := messages["contact.type.visitor"]
	if name == "" || name == "Visitor" {
		return nil
	}
	_, err = tx.Exec(`
		UPDATE users SET first_name = $1, updated_at = NOW()
		WHERE type = 'visitor' AND first_name = 'Visitor' AND last_name = ''
			AND COALESCE(email, '') = ''`, name)
	return err
}
