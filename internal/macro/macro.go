// Package macro provides functionality for managing templated text responses and actions.
package macro

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/dbutil"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/macro/models"
	"github.com/jmoiron/sqlx"
	"github.com/knadh/go-i18n"
	"github.com/lib/pq"
	"github.com/zerodha/logf"
)

var (
	//go:embed queries.sql
	efs embed.FS
)

// Manager is the macro manager.
type Manager struct {
	q    queries
	lo   *logf.Logger
	i18n *i18n.I18n
}

// Predefined queries.
type queries struct {
	Get            *sqlx.Stmt `query:"get"`
	GetAll         *sqlx.Stmt `query:"get-all"`
	GetAllCompact  *sqlx.Stmt `query:"get-all-compact"`
	SearchCompact  *sqlx.Stmt `query:"search-compact"`
	Create         *sqlx.Stmt `query:"create"`
	Update         *sqlx.Stmt `query:"update"`
	Delete         *sqlx.Stmt `query:"delete"`
	IncrUsageCount *sqlx.Stmt `query:"increment-usage-count"`
	InsertUsage    *sqlx.Stmt `query:"insert-usage"`
	LinkMedia      *sqlx.Stmt `query:"link-attachments"`
	UsageStats     *sqlx.Stmt `query:"usage-stats"`
}

// Fields are the editable fields of a macro.
type Fields struct {
	Name           string
	MessageContent string
	UserID, TeamID *int
	Visibility     string
	VisibleWhen    []string
	Actions        json.RawMessage
	Shortcut       string
	Category       string
	InboxIDs       []int
}

// shortcutRe is the shape of a shortcut: what follows "/" in the reply box.
var shortcutRe = regexp.MustCompile(`^[a-z0-9_-]{2,25}$`)

// MaxCategoryLen is the longest category name.
const MaxCategoryLen = 60

// NormalizeShortcut lower-cases a shortcut and drops a leading "/".
func NormalizeShortcut(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "/"))
}

// ValidShortcut reports whether s, normalized, can be a shortcut. Empty is no shortcut.
func ValidShortcut(s string) bool {
	return s == "" || shortcutRe.MatchString(s)
}

// Opts contains the dependencies for the macro manager.
type Opts struct {
	DB   *sqlx.DB
	Lo   *logf.Logger
	I18n *i18n.I18n
}

// New initializes a macro manager.
func New(opts Opts) (*Manager, error) {
	var q queries
	err := dbutil.ScanSQLFile("queries.sql", &q, opts.DB, efs)
	if err != nil {
		return nil, err
	}
	return &Manager{q: q, lo: opts.Lo, i18n: opts.I18n}, nil
}

// Get returns a macro by ID.
func (m *Manager) Get(id int) (models.Macro, error) {
	macro := models.Macro{}
	if err := m.q.Get.Get(&macro, id); err != nil {
		if err == sql.ErrNoRows {
			return macro, envelope.NewError(envelope.NotFoundError, m.i18n.T("validation.notFoundMacro"), nil)
		}
		m.lo.Error("error getting macro", "error", err)
		return macro, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return macro, nil
}

// Create adds a new macro and returns it.
func (m *Manager) Create(f Fields) (models.Macro, error) {
	var id int
	err := m.q.Create.Get(&id, f.Name, f.MessageContent, f.UserID, f.TeamID, f.Visibility, pq.StringArray(f.VisibleWhen), f.Actions,
		NormalizeShortcut(f.Shortcut), strings.TrimSpace(f.Category), pq.Array(nonNilInts(f.InboxIDs)))
	if err != nil {
		return models.Macro{}, m.writeError("creating", err)
	}
	return m.Get(id)
}

// Update modifies an existing macro and returns it.
func (m *Manager) Update(id int, f Fields) (models.Macro, error) {
	var got int
	err := m.q.Update.Get(&got, id, f.Name, f.MessageContent, f.UserID, f.TeamID, f.Visibility, pq.StringArray(f.VisibleWhen), f.Actions,
		NormalizeShortcut(f.Shortcut), strings.TrimSpace(f.Category), pq.Array(nonNilInts(f.InboxIDs)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return models.Macro{}, envelope.NewError(envelope.NotFoundError, m.i18n.T("validation.notFoundMacro"), nil)
		}
		return models.Macro{}, m.writeError("updating", err)
	}
	return m.Get(id)
}

// writeError turns a failed write into an envelope error: a taken shortcut is the user's to fix.
func (m *Manager) writeError(what string, err error) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == "23505" && strings.Contains(pqErr.Constraint, "shortcut") {
		return envelope.NewError(envelope.ConflictError, m.i18n.T("macro.shortcutTaken"), nil)
	}
	m.lo.Error("error "+what+" macro", "error", err)
	return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
}

