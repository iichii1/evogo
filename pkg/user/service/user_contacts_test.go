package user_service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

type testContactBook map[types.JID]types.ContactInfo

func (b testContactBook) GetContact(_ context.Context, jid types.JID) (types.ContactInfo, error) {
	return b[jid], nil
}

func TestAddContactRejectsInvalidInputBeforeLookingUpSession(t *testing.T) {
	service := &userService{}
	for _, request := range []AddContactRequest{
		{Number: "", Name: "Pessoa de teste"},
		{Number: "+5511000000001", Name: "Pessoa de teste"},
		{Number: "5511000000001@lid", Name: "Pessoa de teste"},
		{Number: "5511000000001", Name: "\n "},
		{Number: "5511000000001", Name: "Pessoa\r\nTeste"},
		{Number: "5511000000001", Name: "Teste\u202E"},
		{Number: "5511000000001", Name: strings.Repeat("á", 121)},
	} {
		if _, err := service.AddContact(context.Background(), request, nil); !errors.Is(err, ErrInvalidUserRequest) {
			t.Fatal("invalid contact reached the session lookup")
		}
	}
}

func TestAddContactSendsNativePatchAndChecksReadBack(t *testing.T) {
	phone := types.NewJID("5511000000001", types.DefaultUserServer)
	lid := types.NewJID("100000000000001", types.HiddenUserServer)
	book := testContactBook{phone: {Found: true, PushName: "Perfil de teste"}}
	calls := 0
	send := func(_ context.Context, patch appstate.PatchInfo) error {
		calls++
		if patch.Type != appstate.WAPatchCriticalUnblockLow || len(patch.Mutations) != 1 {
			t.Fatal("unexpected app state collection")
		}
		mutation := patch.Mutations[0]
		if mutation.Version != 2 || !reflect.DeepEqual(mutation.Index, []string{appstate.IndexContact, phone.String()}) {
			t.Fatal("unexpected contact mutation index or version")
		}
		action := mutation.Value.GetContactAction()
		if action == nil || action.GetFullName() != "Pessoa de teste" || action.GetFirstName() != "Pessoa" ||
			action.GetPnJID() != phone.String() || action.GetLidJID() != lid.String() ||
			action.SaveOnPrimaryAddressbook == nil || action.GetSaveOnPrimaryAddressbook() {
			t.Fatal("unexpected contact app state payload")
		}
		book[phone] = types.ContactInfo{Found: true, FullName: action.GetFullName()}
		return nil
	}
	status, err := addContact(context.Background(), book, send, phone, lid, "Pessoa de teste")
	if status != ContactSaved || err != nil {
		t.Fatalf("expected confirmation, got %s %v", status, err)
	}
	status, err = addContact(context.Background(), book, send, phone, lid, "Outro nome")
	if status != ContactAlreadySaved || err != nil || calls != 1 {
		t.Fatal("a repeated call replaced the saved contact")
	}
}

func TestAddContactPreservesKnownAliasAndDoesNotClaimAnUnconfirmedSave(t *testing.T) {
	phone := types.NewJID("5511000000001", types.DefaultUserServer)
	lid := types.NewJID("100000000000001", types.HiddenUserServer)
	book := testContactBook{lid: {Found: true, FirstName: "Já salvo"}}
	status, err := addContact(context.Background(), book, func(context.Context, appstate.PatchInfo) error {
		t.Fatal("a contact stored under the known LID must be preserved")
		return nil
	}, phone, lid, "Novo nome")
	if status != ContactAlreadySaved || err != nil {
		t.Fatal("expected an already-saved contact")
	}
	for _, sendError := range []error{nil, errors.New("synthetic upstream failure")} {
		status, err := addContact(context.Background(), testContactBook{}, func(_ context.Context, patch appstate.PatchInfo) error {
			if patch.Mutations[0].Value.GetContactAction().LidJID != nil {
				t.Fatal("a missing LID must not be invented")
			}
			return sendError
		}, phone, types.EmptyJID, "Pessoa de teste")
		if status != "" || !errors.Is(err, ErrContactSaveUnconfirmed) {
			t.Fatal("a missing read-back or send failure must stay unconfirmed")
		}
	}
}
