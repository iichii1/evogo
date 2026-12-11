// Package metrics guarda os contadores do processo e escreve as métricas no
// formato de texto do Prometheus.
//
// Os bugs mais graves do upstream (vazamento de pool de conexões, loop de
// reconexão) só apareciam tarde porque nada media isso. Aqui ficam só contadores
// atômicos, sem dependência nova: os valores que mudam pouco (instâncias
// conectadas, conexões do pool) são lidos na hora da coleta pelo handler de
// /metrics.
package metrics

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Counter é um contador que só cresce e pode ser usado de qualquer goroutine.
type Counter struct {
	n atomic.Uint64
}

// Inc soma 1.
func (c *Counter) Inc() { c.n.Add(1) }

// Add soma n.
func (c *Counter) Add(n uint64) { c.n.Add(n) }

// Value devolve o valor atual.
func (c *Counter) Value() uint64 { return c.n.Load() }

// Contadores do processo. Quem produz o evento chama Inc; /metrics lê.
var (
	// InstanceReconnects conta cada reconexão de cliente iniciada (automática ou
	// pedida pela API).
	InstanceReconnects Counter
	// InstanceDisconnects conta as quedas inesperadas (events.Disconnected). Uma
	// instância que cai em loop aparece aqui antes de aparecer nos logs.
	InstanceDisconnects Counter
	// WebhookDelivered conta os webhooks entregues com resposta 2xx.
	WebhookDelivered Counter
	// WebhookAttemptFailures conta cada tentativa de webhook que falhou.
	WebhookAttemptFailures Counter
	// WebhookGivenUp conta os webhooks descartados depois da última tentativa:
	// recusados pelo destino (4xx) e, sem o acúmulo, os que esgotaram as cinco
	// tentativas em memória.
	WebhookGivenUp Counter
	// WebhookDropped* contam os webhooks tirados do acúmulo sem entrega, por
	// motivo: passaram da idade máxima, a instância passou do limite de eventos
	// ou de bytes guardados, eram de presença e já não valiam (presença não é
	// guardada nem repetida), ou a instância foi apagada e não há mais o token
	// que assina a entrega.
	WebhookDroppedMaxAge       Counter
	WebhookDroppedMaxEvents    Counter
	WebhookDroppedMaxBytes     Counter
	WebhookDroppedTransient    Counter
	WebhookDroppedInstanceGone Counter
	// WebhookPersistFailures conta os webhooks que não puderam ser gravados no
	// banco e ficaram só na memória (uma reinicialização os perde).
	WebhookPersistFailures Counter

	// SendQueueDelayed conta as mensagens que esperaram a vez na fila de envio.
	SendQueueDelayed Counter
	// SendQueueWaitMilliseconds soma o tempo que as mensagens esperaram na fila.
	SendQueueWaitMilliseconds Counter
	// SendQueueRejectedFull conta as mensagens recusadas porque a fila da
	// instância estava cheia.
	SendQueueRejectedFull Counter
	// SendQueueRejectedTimeout conta as mensagens recusadas porque a vez delas só
	// chegaria depois do tempo máximo de espera.
	SendQueueRejectedTimeout Counter
	// SendQueueWaiting é quantas mensagens esperam a vez agora (sobe e desce).
	SendQueueWaiting atomic.Int64
)

// OutboxStats é o acúmulo de webhooks esperando entrega num instante.
type OutboxStats struct {
	Pending      int
	PendingBytes int64
	// Oldest é quando o evento mais antigo foi guardado; zero sem acúmulo.
	Oldest time.Time
}

var outboxSource atomic.Pointer[func() OutboxStats]

// SetWebhookOutbox liga as métricas do acúmulo de webhooks a quem o mantém. O
// valor é lido na hora da coleta, porque a idade do mais antigo cresce mesmo sem
// evento novo.
func SetWebhookOutbox(source func() OutboxStats) {
	if source == nil {
		outboxSource.Store(nil)
		return
	}
	outboxSource.Store(&source)
}

func webhookOutboxStats() OutboxStats {
	if source := outboxSource.Load(); source != nil {
		return (*source)()
	}
	return OutboxStats{}
}

// Kind é o tipo da métrica no formato Prometheus.
type Kind string

const (
	KindCounter Kind = "counter"
	KindGauge   Kind = "gauge"
)

// Sample é um valor de uma métrica, com rótulos opcionais.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Metric é uma métrica com todas as suas amostras.
type Metric struct {
	Name    string
	Help    string
	Kind    Kind
	Samples []Sample
}

