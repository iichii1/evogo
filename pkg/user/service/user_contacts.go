package user_service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type AddContactRequest struct {
	Number string `json:"number" binding:"required"`
	Name   string `json:"name" binding:"required"`
}

type ContactSaveStatus string

const (
	ContactSaved        ContactSaveStatus = "saved"
	ContactAlreadySaved ContactSaveStatus = "already_saved"
	contactSaveTimeout                    = 20 * time.Second
)

var (
	ErrContactBookUnavailable = errors.New("contact book unavailable")
	ErrContactSaveUnconfirmed = errors.New("contact save unconfirmed")
	contactPhonePattern       = regexp.MustCompile(`^[1-9][0-9]{7,14}$`)
)

func (u *userService) AddContact(ctx context.Context, data AddContactRequest, instance *instance_model.Instance) (ContactSaveStatus, error) {
	name := strings.TrimSpace(data.Name)
	if !contactPhonePattern.MatchString(data.Number) || !validContactName(name) {
		return "", ErrInvalidUserRequest
	}
	phone := types.NewJID(data.Number, types.DefaultUserServer)
	ctx, cancel := context.WithTimeout(ctx, contactSaveTimeout)
	defer cancel()
	unlock := u.clientPointer.LockKey(instance.Id)
	defer unlock()

	client := u.clientPointer.Get(instance.Id)
	if ctx.Err() != nil || client == nil || !client.IsConnected() || !client.IsLoggedIn() {
		return "", ErrContactBookUnavailable
	}
	if phone == client.Store.GetJID().ToNonAD() {
		return "", ErrInvalidUserRequest
	}

	// Read the latest collection before checking whether the contact already exists.
	if err := client.FetchAppState(ctx, appstate.WAPatchCriticalUnblockLow, false, false); err != nil {
		return "", ErrContactBookUnavailable
	}
	lid, err := client.Store.LIDs.GetLIDForPN(ctx, phone)
	if err != nil {
		return "", ErrContactBookUnavailable
	}
	if !lid.IsEmpty() && lid == client.Store.GetLID().ToNonAD() {
		return "", ErrInvalidUserRequest
	}
	return addContact(ctx, client.Store.Contacts, client.SendAppState, phone, lid, name)
}

func validContactName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 120 &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) < 0
}

type contactBook interface {
	GetContact(context.Context, types.JID) (types.ContactInfo, error)
}

func addContact(ctx context.Context, book contactBook, send func(context.Context, appstate.PatchInfo) error,
	phone, lid types.JID, name string) (ContactSaveStatus, error) {
	for _, jid := range []types.JID{phone, lid} {
		if jid.IsEmpty() {
			continue
		}
		contact, err := book.GetContact(ctx, jid)
		if err != nil {
			return "", ErrContactBookUnavailable
		}
		if contact.FullName != "" || contact.FirstName != "" {
			return ContactAlreadySaved, nil
		}
	}

	action := &waSyncAction.ContactAction{
		FullName:                 proto.String(name),
		FirstName:                proto.String(strings.Fields(name)[0]),
		PnJID:                    proto.String(phone.String()),
		SaveOnPrimaryAddressbook: proto.Bool(false),
	}
	if !lid.IsEmpty() {
		action.LidJID = proto.String(lid.String())
	}
	patch := appstate.PatchInfo{
		Type: appstate.WAPatchCriticalUnblockLow,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexContact, phone.String()},
			Version: 2,
			Value:   &waSyncAction.SyncActionValue{ContactAction: action},
		}},
	}
	// SendAppState fetches the resulting collection. Verify the name from that read.
	if err := send(ctx, patch); err != nil {
		return "", ErrContactSaveUnconfirmed
	}
	contact, err := book.GetContact(ctx, phone)
	if err != nil || contact.FullName != name {
		return "", ErrContactSaveUnconfirmed
	}
	return ContactSaved, nil
}
