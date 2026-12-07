// Package aifallback hands a conversation nobody answers in time to an AI assistant, following a
// setting per inbox.
package aifallback

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"slices"
	"strconv"
	"time"

	bhmodels "github.com/abhinavxd/libredesk/internal/business_hours/models"
	"github.com/abhinavxd/libredesk/internal/dbutil"
	"github.com/abhinavxd/libredesk/internal/envelope"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/jmoiron/sqlx"
	"github.com/knadh/go-i18n"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/logf"
)

//go:embed queries.sql
var efs embed.FS

const (
	// WhenAlways hands over whenever the wait runs out.
	WhenAlways = "always"
	// WhenOutsideBusinessHours hands over only while the business is closed.
	WhenOutsideBusinessHours = "outside_business_hours"
	// WhenNoAgentsOnline hands over only while no agent who could answer is online.
	WhenNoAgentsOnline = "no_agents_online"

	// ScopeUnassigned covers conversations without an agent.
	ScopeUnassigned = "unassigned"
	// ScopeUnanswered also covers conversations whose agent has not answered.
	ScopeUnanswered = "unanswered"

	MinMinutes     = 1
	MaxMinutes     = 1440
	defaultMinutes = 10
	batchSize      = 100
)

var (
	activeWhenValues = []string{WhenAlways, WhenOutsideBusinessHours, WhenNoAgentsOnline}
	scopeValues      = []string{ScopeUnassigned, ScopeUnanswered}
)

// Config is an inbox's setting.
type Config struct {
	InboxID      int    `db:"inbox_id" json:"inbox_id"`
	Enabled      bool   `db:"enabled" json:"enabled"`
	AssistantID  int    `db:"assistant_id" json:"assistant_id"`
	AfterMinutes int    `db:"after_minutes" json:"after_minutes"`
	ActiveWhen   string `db:"active_when" json:"active_when"`
	Scope        string `db:"scope" json:"scope"`
}

type candidate struct {
	ConversationID      int      `db:"id"`
	UUID                string   `db:"uuid"`
	AssignedUserID      null.Int `db:"assigned_user_id"`
	AssignedTeamID      null.Int `db:"assigned_team_id"`
	ActiveWhen          string   `db:"active_when"`
	AssistantUserID     int      `db:"assistant_user_id"`
	AfterMinutes        int      `db:"after_minutes"`
	TeamBusinessHoursID null.Int `db:"team_business_hours_id"`
	TeamTimezone        string   `db:"team_timezone"`
}

// Assigner assigns a conversation to a user; assigning it to an AI assistant makes it answer.
type Assigner interface {
	UpdateConversationUserAssignee(uuid string, assigneeID int, actor umodels.User) error
}

// SystemUserStore returns the user that acts for Libredesk itself.
type SystemUserStore interface {
	GetSystemUser() (umodels.User, error)
}

type queries struct {
	GetConfig               *sqlx.Stmt `query:"get-config"`
	UpsertConfig            *sqlx.Stmt `query:"upsert-config"`
	AssistantEnabled        *sqlx.Stmt `query:"assistant-enabled"`
	GetCandidates           *sqlx.Stmt `query:"get-candidates"`
	ClaimConversation       *sqlx.Stmt `query:"claim-conversation"`
	ReleaseConversation     *sqlx.Stmt `query:"release-conversation"`
	CountOnlineAgents       *sqlx.Stmt `query:"count-online-agents"`
	GetBusinessHours        *sqlx.Stmt `query:"get-business-hours"`
	GetDefaultBusinessHours *sqlx.Stmt `query:"get-default-business-hours"`
}

// Manager stores the settings and runs the handover.
type Manager struct {
	q      queries
	assign Assigner
	users  SystemUserStore
	lo     *logf.Logger
	i18n   *i18n.I18n
	now    func() time.Time
}

// Opts holds the dependencies of a Manager.
type Opts struct {
	DB       *sqlx.DB
	Assigner Assigner
	Users    SystemUserStore
	Lo       *logf.Logger
	I18n     *i18n.I18n
}

// New returns a Manager.
func New(opts Opts) (*Manager, error) {
	var q queries
	if err := dbutil.ScanSQLFile("queries.sql", &q, opts.DB, efs); err != nil {
		return nil, err
	}
	return &Manager{q: q, assign: opts.Assigner, users: opts.Users, lo: opts.Lo, i18n: opts.I18n, now: time.Now}, nil
}

// Get returns an inbox's setting, or the default one if it was never saved.
func (m *Manager) Get(inboxID int) (Config, error) {
	var c Config
	if err := m.q.GetConfig.Get(&c, inboxID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Config{InboxID: inboxID, AfterMinutes: defaultMinutes, ActiveWhen: WhenAlways, Scope: ScopeUnassigned}, nil
		}
		m.lo.Error("error fetching ai fallback setting", "inbox_id", inboxID, "error", err)
		return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return c, nil
}

