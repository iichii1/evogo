package whatsmeow_service

import (
	"context"
	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	message_model "github.com/evolution-foundation/evolution-go/pkg/message/model"
	message_repository "github.com/evolution-foundation/evolution-go/pkg/message/repository"
	"github.com/evolution-foundation/evolution-go/pkg/runtimestate"
	"github.com/patrickmn/go-cache"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"testing"
	"testing/synctest"
	"time"
)

func TestEarlyRouting(t *testing.T) {
	i := &instance_model.Instance{Events: "MESSAGE,CHAT_SYNC,GROUP", Webhook: "http://hook"}
	c := &config.Config{}
	for _, tc := range []struct {
		event, chat string
		want        bool
	}{
		{"Message", "", true}, {"ButtonClick", "", true}, {"Archive", "", true}, {"HistorySync", "", false}, {"Receipt", "test@g.us", true}, {"Receipt", "test@newsletter", false}, {"SendMessage", "test@g.us", true}, {"SendMessage", "", false},
	} {
		if WantsEvent(i, c, tc.event, tc.chat) != tc.want {
			t.Error(tc)
		}
	}
	i.Events = "ALL"
	if !WantsEvent(i, c, "HistorySync", "") || NeedsEventToken(i, c) {
		t.Fatal("HTTP route")
	}
	i.Webhook = "disabled"
	if WantsEvent(i, c, "HistorySync", "") {
		t.Fatal("no destination")
	}
	c.AmqpGlobalEnabled = true
	c.AmqpSpecificEvents = []string{"Message"}
	c.AmqpGlobalEvents = []string{"HISTORY_SYNC"}
	if WantsEvent(i, c, "HistorySync", "") || !NeedsEventToken(i, c) {
		t.Fatal("specific AMQP precedence")
	}
	c.NatsGlobalEnabled = true
	c.NatsGlobalEvents = []string{"HISTORY_SYNC"}
	if !WantsEvent(i, c, "HistorySync", "") {
		t.Fatal("global NATS suppressed")
	}
}
func TestDispatchPressure(t *testing.T) {
	for _, size := range []int{1, 16 << 20} {
		d := newEventDispatcher()
		started, release := make(chan struct{}), make(chan struct{})
		d.Run("a", 1, func() { close(started); <-release })
		<-started
		n := 256
		if size > 1 {
			n = 1
		}
		order := make(chan int, n+1)
		for j := range n {
			d.Run("a", size, func() { order <- j })
		}
		done := make(chan struct{})
		go func() { d.Run("a", 1, func() { order <- n }); close(done) }()
		waitUntil(t, "blocked producer", func() bool { d.mu.Lock(); defer d.mu.Unlock(); l := d.lanes["a"]; return l.issued > l.next })
		other := make(chan struct{})
		d.Run("b", 1, func() { close(other) })
		select {
		case <-other:
		case <-time.After(time.Second):
			t.Fatal("second instance blocked")
		}
		close(release)
		for j := 0; j <= n; j++ {
			select {
			case got := <-order:
				if got != j {
					t.Fatal("out of order")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("lost event")
			}
		}
		<-done
	}
}

type receiptSink struct {
	message_repository.MessageRepository
	rows chan []message_model.Message
}

func (s receiptSink) InsertReceipts(rows []message_model.Message) error { s.rows <- rows; return nil }
func TestBatchReceipts(t *testing.T) {
	for _, status := range []types.ReceiptType{types.ReceiptTypeRead, types.ReceiptTypeDelivered} {
		sink := receiptSink{rows: make(chan []message_model.Message, 2)}
		c := &MyClient{config: &config.Config{DatabaseSaveMessages: true}, Instance: &instance_model.Instance{}, messageRepository: sink, processedMessages: cache.New(0, 0)}
		e := &events.Receipt{MessageIDs: []types.MessageID{"a", "b", "a"}, Type: status}
		c.myEventHandler(e)
		select {
		case rows := <-sink.rows:
			if len(rows) != 2 || rows[0].MessageID != "a" || rows[1].MessageID != "b" {
				t.Error("wrong batch")
			}
		case <-time.After(time.Second):
			t.Fatal("missing batch")
		}
	}
}

func TestAutoReadOnceAndOnlyInLiveSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		chat := types.NewJID("group", types.GroupServer)
		sender := types.NewJID("member", types.HiddenUserServer)
		info := &types.MessageInfo{ID: "original", Timestamp: time.Now()}
		info.Chat = chat
		info.Sender = sender
		c := &MyClient{Instance: &instance_model.Instance{}, session: runtimestate.NewSession()}
		count := 0
		mark := func(_ context.Context, ids []types.MessageID, _ time.Time, to, from types.JID, _ ...types.ReceiptType) error {
			count++
			if len(ids) != 1 || ids[0] != "original" || to != chat || from != sender {
				t.Error("wrong group receipt")
			}
			return nil
		}
		c.scheduleAutoRead(info, mark)
		c.Instance.ReadMessages = true
		info.IsFromMe = true
		c.scheduleAutoRead(info, mark)
		info.IsFromMe = false
		c.scheduleAutoRead(info, mark)
		info.ID = "changed"
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if count != 1 {
			t.Fatalf("expected one receipt, got %d", count)
		}
		c.scheduleAutoRead(info, mark)
		c.session.Stop("test")
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if count != 1 {
			t.Error("obsolete session marked as read")
		}
	})
}
