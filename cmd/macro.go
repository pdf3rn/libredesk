package main

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	amodels "github.com/abhinavxd/libredesk/internal/auth/models"
	autoModels "github.com/abhinavxd/libredesk/internal/automation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/macro"
	"github.com/abhinavxd/libredesk/internal/macro/models"
	mmodels "github.com/abhinavxd/libredesk/internal/media/models"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

// permMacrosManage lets an agent manage every macro. Without it an agent manages only their own
// personal macros (quick replies).
const permMacrosManage = "macros:manage"

// macroRequest is the body of a macro create or update.
type macroRequest struct {
	Name           string          `json:"name"`
	MessageContent string          `json:"message_content"`
	UserID         *int            `json:"user_id,string"`
	TeamID         *int            `json:"team_id,string"`
	Visibility     string          `json:"visibility"`
	VisibleWhen    []string        `json:"visible_when"`
	Actions        json.RawMessage `json:"actions"`
	Shortcut       string          `json:"shortcut"`
	Category       string          `json:"category"`
	InboxIDs       []int           `json:"inbox_ids"`
	AttachmentIDs  []int           `json:"attachment_ids"`
}

func (req macroRequest) fields() macro.Fields {
	if len(req.Actions) == 0 || string(req.Actions) == "null" {
		req.Actions = json.RawMessage(`[]`)
	}
	return macro.Fields{
		Name:           strings.TrimSpace(req.Name),
		MessageContent: req.MessageContent,
		UserID:         req.UserID,
		TeamID:         req.TeamID,
		Visibility:     req.Visibility,
		VisibleWhen:    req.VisibleWhen,
		Actions:        req.Actions,
		Shortcut:       req.Shortcut,
		Category:       req.Category,
		InboxIDs:       req.InboxIDs,
	}
}

// macroAgent returns the requesting agent and whether they manage every macro.
func macroAgent(r *fastglue.Request) (umodels.User, bool, error) {
	var (
		app   = r.Context.(*App)
		auser = r.RequestCtx.UserValue("user").(amodels.User)
	)
	user, err := app.user.GetAgentCachedOrLoad(auser.ID)
	if err != nil {
		return user, false, err
	}
	return user, slices.Contains(user.Permissions, permMacrosManage), nil
}

// macroNotFound is the answer for a macro the agent does not see: the same as a missing one.
func macroNotFound(app *App) error {
	return envelope.NewError(envelope.NotFoundError, app.i18n.T("validation.notFoundMacro"), nil)
}

// getVisibleMacro returns a macro the agent sees.
func getVisibleMacro(app *App, id int, user umodels.User, manager bool) (models.Macro, error) {
	m, err := app.macro.Get(id)
	if err != nil {
		return m, err
	}
	if !manager && !m.VisibleTo(user.ID, user.Teams.IDs()) {
		return m, macroNotFound(app)
	}
	return m, nil
}

