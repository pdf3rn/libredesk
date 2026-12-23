package user

import (
	"fmt"
	"strings"
	"sync"

	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/abhinavxd/libredesk/internal/user/models"
	wmodels "github.com/abhinavxd/libredesk/internal/webhook/models"
	"github.com/volatiletech/null/v9"
)

// CreateVisitor creates a new visitor user.
func (u *Manager) CreateVisitor(user *models.User) error {
	// Normalize email address.
	user.Email = null.NewString(strings.ToLower(user.Email.String), user.Email.Valid)

	if user.FirstName == "" && user.LastName == "" {
		user.FirstName = DefaultVisitorName(user.Email)
	}

	if err := u.q.InsertVisitor.Get(user, user.Email, user.FirstName, user.LastName, user.CustomAttributes, user.PhoneNumber, user.PhoneNumberCountryCode); err != nil {
		u.lo.Error("error inserting contact", "error", err)
		return fmt.Errorf("insert contact: %w", err)
	}
	u.SendContactWebhook(wmodels.EventContactCreated, user.ID)
	return nil
}

// GetVisitor retrieves a visitor user by ID
func (u *Manager) GetVisitor(id int) (models.User, error) {
	return u.Get(id, "", []string{models.UserTypeVisitor})
}

// DefaultVisitorName uses the email prefix when a visitor starts a chat without a name.
func DefaultVisitorName(email null.String) string {
	if !email.Valid || email.String == "" {
		return "Visitor"
	}
	local, _, _ := strings.Cut(email.String, "@")
	return stringutil.CapitalizeFirst(local)
}

// defaultVisitorNames holds the word for visitor in every language: a visitor who gave no name
// is called that, in the app language at the time.
var defaultVisitorNames = struct {
	sync.RWMutex
	names map[string]bool
}{names: map[string]bool{"Visitor": true}}

// SetDefaultVisitorNames adds the names a visitor without a name can have, one per language.
func SetDefaultVisitorNames(names ...string) {
	defaultVisitorNames.Lock()
	defer defaultVisitorNames.Unlock()
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			defaultVisitorNames.names[n] = true
		}
	}
}

// IsDefaultVisitorName reports whether name is the word for visitor in some language.
func IsDefaultVisitorName(name string) bool {
	defaultVisitorNames.RLock()
	defer defaultVisitorNames.RUnlock()
	return defaultVisitorNames.names[strings.TrimSpace(name)]
}
