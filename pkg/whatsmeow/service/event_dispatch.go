package whatsmeow_service

import (
	"strings"
	"sync"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	"github.com/evolution-foundation/evolution-go/pkg/internal/event_types"
	"github.com/evolution-foundation/evolution-go/pkg/utils"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
)

// eventDispatcher roda o trabalho de cada instância na ordem em que chegou, um de
// cada vez, sem que uma instância espere pela outra. Sob pressão apenas a instância cheia espera.
//
// Antes cada evento ia para CallWebhook numa goroutine própria (go CallWebhook),
// e nada garantia a ordem: um recibo pequeno podia chegar ao webhook antes da
// mensagem a que se refere, e um evento que falhava era ultrapassado pelos
// seguintes. A fila do webhook entrega na ordem em que recebe; este despachante
// faz ela receber na ordem em que o WhatsApp produziu.
type eventDispatcher struct {
	mu    sync.Mutex
	lanes map[string]*dispatchLane
}

type dispatchLane struct {
	jobs         []func()
	sizes        []int
	bytes        int
	space        *sync.Cond
	issued, next uint64
}

func newEventDispatcher() *eventDispatcher {
	return &eventDispatcher{lanes: make(map[string]*dispatchLane)}
}

// Run enfileira job na fila de key. A fila só existe enquanto tem trabalho; um
// dispatcher nil (serviço montado à mão nos testes) roda job na hora.
func (d *eventDispatcher) Run(key string, size int, job func()) {
	if d == nil {
		job()
		return
	}
	d.mu.Lock()
	lane, running := d.lanes[key]
	if !running {
		lane = &dispatchLane{space: sync.NewCond(&d.mu)}
		d.lanes[key] = lane
	}
	// Tickets keep waiting producers in arrival order. An oversized event
	// may enter an empty lane alone so it cannot block that lane forever.
	ticket := lane.issued
	lane.issued++
	for ticket != lane.next || len(lane.jobs) >= 256 || (len(lane.jobs) > 0 && lane.bytes+size > 16<<20) {
		lane.space.Wait()
	}
	lane.next++
	lane.bytes += size
	lane.sizes = append(lane.sizes, size)
	lane.jobs = append(lane.jobs, job)
	lane.space.Broadcast()
	d.mu.Unlock()

	if !running {
		go d.drain(key, lane)
	}
}

func (d *eventDispatcher) drain(key string, lane *dispatchLane) {
	for {
		d.mu.Lock()
		for len(lane.jobs) == 0 && lane.next != lane.issued {
			lane.space.Wait()
		}
		if len(lane.jobs) == 0 {
			delete(d.lanes, key)
			d.mu.Unlock()
			return
		}
		job := lane.jobs[0]
		lane.jobs[0] = nil
		lane.jobs = lane.jobs[1:]
		lane.bytes -= lane.sizes[0]
		lane.sizes = lane.sizes[1:]
		lane.space.Broadcast()
		d.mu.Unlock()

		job()
	}
}

// DispatchWebhook leva o evento a CallWebhook na ordem da instância, com limite por instância.
// Usado quando o chamador dispõe apenas do JSON já serializado.
func (w *whatsmeowService) DispatchWebhook(instance *instance_model.Instance, queueName string, jsonData []byte) {
	key := ""
	if instance != nil {
		key = instance.Id
	}
	w.eventDispatcher.Run(key, len(jsonData), func() { w.CallWebhook(instance, queueName, jsonData) })
}

func subscribed(list, event, chat string) bool {
	group := globalEventGroup(event)
	for _, s := range strings.Split(list, ",") {
		if !event_types.IsEventType(s) {
			continue
		}
		if s == "ALL" || s == group || event == "Archive" && s == "CHAT_SYNC" || event == "ButtonClick" && s == "MESSAGE" {
			return true
		}
		if event == "Message" || event == "SendMessage" || event == "Receipt" {
			if s == "GROUP" && strings.HasSuffix(chat, "@g.us") || s == "NEWSLETTER" && strings.HasSuffix(chat, "@newsletter") {
				return true
			}
		}
	}
	return false
}

func localBroker(i *instance_model.Instance) bool {
	for _, s := range []string{i.RabbitmqEnable, i.NatsEnable, i.WebSocketEnable} {
		if s == "true" || s == "enabled" {
			return true
		}
	}
	return false
}

// NeedsEventToken preserves the legacy broker envelope. HTTP uses signed bodies.
func NeedsEventToken(i *instance_model.Instance, c *config.Config) bool {
	return localBroker(i) || c.AmqpGlobalEnabled || c.NatsGlobalEnabled
}

// WantsEvent checks local subscriptions and both global routes before encoding.
func WantsEvent(i *instance_model.Instance, c *config.Config, event, chat string) bool {
	if (localBroker(i) || i.Webhook != "" && i.Webhook != "disabled") && subscribed(i.Events, event, chat) {
		return true
	}
	amqp, nats := globalRoutes(c, event)
	return amqp || nats
}

// Specific AMQP events take precedence over groups. NATS always uses groups.
func globalRoutes(c *config.Config, event string) (amqp, nats bool) {
	group := globalEventGroup(event)
	nats = c.NatsGlobalEnabled && group != "" && utils.Find(c.NatsGlobalEvents, group)
	if c.AmqpGlobalEnabled {
		if len(c.AmqpSpecificEvents) > 0 {
			amqp = utils.Find(c.AmqpSpecificEvents, event)
		} else {
			amqp = group != "" && utils.Find(c.AmqpGlobalEvents, group)
		}
	}
	return
}

func (w *whatsmeowService) DispatchEvent(i *instance_model.Instance, q string, body []byte, event, chat string) {
	if !subscribed(i.Events, event, chat) {
		return
	}
	w.eventDispatcher.Run(i.Id, len(body), func() { w.sendToQueueOrWebhook(i, q, body) })
}