// macroAttachments returns the files of a macro.
func macroAttachments(app *App, id int) ([]models.Attachment, error) {
	media, err := app.media.GetByModel(id, models.MediaModel)
	if err != nil {
		return nil, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	out := make([]models.Attachment, 0, len(media))
	for _, med := range media {
		out = append(out, models.Attachment{
			ID:          med.ID,
			UUID:        med.UUID,
			Filename:    med.Filename,
			ContentType: med.ContentType,
			Size:        med.Size,
			URL:         app.media.GetURL(med.UUID, med.ContentType, med.Filename),
		})
	}
	return out, nil
}

// decorateCompact resolves the display values of the actions of compact macros.
func decorateCompact(app *App, macros []models.MacroCompact) error {
	var err error
	for i, m := range macros {
		if macros[i].Actions, err = decorateMacroActions(app, m.Actions); err != nil {
			app.lo.Error("error decorating macro actions", "macro_id", m.ID, "error", err)
			return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
		}
	}
	return nil
}

// handleGetMacros returns the macros the agent sees: all of them for macro managers.
func handleGetMacros(r *fastglue.Request) error {
	var app = r.Context.(*App)
	user, manager, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	all, err := app.macro.GetAll()
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	macros := make([]models.Macro, 0, len(all))
	for _, m := range all {
		if !manager && !m.VisibleTo(user.ID, user.Teams.IDs()) {
			continue
		}
		if m.Actions, err = decorateMacroActions(app, m.Actions); err != nil {
			app.lo.Error("error decorating macro actions", "macro_id", m.ID, "error", err)
			return r.SendErrorEnvelope(fasthttp.StatusInternalServerError, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.GeneralError)
		}
		macros = append(macros, m)
	}
	return r.SendEnvelope(macros)
}

// handleGetMacrosCompact returns macros without message content, all of them without page params.
func handleGetMacrosCompact(r *fastglue.Request) error {
	var (
		app   = r.Context.(*App)
		query = string(r.RequestCtx.QueryArgs().Peek("q"))
	)
	page, pageSize := getOptionalPagination(r)
	macros, err := app.macro.GetAllCompact(query, page, pageSize, 0)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if err := decorateCompact(app, macros); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(macros)
}

// handleGetMyMacros returns the agent's personal macros (quick replies) without message content.
func handleGetMyMacros(r *fastglue.Request) error {
	var (
		app   = r.Context.(*App)
		auser = r.RequestCtx.UserValue("user").(amodels.User)
		query = string(r.RequestCtx.QueryArgs().Peek("q"))
	)
	page, pageSize := getOptionalPagination(r)
	macros, err := app.macro.GetAllCompact(query, page, pageSize, auser.ID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if err := decorateCompact(app, macros); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(macros)
}

// handleSearchMacros returns the top macros without message content visible to the requesting
// agent, only those for the inbox when inbox_id is given.
func handleSearchMacros(r *fastglue.Request) error {
	var (
		app        = r.Context.(*App)
		query      = string(r.RequestCtx.QueryArgs().Peek("q"))
		view       = string(r.RequestCtx.QueryArgs().Peek("view"))
		inboxID, _ = strconv.Atoi(string(r.RequestCtx.QueryArgs().Peek("inbox_id")))
	)
	switch view {
	case "", models.VisibleWhenReplying, models.VisibleWhenStartingConversation, models.VisibleWhenAddingPrivateNote:
	default:
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	user, _, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	macros, err := app.macro.SearchCompact(query, view, user.ID, user.Teams.IDs(), max(inboxID, 0))
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if err := decorateCompact(app, macros); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(macros)
}

// handleGetMacro returns a macro the agent sees, with its files.
func handleGetMacro(r *fastglue.Request) error {
	var (
		app     = r.Context.(*App)
		id, err = strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	)
	if err != nil || id == 0 {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	user, manager, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	m, err := getVisibleMacro(app, id, user, manager)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if m.Actions, err = decorateMacroActions(app, m.Actions); err != nil {
		app.lo.Error("error decorating macro actions", "macro_id", id, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusInternalServerError, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.GeneralError)
	}
	if m.Attachments, err = macroAttachments(app, id); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(m)
}

// handleCreateMacro creates a macro. An agent who does not manage macros creates a personal one.
func handleCreateMacro(r *fastglue.Request) error {
	var (
		app = r.Context.(*App)
		req macroRequest
	)
	if err := r.Decode(&req, "json"); err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("errors.parsingRequest"), err.Error(), envelope.InputError)
	}
	user, manager, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	f := req.fields()
	if !manager {
		makePersonal(&f, user.ID)
	}
	if err := validateMacro(app, f); err != nil {
		return sendErrorEnvelope(r, err)
	}
	created, err := app.macro.Create(f)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return saveMacroAttachments(r, created, req.AttachmentIDs, user.ID)
}

// handleUpdateMacro updates a macro. An agent who does not manage macros updates only their own.
func handleUpdateMacro(r *fastglue.Request) error {
	var (
		app = r.Context.(*App)
		req macroRequest
	)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil || id == 0 {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	if err := r.Decode(&req, "json"); err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("errors.parsingRequest"), err.Error(), envelope.InputError)
	}
	user, manager, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	f := req.fields()
	if !manager {
		existing, err := app.macro.Get(id)
		if err != nil {
			return sendErrorEnvelope(r, err)
		}
		if !existing.OwnedBy(user.ID) {
			return sendErrorEnvelope(r, macroNotFound(app))
		}
		makePersonal(&f, user.ID)
	}
	if err := validateMacro(app, f); err != nil {
		return sendErrorEnvelope(r, err)
	}
	updated, err := app.macro.Update(id, f)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return saveMacroAttachments(r, updated, req.AttachmentIDs, user.ID)
}

// makePersonal turns the fields into those of a personal macro of the agent.
func makePersonal(f *macro.Fields, userID int) {
	f.Visibility = models.VisibilityUser
	f.UserID = &userID
	f.TeamID = nil
}

// saveMacroAttachments links the macro's files and sends the macro with them.
func saveMacroAttachments(r *fastglue.Request, m models.Macro, mediaIDs []int, userID int) error {
	app := r.Context.(*App)
	if err := app.macro.LinkAttachments(m.ID, mediaIDs, userID); err != nil {
		return sendErrorEnvelope(r, err)
	}
	var err error
	if m.Attachments, err = macroAttachments(app, m.ID); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(m)
}

// handleDeleteMacro deletes a macro. An agent who does not manage macros deletes only their own.
func handleDeleteMacro(r *fastglue.Request) error {
	var app = r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil || id == 0 {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	user, manager, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if !manager {
		existing, err := app.macro.Get(id)
		if err != nil {
			return sendErrorEnvelope(r, err)
		}
		if !existing.OwnedBy(user.ID) {
			return sendErrorEnvelope(r, macroNotFound(app))
		}
	}
	if err := app.macro.Delete(id); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(true)
}

// renderMacroRequest is the body of a macro render.
type renderMacroRequest struct {
	// ConversationUUID is the conversation the macro is used in; empty for a new conversation.
	ConversationUUID string `json:"conversation_uuid"`
}

// renderedMacro is a macro ready to go into the reply box.
type renderedMacro struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Shortcut string `json:"shortcut"`
	macro.Rendered
	Actions json.RawMessage `json:"actions"`
	// Attachments are copies of the macro's files uploaded as the agent's, to send with the reply.
	Attachments []mmodels.Media `json:"attachments"`
}

// handleRenderMacro fills a macro's variables for a conversation, copies its files for the
// reply and counts the use.
func handleRenderMacro(r *fastglue.Request) error {
	var (
		app = r.Context.(*App)
		req renderMacroRequest
	)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil || id == 0 {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	if len(r.RequestCtx.PostBody()) > 0 {
		if err := r.Decode(&req, "json"); err != nil {
			return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("errors.parsingRequest"), err.Error(), envelope.InputError)
		}
	}
	user, _, err := macroAgent(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	// Using a macro needs it to be visible to the agent, whatever their permissions.
	m, err := getVisibleMacro(app, id, user, false)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}

	data, conversationID, err := macroVarData(app, user, req.ConversationUUID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}

	out := renderedMacro{ID: m.ID, Name: m.Name, Shortcut: m.Shortcut, Rendered: macro.Render(m.MessageContent, data), Attachments: []mmodels.Media{}}
	if out.Actions, err = decorateMacroActions(app, m.Actions); err != nil {
		app.lo.Error("error decorating macro actions", "macro_id", id, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusInternalServerError, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.GeneralError)
	}
	files, err := app.media.GetByModel(m.ID, models.MediaModel)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	for _, f := range files {
		cp, err := app.media.CopyForMessage(f, user.ID)
		if err != nil {
			return sendErrorEnvelope(r, err)
		}
		out.Attachments = append(out.Attachments, cp)
	}
	app.macro.RecordUse(m.ID, user.ID, conversationID)
	return r.SendEnvelope(out)
}

// macroVarData is what the variables of a macro read when the agent uses it in the conversation,
// with the conversation's ID; without a conversation UUID the contact variables are empty.
func macroVarData(app *App, user umodels.User, conversationUUID string) (macro.VarData, int, error) {
	data := macro.VarData{
		Agent: macro.Agent{FirstName: user.FirstName, LastName: user.LastName, Email: user.Email.String},
		Now:   macroNow(app),
		Lang:  ko.String("app.lang"),
	}
	if conversationUUID == "" {
		return data, 0, nil
	}
	conv, err := app.conversation.GetConversation(0, conversationUUID, "")
	if err != nil {
		return data, 0, err
	}
	if allowed, err := app.authz.EnforceConversationAccess(user, conv); err != nil || !allowed {
		return data, 0, envelope.NewError(envelope.PermissionError, app.i18n.T("status.deniedPermission"), nil)
	}
	data.Contact = &macro.Contact{
		FirstName:  conv.Contact.FirstName,
		LastName:   conv.Contact.LastName,
		Email:      conv.Contact.Email.String,
		Phone:      conv.Contact.PhoneNumber.String,
		Country:    conv.Contact.Country.String,
		Attributes: conv.Contact.CustomAttributes,
	}
	data.ReferenceNumber = conv.ReferenceNumber
	data.Subject = conv.Subject.String
	data.InboxName = conv.InboxName
	return data, conv.ID, nil
}

// macroNow is the time of the date and time variables, in the app's timezone.
func macroNow(app *App) time.Time {
	now := time.Now()
	if tz := app.setting.GetAppTimezone(); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return now.In(loc)
		}
	}
	return now
}

