// Package autoresolve resolves conversations that have been inactive for a while, so the inbox shows
// only the ones that are alive. A customer who writes again reopens the conversation as usual.
package autoresolve

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	amodels "github.com/abhinavxd/libredesk/internal/automation/models"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/dbutil"
	"github.com/abhinavxd/libredesk/internal/envelope"
	mmodels "github.com/abhinavxd/libredesk/internal/media/models"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/jmoiron/sqlx"
	"github.com/knadh/go-i18n"
	"github.com/lib/pq"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/logf"
)

//go:embed queries.sql
var efs embed.FS

const (
	// ModeWaitingCustomer resolves only conversations whose last message came from our side: an
	// agent, the API, a bot or an automatic reply. A bot's last reply no longer counts once the bot has
	// handed the conversation to a person.
	ModeWaitingCustomer = "waiting_customer"
	// ModeAnyInactive resolves any conversation nobody has written in, whoever wrote last.
	ModeAnyInactive = "any_inactive"

	MinMinutes   = 60
	MaxMinutes   = 30 * 24 * 60
	MaxNoteChars = 2000
	batchSize    = 100
)

// Config is the setting.
type Config struct {
	Enabled        bool          `db:"enabled" json:"enabled"`
	AfterMinutes   int           `db:"after_minutes" json:"after_minutes"`
	Mode           string        `db:"mode" json:"mode"`
	OnlyUnassigned bool          `db:"only_unassigned" json:"only_unassigned"`
	ExcludeTagIDs  pq.Int64Array `db:"exclude_tag_ids" json:"exclude_tag_ids"`
	Unassign       bool          `db:"unassign" json:"unassign"`
	AddTags        bool          `db:"add_tags" json:"add_tags"`
	AddTagIDs      pq.Int64Array `db:"add_tag_ids" json:"add_tag_ids"`
	RemoveTags     bool          `db:"remove_tags" json:"remove_tags"`
	RemoveTagIDs   pq.Int64Array `db:"remove_tag_ids" json:"remove_tag_ids"`
	AddNote        bool          `db:"add_note" json:"add_note"`
	Note           string        `db:"note" json:"note"`
	SendCSAT       bool          `db:"send_csat" json:"send_csat"`
}

type candidate struct {
	ID             int      `db:"id"`
	UUID           string   `db:"uuid"`
	AssignedUserID null.Int `db:"assigned_user_id"`
}

// Conversations applies the changes to a conversation.
type Conversations interface {
	AutoResolveConversation(uuid string, actor umodels.User, sendCSAT bool) error
	RemoveConversationAssignee(uuid, typ string, actor umodels.User) error
	SetConversationTags(uuid string, action string, tagNames []string, actor umodels.User) error
	SendPrivateNote(media []mmodels.Media, senderID int, conversationUUID, content string, mentions []cmodels.MentionInput) (cmodels.Message, error)
}

// SystemUserStore returns the user that acts for Libredesk itself.
type SystemUserStore interface {
	GetSystemUser() (umodels.User, error)
}

type queries struct {
	GetConfig      *sqlx.Stmt `query:"get-config"`
	SaveConfig     *sqlx.Stmt `query:"save-config"`
	ExistingTagIDs *sqlx.Stmt `query:"existing-tag-ids"`
	TagNames       *sqlx.Stmt `query:"tag-names"`
	GetCandidates  *sqlx.Stmt `query:"get-candidates"`
}

// Manager stores the setting and resolves the inactive conversations.
type Manager struct {
	q     queries
	convs Conversations
	users SystemUserStore
	lo    *logf.Logger
	i18n  *i18n.I18n
}

// Opts holds the dependencies of a Manager.
type Opts struct {
	DB            *sqlx.DB
	Conversations Conversations
	Users         SystemUserStore
	Lo            *logf.Logger
	I18n          *i18n.I18n
}

// New returns a Manager.
func New(opts Opts) (*Manager, error) {
	var q queries
	if err := dbutil.ScanSQLFile("queries.sql", &q, opts.DB, efs); err != nil {
		return nil, err
	}
	return &Manager{q: q, convs: opts.Conversations, users: opts.Users, lo: opts.Lo, i18n: opts.I18n}, nil
}

