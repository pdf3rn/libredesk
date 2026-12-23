package user

import (
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/user/models"
)

// UpsertChannelContact returns the contact a channel identifier belongs to. Without one it creates
// the contact, or, when the contact has an email or external ID, uses the one that already has it,
// and links the identifier.
func (u *Manager) UpsertChannelContact(channel, identifier string, contact *models.User) (int, error) {
	id, err := u.GetContactIDByChannelIdentity(channel, identifier)
	if err == nil {
		return id, nil
	}
	if envErr, ok := err.(envelope.Error); !ok || envErr.ErrorType != envelope.NotFoundError {
		return 0, err
	}
	if contact.Email.String == "" && contact.ExternalUserID.String == "" {
		return u.UpsertContactByChannelIdentity(channel, identifier, contact.FirstName, contact.LastName, time.Time{} /** validFrom **/)
	}
	if err := u.ResolveContact(contact, models.ContactSync); err != nil {
		return 0, err
	}
	linkedID, err := u.LinkChannelIdentity(contact.ID, channel, identifier)
	if err != nil {
		return 0, err
	}
	if linkedID == 0 {
		// Another request linked the identifier to its contact first.
		return u.GetContactIDByChannelIdentity(channel, identifier)
	}
	return linkedID, nil
}
