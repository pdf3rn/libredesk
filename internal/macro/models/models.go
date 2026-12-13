package models

import (
	"encoding/json"
	"time"

	"github.com/lib/pq"
)

// Values of the macro_visible_when DB enum.
const (
	VisibleWhenReplying             = "replying"
	VisibleWhenStartingConversation = "starting_conversation"
	VisibleWhenAddingPrivateNote    = "adding_private_note"
)

// Values of the macro_visibility DB enum.
const (
	VisibilityAll  = "all"
	VisibilityTeam = "team"
	VisibilityUser = "user"
)

// MediaModel is the media model_type of a macro's attachments.
const MediaModel = "macros"

type MacroCompact struct {
	ID                int             `db:"id" json:"id"`
	CreatedAt         time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt         time.Time       `db:"updated_at" json:"updated_at"`
	Name              string          `db:"name" json:"name"`
	Actions           json.RawMessage `db:"actions" json:"actions"`
	Visibility        string          `db:"visibility" json:"visibility"`
	VisibleWhen       pq.StringArray  `db:"visible_when" json:"visible_when"`
	HasMessageContent bool            `db:"has_message_content" json:"has_message_content"`
	UserID            *int            `db:"user_id" json:"user_id,string"`
	TeamID            *int            `db:"team_id" json:"team_id,string"`
	UsageCount        int             `db:"usage_count" json:"usage_count"`
	Shortcut          string          `db:"shortcut" json:"shortcut"`
	Category          string          `db:"category" json:"category"`
	InboxIDs          pq.Int64Array   `db:"inbox_ids" json:"inbox_ids"`
	// Preview is the start of the message as plain text.
	Preview string `db:"preview" json:"preview"`
	// Attachments summarizes the files: content_type, size and filename of each.
	Attachments json.RawMessage `db:"attachments" json:"attachments"`

	Total int `db:"total" json:"-"`
}

type Macro struct {
	ID             int             `db:"id" json:"id"`
	CreatedAt      time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt      time.Time       `db:"updated_at" json:"updated_at"`
	Name           string          `db:"name" json:"name"`
	Actions        json.RawMessage `db:"actions" json:"actions"`
	Visibility     string          `db:"visibility" json:"visibility"`
	VisibleWhen    pq.StringArray  `db:"visible_when" json:"visible_when"`
	MessageContent string          `db:"message_content" json:"message_content"`
	UserID         *int            `db:"user_id" json:"user_id,string"`
	TeamID         *int            `db:"team_id" json:"team_id,string"`
	UsageCount     int             `db:"usage_count" json:"usage_count"`
	Shortcut       string          `db:"shortcut" json:"shortcut"`
	Category       string          `db:"category" json:"category"`
	InboxIDs       pq.Int64Array   `db:"inbox_ids" json:"inbox_ids"`

	// Attachments are the macro's files, filled in by the handlers.
	Attachments []Attachment `db:"-" json:"attachments"`
	// AttachmentIDs, on create and update, are the media ids of the files to keep.
	AttachmentIDs []int `db:"-" json:"attachment_ids,omitempty"`
}

// Attachment is a file of a macro.
type Attachment struct {
	ID          int    `json:"id"`
	UUID        string `json:"uuid"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	URL         string `json:"url"`
}

// VisibleTo reports whether an agent in teamIDs sees the macro.
func (m Macro) VisibleTo(userID int, teamIDs []int) bool {
	switch m.Visibility {
	case VisibilityAll:
		return true
	case VisibilityUser:
		return m.UserID != nil && *m.UserID == userID
	case VisibilityTeam:
		if m.TeamID == nil {
			return false
		}
		for _, id := range teamIDs {
			if id == *m.TeamID {
				return true
			}
		}
	}
	return false
}

// OwnedBy reports whether the macro is the personal macro of userID.
func (m Macro) OwnedBy(userID int) bool {
	return m.Visibility == VisibilityUser && m.UserID != nil && *m.UserID == userID
}

// Usage is how often a macro was used in a period.
type Usage struct {
	MacroID  int        `db:"macro_id" json:"macro_id"`
	Name     string     `db:"name" json:"name"`
	Shortcut string     `db:"shortcut" json:"shortcut"`
	Uses     int        `db:"uses" json:"uses"`
	LastUsed *time.Time `db:"last_used_at" json:"last_used_at"`
	// Agents lists the agents who used it most: {user_id, name, uses}.
	Agents json.RawMessage `db:"agents" json:"agents"`
}