// Save validates and stores an inbox's setting.
func (m *Manager) Save(inboxID int, c Config) (Config, error) {
	if c.AfterMinutes < MinMinutes || c.AfterMinutes > MaxMinutes {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.Ts("admin.inbox.aiFallback.invalidMinutes", "min", strconv.Itoa(MinMinutes), "max", strconv.Itoa(MaxMinutes)), nil)
	}
	if !slices.Contains(activeWhenValues, c.ActiveWhen) || !slices.Contains(scopeValues, c.Scope) {
		return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.inbox.aiFallback.invalidOption"), nil)
	}
	if c.Enabled || c.AssistantID != 0 {
		var enabled bool
		err := m.q.AssistantEnabled.Get(&enabled, c.AssistantID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			m.lo.Error("error checking ai assistant", "assistant_id", c.AssistantID, "error", err)
			return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
		}
		if c.Enabled && !enabled {
			return Config{}, envelope.NewError(envelope.InputError, m.i18n.T("admin.inbox.aiFallback.assistantRequired"), nil)
		}
		if errors.Is(err, sql.ErrNoRows) {
			c.AssistantID = 0
		}
	}
	var saved Config
	if err := m.q.UpsertConfig.Get(&saved, inboxID, c.Enabled, c.AssistantID, c.AfterMinutes, c.ActiveWhen, c.Scope); err != nil {
		m.lo.Error("error saving ai fallback setting", "inbox_id", inboxID, "error", err)
		return Config{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return saved, nil
}

// Run checks for conversations to hand over every interval until ctx ends.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := m.HandOver(); err != nil {
				m.lo.Error("error handing conversations to ai assistants", "error", err)
			}
		}
	}
}

// HandOver assigns every conversation whose wait ran out to its inbox's assistant, when the
// inbox's condition holds, and returns how many it handed over.
func (m *Manager) HandOver() (int, error) {
	var candidates []candidate
	if err := m.q.GetCandidates.Select(&candidates, batchSize); err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	system, err := m.users.GetSystemUser()
	if err != nil {
		return 0, err
	}
	handed := 0
	for _, c := range candidates {
		active, err := m.conditionHolds(c)
		if err != nil {
			m.lo.Error("error checking ai fallback condition", "conversation_uuid", c.UUID, "active_when", c.ActiveWhen, "error", err)
			continue
		}
		if !active {
			continue
		}
		var id int
		if err := m.q.ClaimConversation.Get(&id, c.ConversationID, c.AssignedUserID); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				m.lo.Error("error claiming conversation for ai fallback", "conversation_uuid", c.UUID, "error", err)
			}
			continue
		}
		if err := m.assign.UpdateConversationUserAssignee(c.UUID, c.AssistantUserID, system); err != nil {
			m.lo.Error("error assigning conversation to ai assistant", "conversation_uuid", c.UUID, "assistant_user_id", c.AssistantUserID, "error", err)
			if _, err := m.q.ReleaseConversation.Exec(c.ConversationID); err != nil {
				m.lo.Error("error releasing conversation after a failed ai fallback", "conversation_uuid", c.UUID, "error", err)
			}
			continue
		}
		m.lo.Info("nobody answered in time, conversation handed to ai assistant", "conversation_uuid", c.UUID,
			"assistant_user_id", c.AssistantUserID, "after_minutes", c.AfterMinutes, "active_when", c.ActiveWhen)
		handed++
	}
	return handed, nil
}

// conditionHolds reports whether the inbox's "when" condition lets the assistant step in now.
func (m *Manager) conditionHolds(c candidate) (bool, error) {
	switch c.ActiveWhen {
	case WhenOutsideBusinessHours:
		open, err := m.businessOpen(c)
		return !open, err
	case WhenNoAgentsOnline:
		var online int
		if err := m.q.CountOnlineAgents.Get(&online, c.AssignedTeamID); err != nil {
			return false, err
		}
		return online == 0, nil
	}
	return true, nil
}

// businessOpen reports whether the business hours that apply to the conversation are open now:
// its team's, or else the general ones. Without business hours the business counts as open.
func (m *Manager) businessOpen(c candidate) (bool, error) {
	var defaults struct {
		BusinessHoursID string `db:"business_hours_id"`
		Timezone        string `db:"timezone"`
	}
	if err := m.q.GetDefaultBusinessHours.Get(&defaults); err != nil {
		return false, err
	}
	id, timezone := c.TeamBusinessHoursID.Int, c.TeamTimezone
	if !c.TeamBusinessHoursID.Valid {
		parsed, err := strconv.Atoi(defaults.BusinessHoursID)
		if err != nil {
			return true, nil
		}
		id, timezone = parsed, defaults.Timezone
	}
	if timezone == "" {
		timezone = defaults.Timezone
	}
	var bh bhmodels.BusinessHours
	if err := m.q.GetBusinessHours.Get(&bh, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	return bh.IsOpen(m.now(), timezone)
}
