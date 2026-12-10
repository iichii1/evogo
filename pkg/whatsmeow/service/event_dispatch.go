package whatsmeow_service

import (
	"sync"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
)

// eventDispatcher roda o trabalho de cada instância na ordem em que chegou, um de
// cada vez, sem que uma instância espere pela outra. Quem chama não espera.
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
	jobs []func()
}

func newEventDispatcher() *eventDispatcher {
	return &eventDispatcher{lanes: make(map[string]*dispatchLane)}
}

// Run enfileira job na fila de key. A fila só existe enquanto tem trabalho; um
// dispatcher nil (serviço montado à mão nos testes) roda job na hora.
func (d *eventDispatcher) Run(key string, job func()) {
	if d == nil {
		job()
		return
	}
	d.mu.Lock()
	lane, running := d.lanes[key]
	if !running {
		lane = &dispatchLane{}
		d.lanes[key] = lane
	}
	lane.jobs = append(lane.jobs, job)
	d.mu.Unlock()

	if !running {
		go d.drain(key, lane)
	}
}

func (d *eventDispatcher) drain(key string, lane *dispatchLane) {
	for {
		d.mu.Lock()
		if len(lane.jobs) == 0 {
			delete(d.lanes, key)
			d.mu.Unlock()
			return
		}
		job := lane.jobs[0]
		lane.jobs[0] = nil
		lane.jobs = lane.jobs[1:]
		d.mu.Unlock()

		job()
	}
}

// DispatchWebhook leva o evento a CallWebhook na ordem da instância, sem esperar.
// É o caminho de todo evento produzido pelo handler e pelos envios; CallWebhook
// continua síncrono para quem precisa da resposta na hora (os testes do filtro).
func (w *whatsmeowService) DispatchWebhook(instance *instance_model.Instance, queueName string, jsonData []byte) {
	key := ""
	if instance != nil {
		key = instance.Id
	}
	w.eventDispatcher.Run(key, func() { w.CallWebhook(instance, queueName, jsonData) })
}