// Get returns the setting.
func (m *Manager) Get() (Config, error) {
	var c Config
	if err := m.q.GetConfig.Get(&c); err != nil {
		m.lo.Error("error fetching auto resolve setting", "error", err)
		return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return c, nil
}

// Save validates and stores the setting.
func (m *Manager) Save(c Config) (Config, error) {
	if c.AfterMinutes < MinMinutes || c.AfterMinutes > MaxMinutes {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.autoResolve.invalidDuration"), nil)
	}
	if !slices.Contains([]string{ModeWaitingCustomer, ModeAnyInactive}, c.Mode) {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.autoResolve.invalidOption"), nil)
	}
	c.Note = strings.TrimSpace(c.Note)
	if len([]rune(c.Note)) > MaxNoteChars {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.Ts("admin.autoResolve.noteTooLong", "max", strconv.Itoa(MaxNoteChars)), nil)
	}
	if c.AddNote && c.Note == "" {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.autoResolve.noteRequired"), nil)
	}
	var err error
	for _, ids := range []*pq.Int64Array{&c.ExcludeTagIDs, &c.AddTagIDs, &c.RemoveTagIDs} {
		if *ids, err = m.existingTags(*ids); err != nil {
			return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
		}
	}
	if c.AddTags && len(c.AddTagIDs) == 0 || c.RemoveTags && len(c.RemoveTagIDs) == 0 {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.autoResolve.tagsRequired"), nil)
	}
	var saved Config
	if err := m.q.SaveConfig.Get(&saved, c.Enabled, c.AfterMinutes, c.Mode, c.OnlyUnassigned, c.ExcludeTagIDs, c.Unassign,
		c.AddTags, c.AddTagIDs, c.RemoveTags, c.RemoveTagIDs, c.AddNote, c.Note, c.SendCSAT); err != nil {
		m.lo.Error("error saving auto resolve setting", "error", err)
		return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return saved, nil
}

// existingTags drops duplicates and tags that do not exist.
func (m *Manager) existingTags(ids pq.Int64Array) (pq.Int64Array, error) {
	unique := pq.Int64Array{}
	for _, id := range ids {
		if !slices.Contains(unique, id) {
			unique = append(unique, id)
		}
	}
	existing := pq.Int64Array{}
	if len(unique) == 0 {
		return existing, nil
	}
	if err := m.q.ExistingTagIDs.Select(&existing, unique); err != nil {
		m.lo.Error("error checking tags for auto resolve", "error", err)
		return nil, err
	}
	return existing, nil
}

// Run resolves inactive conversations every interval until ctx ends.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := m.Resolve(); err != nil {
				m.lo.Error("error resolving inactive conversations", "error", err)
			}
		}
	}
}

// Resolve resolves a batch of inactive conversations and applies the setting's extra changes to each
// one. It returns how many it resolved.
func (m *Manager) Resolve() (int, error) {
	var candidates []candidate
	if err := m.q.GetCandidates.Select(&candidates, batchSize, 0); err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	var cfg Config
	if err := m.q.GetConfig.Get(&cfg); err != nil {
		return 0, err
	}
	system, err := m.users.GetSystemUser()
	if err != nil {
		return 0, err
	}
	var addTags, removeTags []string
	if cfg.AddTags {
		if addTags, err = m.tagNames(cfg.AddTagIDs); err != nil {
			return 0, err
		}
	}
	if cfg.RemoveTags {
		if removeTags, err = m.tagNames(cfg.RemoveTagIDs); err != nil {
			return 0, err
		}
	}
	note := ""
	if cfg.AddNote && cfg.Note != "" {
		note = noteHTML(cfg.Note)
	}

	resolved := 0
	for _, c := range candidates {
		// The customer may have written since the batch was read: check again right before resolving.
		var still []candidate
		if err := m.q.GetCandidates.Select(&still, 1, c.ID); err != nil {
			m.lo.Error("error rechecking conversation for auto resolve", "conversation_uuid", c.UUID, "error", err)
			continue
		}
		if len(still) == 0 {
			continue
		}
		c = still[0]
		// Resolved first: once resolved it is no longer a candidate, so a failure below is never repeated.
		if err := m.convs.AutoResolveConversation(c.UUID, system, cfg.SendCSAT); err != nil {
			m.lo.Error("error auto resolving conversation", "conversation_uuid", c.UUID, "error", err)
			continue
		}
		resolved++
		m.lo.Info("inactive conversation resolved", "conversation_uuid", c.UUID, "after_minutes", cfg.AfterMinutes, "mode", cfg.Mode)
		if note != "" {
			if _, err := m.convs.SendPrivateNote(nil, system.ID, c.UUID, note, nil); err != nil {
				m.lo.Error("error adding auto resolve note", "conversation_uuid", c.UUID, "error", err)
			}
		}
		if len(addTags) > 0 {
			if err := m.convs.SetConversationTags(c.UUID, amodels.ActionAddTags, addTags, system); err != nil {
				m.lo.Error("error adding auto resolve tags", "conversation_uuid", c.UUID, "error", err)
			}
		}
		if len(removeTags) > 0 {
			if err := m.convs.SetConversationTags(c.UUID, amodels.ActionRemoveTags, removeTags, system); err != nil {
				m.lo.Error("error removing auto resolve tags", "conversation_uuid", c.UUID, "error", err)
			}
		}
		if cfg.Unassign && c.AssignedUserID.Valid {
			if err := m.convs.RemoveConversationAssignee(c.UUID, cmodels.AssigneeTypeUser, system); err != nil {
				m.lo.Error("error unassigning auto resolved conversation", "conversation_uuid", c.UUID, "error", err)
			}
		}
	}
	return resolved, nil
}

func (m *Manager) tagNames(ids pq.Int64Array) ([]string, error) {
	var names []string
	if len(ids) == 0 {
		return names, nil
	}
	if err := m.q.TagNames.Select(&names, ids); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return names, nil
		}
		return nil, err
	}
	return names, nil
}

// noteHTML turns the plain text the admin wrote into the HTML of a private note, one paragraph per line.
func noteHTML(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		b.WriteString("<p>")
		b.WriteString(html.EscapeString(strings.TrimSpace(line)))
		b.WriteString("</p>")
	}
	return b.String()
}