// handleApplyMacro applies macro actions to a conversation.
func handleApplyMacro(r *fastglue.Request) error {
	var (
		app              = r.Context.(*App)
		auser            = r.RequestCtx.UserValue("user").(amodels.User)
		conversationUUID = r.RequestCtx.UserValue("uuid").(string)
		id, _            = strconv.Atoi(r.RequestCtx.UserValue("id").(string))
		incomingActions  = []autoModels.RuleAction{}
	)
	user, err := app.user.GetAgentCachedOrLoad(auser.ID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}

	// Enforce conversation access.
	conversation, err := app.conversation.GetConversation(0, conversationUUID, "")
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if allowed, err := app.authz.EnforceConversationAccess(user, conversation); err != nil || !allowed {
		return sendErrorEnvelope(r, envelope.NewError(envelope.PermissionError, app.i18n.T("status.deniedPermission"), nil))
	}

	// The macro must be one the agent sees.
	if _, err := getVisibleMacro(app, id, user, false); err != nil {
		return sendErrorEnvelope(r, err)
	}

	// Decode incoming actions.
	if err := r.Decode(&incomingActions, "json"); err != nil {
		app.lo.Debug("macro request rejected: invalid actions JSON", "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), err.Error(), envelope.InputError)
	}

	// Make sure no duplicate action types are present.
	actionTypes := make(map[string]bool, len(incomingActions))
	for _, act := range incomingActions {
		if actionTypes[act.Type] {
			app.lo.Warn("duplicate action types found in macro apply apply request", "action", act.Type, "user_id", user.ID)
			return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("macro.duplicateActionsNotAllowed"), nil, envelope.InputError)
		}
		actionTypes[act.Type] = true
	}

	// Validate action permissions.
	for _, act := range incomingActions {
		if !isMacroActionAllowed(act.Type) {
			app.lo.Warn("action not allowed in macro", "action", act.Type, "user_id", user.ID)
			return r.SendErrorEnvelope(fasthttp.StatusForbidden, app.i18n.Ts("macro.actionNotAllowed", "name", act.Type), nil, envelope.PermissionError)
		}
		if !hasActionPermission(act.Type, user.Permissions) {
			app.lo.Warn("no permission to execute macro action", "action", act.Type, "user_id", user.ID)
			return r.SendErrorEnvelope(fasthttp.StatusForbidden, app.i18n.T("macro.permissionDenied"), nil, envelope.PermissionError)
		}
	}

	// Apply actions.
	successCount := 0
	for _, act := range incomingActions {
		if err := app.conversation.ApplyAction(act, conversation, user); err == nil {
			successCount++
		}
	}

	if len(incomingActions) > 0 && successCount == 0 {
		return r.SendErrorEnvelope(fasthttp.StatusInternalServerError, app.i18n.T("macro.couldNotApply"), nil, envelope.GeneralError)
	}

	// The use was counted when the macro was rendered into the reply box.

	if successCount < len(incomingActions) {
		return r.SendJSON(fasthttp.StatusMultiStatus, map[string]interface{}{
			"message": app.i18n.T("macro.partiallyApplied"),
		})
	}

	return r.SendJSON(fasthttp.StatusOK, map[string]interface{}{
		"message": app.i18n.T("macro.applied"),
	})
}