func nonNilInts(ids []int) []int {
	if ids == nil {
		return []int{}
	}
	return ids
}

// LinkAttachments makes the media ids the macro's files, releasing its other files. Only
// files uploaded for macros by uploadedBy, or already the macro's, are linked.
func (m *Manager) LinkAttachments(id int, mediaIDs []int, uploadedBy int) error {
	if _, err := m.q.LinkMedia.Exec(id, pq.Array(nonNilInts(mediaIDs)), uploadedBy); err != nil {
		m.lo.Error("error linking macro attachments", "macro_id", id, "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return nil
}

// RecordUse counts a use of the macro by an agent, in a conversation when there is one.
func (m *Manager) RecordUse(id, userID, conversationID int) error {
	if _, err := m.q.IncrUsageCount.Exec(id); err != nil {
		m.lo.Error("error incrementing usage count", "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	if _, err := m.q.InsertUsage.Exec(id, userID, conversationID); err != nil {
		m.lo.Error("error recording macro use", "macro_id", id, "error", err)
	}
	return nil
}

// UsageStats returns the uses of every macro between from and to, with its top agents.
func (m *Manager) UsageStats(from, to time.Time) ([]models.Usage, error) {
	out := make([]models.Usage, 0)
	if err := m.q.UsageStats.Select(&out, from, to); err != nil {
		m.lo.Error("error fetching macro usage", "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return out, nil
}

// GetAll returns all macros.
func (m *Manager) GetAll() ([]models.Macro, error) {
	macros := make([]models.Macro, 0)
	err := m.q.GetAll.Select(&macros)
	if err != nil {
		m.lo.Error("error fetching macros", "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return macros, nil
}

// GetAllCompact returns macros without message content filtered by name, shortcut or category,
// all of them when pageSize is 0. With ownerID only that agent's personal macros.
func (m *Manager) GetAllCompact(query string, page, pageSize, ownerID int) ([]models.MacroCompact, error) {
	macros := make([]models.MacroCompact, 0)
	err := m.q.GetAllCompact.Select(&macros, query, pageSize, dbutil.PageOffset(page, pageSize), dbutil.ContainsPattern(query), ownerID)
	if err != nil {
		m.lo.Error("error fetching macros", "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return macros, nil
}

// SearchCompact returns the top macros without message content visible to the given user, in
// the inbox when inboxID is not 0. query matches the shortcut, name, category or content.
func (m *Manager) SearchCompact(query, view string, userID int, teamIDs []int, inboxID int) ([]models.MacroCompact, error) {
	macros := make([]models.MacroCompact, 0)
	query = strings.TrimPrefix(strings.TrimSpace(query), "/")
	err := m.q.SearchCompact.Select(&macros, query, view, userID, pq.Array(teamIDs), dbutil.ContainsPattern(query), inboxID, strings.TrimPrefix(dbutil.ContainsPattern(strings.ToLower(query)), "%"))
	if err != nil {
		m.lo.Error("error searching macros", "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return macros, nil
}

// Delete deletes a macro by ID.
func (m *Manager) Delete(id int) error {
	result, err := m.q.Delete.Exec(id)
	if err != nil {
		m.lo.Error("error deleting macro", "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return envelope.NewError(envelope.NotFoundError, m.i18n.T("validation.notFoundMacro"), nil)
	}
	return nil
}

// IncrementUsageCount increments the usage count of a macro.
func (m *Manager) IncrementUsageCount(id int) error {
	return m.RecordUse(id, 0, 0)
}