// Gauge cria uma métrica de tipo gauge com uma amostra sem rótulos.
func Gauge(name, help string, value float64) Metric {
	return Metric{Name: name, Help: help, Kind: KindGauge, Samples: []Sample{{Value: value}}}
}

// Process devolve os contadores do processo como métricas.
func Process() []Metric {
	counter := func(name, help string, c *Counter) Metric {
		return Metric{Name: name, Help: help, Kind: KindCounter, Samples: []Sample{{Value: float64(c.Value())}}}
	}
	waiting := SendQueueWaiting.Load()
	if waiting < 0 {
		waiting = 0
	}
	outbox := webhookOutboxStats()
	oldestSeconds := 0.0
	if !outbox.Oldest.IsZero() {
		oldestSeconds = math.Max(0, math.Floor(time.Since(outbox.Oldest).Seconds()))
	}
	dropped := func(reason string, c *Counter) Sample {
		return Sample{Labels: map[string]string{"reason": reason}, Value: float64(c.Value())}
	}
	return []Metric{
		counter("evogo_instance_reconnects_total", "Reconexões de cliente iniciadas, automáticas ou pedidas pela API.", &InstanceReconnects),
		counter("evogo_instance_disconnects_total", "Quedas inesperadas de conexão com o WhatsApp.", &InstanceDisconnects),
		counter("evogo_webhook_delivered_total", "Webhooks entregues com resposta 2xx.", &WebhookDelivered),
		counter("evogo_webhook_attempt_failures_total", "Tentativas de webhook que falharam.", &WebhookAttemptFailures),
		counter("evogo_webhook_given_up_total", "Webhooks descartados depois da última tentativa.", &WebhookGivenUp),
		{
			Name: "evogo_webhook_dropped_total",
			Help: "Webhooks tirados do acúmulo sem entrega, por motivo.",
			Kind: KindCounter,
			Samples: []Sample{
				dropped("max_age", &WebhookDroppedMaxAge),
				dropped("max_events", &WebhookDroppedMaxEvents),
				dropped("max_bytes", &WebhookDroppedMaxBytes),
				dropped("transient", &WebhookDroppedTransient),
				dropped("instance_gone", &WebhookDroppedInstanceGone),
			},
		},
		counter("evogo_webhook_persist_failures_total", "Webhooks que não puderam ser gravados no banco e ficaram só na memória.", &WebhookPersistFailures),
		Gauge("evogo_webhook_pending", "Webhooks guardados esperando entrega.", float64(outbox.Pending)),
		Gauge("evogo_webhook_pending_bytes", "Bytes dos webhooks guardados esperando entrega.", float64(outbox.PendingBytes)),
		Gauge("evogo_webhook_oldest_pending_seconds", "Idade, em segundos, do webhook mais antigo esperando entrega.", oldestSeconds),
		counter("evogo_send_queue_delayed_total", "Mensagens que esperaram a vez na fila de envio.", &SendQueueDelayed),
		counter("evogo_send_queue_wait_milliseconds_total", "Tempo total que as mensagens esperaram na fila de envio.", &SendQueueWaitMilliseconds),
		counter("evogo_send_queue_rejected_full_total", "Mensagens recusadas porque a fila da instância estava cheia.", &SendQueueRejectedFull),
		counter("evogo_send_queue_rejected_timeout_total", "Mensagens recusadas porque a vez delas passaria do tempo máximo de espera.", &SendQueueRejectedTimeout),
		Gauge("evogo_send_queue_waiting", "Mensagens esperando a vez na fila de envio agora.", float64(waiting)),
	}
}

// Write escreve as métricas no formato de texto do Prometheus (versão 0.0.4).
// As amostras de cada métrica saem ordenadas pelos rótulos, para a saída ser
// estável.
func Write(w io.Writer, metrics []Metric) error {
	for _, m := range metrics {
		if _, err := fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.Name, escapeHelp(m.Help), m.Name, m.Kind); err != nil {
			return err
		}

		lines := make([]string, 0, len(m.Samples))
		for _, s := range m.Samples {
			lines = append(lines, fmt.Sprintf("%s%s %s", m.Name, formatLabels(s.Labels), formatValue(s.Value)))
		}
		sort.Strings(lines)
		for _, line := range lines {
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}
	return nil
}

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	names := make([]string, 0, len(labels))
	for name := range labels {
		names = append(names, name)
	}
	sort.Strings(names)

	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, name, escapeLabelValue(labels[name])))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func formatValue(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%g", v)
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
)

func escapeHelp(s string) string       { return helpEscaper.Replace(s) }
func escapeLabelValue(s string) string { return labelEscaper.Replace(s) }
