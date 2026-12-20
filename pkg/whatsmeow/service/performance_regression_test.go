package whatsmeow_service

import (
	"encoding/json"
	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/patrickmn/go-cache"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestLeanGroupWebhook(t *testing.T) {
	cfg := &config.Config{LogDirectory: t.TempDir()}
	log := logger_wrapper.NewLoggerManager(cfg)
	p := &orderProducer{}
	w := &whatsmeowService{config: cfg, loggerWrapper: log, webhookProducer: p}
	i := &instance_model.Instance{Id: "test", Events: "GROUP", Webhook: "http://hook"}
	c := &MyClient{config: cfg, Instance: i, userID: i.Id, loggerWrapper: log, service: w}
	msg := &waE2E.Message{Conversation: proto.String("test")}
	evt := &events.Message{Message: msg, RawMessage: msg}
	evt.Info.Chat = types.NewJID("group", types.GroupServer)
	evt.Info.IsGroup = true
	c.myEventHandler(evt)
	got := p.of(i.Id)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got[0]), &body); err != nil {
		t.Fatal(err)
	}
	data := body["data"].(map[string]any)
	if _, ok := body["instanceToken"]; ok {
		t.Error("unnecessary token serialization")
	}
	if data["groupData"] != nil || data["RawMessage"] != nil || data["Message"].(map[string]any)["conversation"] != "test" || evt.RawMessage != msg {
		t.Error("unexpected group payload")
	}
}
func TestEmptyReceiptIgnored(t *testing.T) {
	cfg := &config.Config{LogDirectory: t.TempDir()}
	c := &MyClient{config: cfg, Instance: &instance_model.Instance{}, loggerWrapper: logger_wrapper.NewLoggerManager(cfg), processedMessages: cache.New(0, 0)}
	c.myEventHandler(&events.Receipt{})
}
