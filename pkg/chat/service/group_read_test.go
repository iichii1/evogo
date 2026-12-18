package chat_service

import (
	"encoding/json"
	"go.mau.fi/whatsmeow/types"
	"testing"
)

func TestGroupReadContract(t *testing.T) {
	var data ChatRangeStruct
	if json.Unmarshal([]byte(`{"chat":"120363123456789@g.us","groupReceipts":[{"sender":"123456@lid","ids":"bad"}]}`), &data) == nil {
		t.Fatal("invalid group receipts silently ignored")
	}
}

func TestGroupSenders(t *testing.T) {
	group := types.NewJID("120363123456789", types.GroupServer)
	batches := []GroupReceipt{{"123456@lid", []string{"a", "b"}}, {"654321@s.whatsapp.net", []string{"c"}}}
	senders, err := groupSenders(group, batches)
	if err != nil || len(senders) != 2 || senders[0].String() != batches[0].Sender || senders[1].String() != batches[1].Sender {
		t.Fatal("wrong participants")
	}
	if _, err := groupSenders(senders[0], batches); err == nil {
		t.Fatal("direct chat accepted")
	}
	for _, bad := range []GroupReceipt{{"", []string{"a"}}, {group.String(), []string{"a"}}, {"123456@lid", nil}, {"123456@lid", []string{""}}, {"123456@lid", make([]string, 101)}} {
		if _, err := groupSenders(group, append(batches, bad)); err != ErrInvalidChatAction {
			t.Fatal("invalid receipt accepted")
		}
	}
}
