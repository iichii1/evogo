package send_service

import (
	"encoding/json"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	whatsmeow_service "github.com/evolution-foundation/evolution-go/pkg/whatsmeow/service"
)

// dispatchRecorder faz o papel do whatsmeowService e guarda o que iria ao
// webhook.
type dispatchRecorder struct {
	whatsmeow_service.WhatsmeowService
	mu       sync.Mutex
	queues   []string
	payloads [][]byte
}

func (d *dispatchRecorder) DispatchEvent(_ *instance_model.Instance, queueName string, jsonData []byte, _, _ string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queues = append(d.queues, queueName)
	d.payloads = append(d.payloads, jsonData)
}

// O Status publicado pela API ia para o webhook com a fila "sendstatus", sem o
// ID da instância na frente. Os produtores só aceitam "<instância>.<evento>" e
// descartavam o evento em silêncio.
func TestSendStatusWebhookUsesTheQueueOfTheInstance(t *testing.T) {
	recorder := &dispatchRecorder{}
	s := &sendService{
		whatsmeowService: recorder,
		config:           &config.Config{},
		loggerWrapper:    logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()}),
	}
	instance := &instance_model.Instance{Id: "i1", Events: "SEND_MESSAGE", Webhook: "http://hook", Name: "Instância de teste"}
	sent := &MessageSendStruct{
		Info:    types.MessageInfo{ID: "3EB0STATUS"},
		Message: &waE2E.Message{Conversation: proto.String("bom dia")},
	}

	s.sendStatusWebhook(sent, instance, "text")

	if len(recorder.queues) != 1 {
		t.Fatalf("eventos ao webhook = %d, esperado 1", len(recorder.queues))
	}
	if got := recorder.queues[0]; got != "i1.sendstatus" {
		t.Errorf("fila = %q, esperado %q", got, "i1.sendstatus")
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(recorder.payloads[0], &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != "SendStatus" || payload["instanceId"] != "i1" {
		t.Errorf("evento = %v, instância = %v", payload["event"], payload["instanceId"])
	}
}