// hasActionPermission checks user permission for given action
func hasActionPermission(action string, userPerms []string) bool {
	requiredPerm, exists := autoModels.ActionPermissions[action]
	if !exists {
		return false
	}
	return slices.Contains(userPerms, requiredPerm)
}

// decorateMacroActions resolves display values for action IDs and re-marshals the actions.
func decorateMacroActions(app *App, raw json.RawMessage) (json.RawMessage, error) {
	var actions []autoModels.RuleAction
	if err := json.Unmarshal(raw, &actions); err != nil {
		return nil, err
	}
	if err := setDisplayValues(app, actions); err != nil {
		app.lo.Warn("error setting display values", "error", err)
	}
	return json.Marshal(actions)
}

// setDisplayValues sets display values for actions.
func setDisplayValues(app *App, actions []autoModels.RuleAction) error {
	getters := map[string]func(int) (string, error){
		autoModels.ActionAssignTeam: func(id int) (string, error) {
			t, err := app.team.Get(id)
			if err != nil {
				app.lo.Warn("team not found for macro action", "team_id", id)
				return "", err
			}
			return t.Name, nil
		},
		autoModels.ActionAssignUser: func(id int) (string, error) {
			u, err := app.user.GetAgentCachedOrLoad(id)
			if err != nil {
				app.lo.Warn("user not found for macro action", "user_id", id)
				return "", err
			}
			return u.FullName(), nil
		},
		autoModels.ActionSetPriority: func(id int) (string, error) {
			p, err := app.priority.Get(id)
			if err != nil {
				app.lo.Warn("priority not found for macro action", "priority_id", id)
				return "", err
			}
			return p.Name, nil
		},
		autoModels.ActionSetStatus: func(id int) (string, error) {
			s, err := app.status.Get(id)
			if err != nil {
				app.lo.Warn("status not found for macro action", "status_id", id)
				return "", err
			}
			return s.Name, nil
		},
	}
	for i := range actions {
		actions[i].DisplayValue = []string{}
		if getter, ok := getters[actions[i].Type]; ok {
			id, _ := strconv.Atoi(actions[i].Value[0])
			if name, err := getter(id); err == nil {
				actions[i].DisplayValue = append(actions[i].DisplayValue, name)
			}
		}
	}
	return nil
}

// validateMacro validates an incoming macro.
func validateMacro(app *App, f macro.Fields) error {
	if f.Name == "" {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.empty", "name", "`name`"), nil)
	}
	if len(f.VisibleWhen) == 0 {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.empty", "name", "`visible_when`"), nil)
	}
	switch f.Visibility {
	case models.VisibilityAll:
	case models.VisibilityTeam:
		if f.TeamID == nil || *f.TeamID == 0 {
			return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.empty", "name", "`team_id`"), nil)
		}
	case models.VisibilityUser:
		if f.UserID == nil || *f.UserID == 0 {
			return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.empty", "name", "`user_id`"), nil)
		}
	default:
		return envelope.NewError(envelope.InputError, app.i18n.T("macro.invalidVisibility"), nil)
	}
	if sc := macro.NormalizeShortcut(f.Shortcut); sc != "" && !macro.ValidShortcut(sc) {
		return envelope.NewError(envelope.InputError, app.i18n.T("macro.invalidShortcut"), nil)
	}
	if utf8.RuneCountInString(strings.TrimSpace(f.Category)) > macro.MaxCategoryLen {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("macro.categoryTooLong", "max", strconv.Itoa(macro.MaxCategoryLen)), nil)
	}
	if len(f.Actions) == 0 {
		return nil
	}
	var act []autoModels.RuleAction
	if err := json.Unmarshal(f.Actions, &act); err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	for _, a := range act {
		if len(a.Value) == 0 {
			return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.empty", "name", a.Type), nil)
		}
	}
	return nil
}

// isMacroActionAllowed returns true if the action is allowed in a macro.
func isMacroActionAllowed(action string) bool {
	switch action {
	case autoModels.ActionSendPrivateNote, autoModels.ActionReply:
		return false
	case autoModels.ActionAssignTeam, autoModels.ActionAssignUser, autoModels.ActionSetStatus, autoModels.ActionSetPriority, autoModels.ActionAddTags, autoModels.ActionSetTags, autoModels.ActionRemoveTags:
		return true
	default:
		return false
	}
}
