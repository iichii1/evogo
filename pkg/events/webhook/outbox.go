package webhook_producer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gomessguii/logger"

	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/metrics"
	"github.com/evolution-foundation/evolution-go/pkg/utils"
)

// Fila persistente do webhook.
//
// Antes cada evento ia para uma goroutine com cinco tentativas em memória, 30 s
// entre elas, e era descartado depois disso: uma queda do destino de mais de uns
// dois minutos, ou uma reinicialização da EvoGo durante as tentativas, perdia
// todos os eventos daquele intervalo. Agora o evento é gravado no PostgreSQL da
// própria EvoGo antes da primeira tentativa e só sai de lá quando o destino
// responde 2xx (ou quando passa de um limite).
//
// Cada instância tem uma fila por URL de destino, com um único trabalhador: os
// eventos saem um de cada vez, na ordem em que entraram, e um evento que falha
// segura os seguintes daquela fila, nunca os das outras instâncias.

// OutboxConfig são os limites e os tempos da fila. Campos zerados usam o padrão
// de DefaultOutboxConfig.
type OutboxConfig struct {
	// MaxAge é a idade máxima de um evento guardado; mais velho que isso, ele é
	// descartado sem entrega.
	MaxAge time.Duration
	// MaxEvents e MaxBytes limitam o acúmulo de cada fila (instância e URL).
	// Passando de um deles, os eventos mais antigos saem.
	MaxEvents int
	MaxBytes  int64
	// RequestTimeout limita cada tentativa.
	RequestTimeout time.Duration
	// MinBackoff e MaxBackoff limitam a espera depois de uma falha passageira,
	// que dobra a cada falha seguida da fila.
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// RejectedAttempts é quantas vezes um evento recusado pelo destino (4xx que
	// não seja 408, 425 ou 429) é tentado antes de ser descartado.
	RejectedAttempts int
	// TransientMaxAge é quanto um evento de presença pode esperar a vez; depois
	// disso ele já não descreve o presente e é descartado.
	TransientMaxAge time.Duration
}

// DefaultOutboxConfig são os padrões da fila; OPERACAO.md explica cada um.
func DefaultOutboxConfig() OutboxConfig {
	return OutboxConfig{
		MaxAge:           72 * time.Hour,
		MaxEvents:        50000,
		MaxBytes:         256 << 20,
		RequestTimeout:   60 * time.Second,
		MinBackoff:       time.Second,
		MaxBackoff:       time.Minute,
		RejectedAttempts: 3,
		TransientMaxAge:  15 * time.Second,
	}
}

func (c OutboxConfig) withDefaults() OutboxConfig {
	d := DefaultOutboxConfig()
	if c.MaxAge <= 0 {
		c.MaxAge = d.MaxAge
	}
	if c.MaxEvents <= 0 {
		c.MaxEvents = d.MaxEvents
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = d.MaxBytes
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = d.RequestTimeout
	}
	if c.MinBackoff <= 0 {
		c.MinBackoff = d.MinBackoff
	}
	if c.MaxBackoff < c.MinBackoff {
		c.MaxBackoff = c.MinBackoff
	}
	if c.RejectedAttempts <= 0 {
		c.RejectedAttempts = d.RejectedAttempts
	}
	if c.TransientMaxAge <= 0 {
		c.TransientMaxAge = d.TransientMaxAge
	}
	return c
}

// OutboxEvent é um webhook guardado até o destino responder 2xx. O corpo é o
// que vai ao destino, sem o token da instância, que só entra na assinatura, na
// hora de cada tentativa (signature.go). A URL pode trazer um segredo e não vai
// para o log.
type OutboxEvent struct {
	ID         int64     `gorm:"primaryKey;autoIncrement"`
	InstanceID string    `gorm:"type:varchar(255);not null"`
	URL        string    `gorm:"type:text;not null"`
	Payload    []byte    `gorm:"type:bytea;not null"`
	Size       int64     `gorm:"not null"`
	CreatedAt  time.Time `gorm:"not null"`
}

// TableName fixa o nome da tabela.
func (OutboxEvent) TableName() string { return "webhook_outbox" }

// OutboxStore guarda os eventos até a entrega. A implementação de verdade usa o
// PostgreSQL da EvoGo (NewGormOutboxStore).
type OutboxStore interface {
	// Insert grava o evento e preenche o ID, que cresce na ordem da gravação.
	Insert(ctx context.Context, event *OutboxEvent) error
	// Payload devolve o corpo de um evento guardado, ou errOutboxEventGone.
	Payload(ctx context.Context, id int64) ([]byte, error)
	// Delete apaga os eventos; um ID que já não existe é ignorado.
	Delete(ctx context.Context, ids []int64) error
	// Pending devolve os eventos guardados, sem o corpo, em ordem de ID.
	Pending(ctx context.Context) ([]OutboxEvent, error)
}

var errOutboxEventGone = errors.New("webhook outbox event not found")

// errBadWebhookURL é uma URL que nem vira requisição: repetir não adianta.
var errBadWebhookURL = errors.New("invalid webhook URL")

const (
	// storeTimeout limita cada operação no banco.
	storeTimeout = 10 * time.Second
	// payloadsInMemory é quantos eventos de cada fila guardam o corpo também na
	// memória. Os seguintes, numa fila acumulada, são lidos do banco na vez deles.
	payloadsInMemory = 128
	// warnEvery espaça o aviso de falha ao gravar, para um banco fora do ar não
	// encher o log.
	warnEvery = time.Minute
)

type laneKey struct{ instanceID, url string }

type outboxEntry struct {
	id        int64  // 0: só na memória (presença, ou o banco falhou ao gravar)
	payload   []byte // nil: ler do banco na vez dele
	size      int64
	createdAt time.Time
	transient bool
	rejected  int // tentativas recusadas pelo destino
}

type outboxLane struct {
	key       laneKey
	enqueueMu sync.Mutex // grava e enfileira um evento de cada vez, na mesma ordem

	// Os campos abaixo são protegidos por Outbox.mu.
	entries  []*outboxEntry
	bytes    int64
	running  bool
	inflight *outboxEntry // o evento sendo entregue agora; não sai pelos limites
	failures int          // falhas passageiras seguidas, para a espera
	lastWarn time.Time
}

// Outbox entrega os webhooks guardando no banco o que ainda não foi entregue.
type Outbox struct {
	store  OutboxStore
	tokens TokenSource // a chave da assinatura, lida a cada tentativa
	cfg    OutboxConfig
	logger *logger_wrapper.LoggerManager
	client *http.Client
	now    func() time.Time // o relógio; os testes passam um relógio falso

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	lanes  map[laneKey]*outboxLane
	closed bool
}

// NewOutbox cria a fila e retoma o que ficou guardado de uma execução anterior,
// antes de qualquer evento novo, para a ordem de cada instância se manter.
// tokens dá o token atual de cada instância, a chave com que cada tentativa é
// assinada.
func NewOutbox(store OutboxStore, tokens TokenSource, cfg OutboxConfig, loggerWrapper *logger_wrapper.LoggerManager) *Outbox {
	return newOutbox(store, tokens, cfg, loggerWrapper, time.Now)
}

func newOutbox(store OutboxStore, tokens TokenSource, cfg OutboxConfig, loggerWrapper *logger_wrapper.LoggerManager, now func() time.Time) *Outbox {
	ctx, cancel := context.WithCancel(context.Background())
	o := &Outbox{
		store:  store,
		tokens: tokensOrMissing(tokens),
		cfg:    cfg.withDefaults(),
		logger: loggerWrapper,
		client: &http.Client{},
		now:    now,
		ctx:    ctx,
		cancel: cancel,
		lanes:  make(map[laneKey]*outboxLane),
	}
	o.recoverPending()
	return o
}

func (o *Outbox) recoverPending() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := o.store.Pending(ctx)
	if err != nil {
		// Os eventos continuam no banco e saem na próxima inicialização.
		logger.LogError("[WEBHOOK] Could not load the pending webhooks: %v", err)
		return
	}
	if len(rows) == 0 {
		return
	}

	o.mu.Lock()
	recovered := make(map[string]int)
	var dropped []droppedEntry
	for _, row := range rows {
		l := o.laneLocked(laneKey{row.InstanceID, row.URL})
		l.entries = append(l.entries, &outboxEntry{id: row.ID, size: row.Size, createdAt: row.CreatedAt})
		l.bytes += row.Size
		recovered[row.InstanceID]++
	}
	for _, l := range o.lanes {
		dropped = append(dropped, o.trimLocked(l)...)
		o.startLocked(l)
	}
	o.mu.Unlock()

	o.discard(dropped)
	for instanceID, n := range recovered {
		o.logger.GetLogger(instanceID).LogInfo("[%s] %d pending webhook(s) recovered from the database", instanceID, n)
	}
	logger.LogInfo("[WEBHOOK] %d pending webhook(s) recovered from the database", len(rows))
}

// Enqueue guarda o evento e o entrega na ordem da fila. Um evento comum é
// gravado no banco antes de Enqueue voltar; presença (transient) não é gravada,
// tem uma tentativa só e é descartada se a fila estiver travada.
func (o *Outbox) Enqueue(instanceID, url string, payload []byte, transient bool) {
	key := laneKey{instanceID, url}
	o.mu.Lock()
	l := o.laneLocked(key)
	o.mu.Unlock()

	l.enqueueMu.Lock()
	defer l.enqueueMu.Unlock()

	entry := &outboxEntry{payload: payload, size: int64(len(payload)), createdAt: o.now(), transient: transient}

	if transient {
		o.mu.Lock()
		blocked := l.failures > 0 && len(l.entries) > 0
		o.mu.Unlock()
		if blocked {
			metrics.WebhookDroppedTransient.Inc()
			return
		}
	} else {
		row := OutboxEvent{InstanceID: instanceID, URL: url, Payload: payload, Size: entry.size, CreatedAt: entry.createdAt}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		err := o.store.Insert(ctx, &row)
		cancel()
		if err != nil {
			metrics.WebhookPersistFailures.Inc()
			o.warnPersistFailure(l, err)
		} else {
			entry.id = row.ID
		}
	}

	o.mu.Lock()
	if o.closed {
		// Desligando: o que foi gravado sai na próxima inicialização.
		o.mu.Unlock()
		return
	}
	if entry.id != 0 && len(l.entries) >= payloadsInMemory {
		entry.payload = nil
	}
	l.entries = append(l.entries, entry)
	l.bytes += entry.size
	dropped := o.trimLocked(l)
	o.startLocked(l)
	o.mu.Unlock()

	o.discard(dropped)
}

func (o *Outbox) warnPersistFailure(l *outboxLane, err error) {
	o.mu.Lock()
	now := o.now()
	warn := now.Sub(l.lastWarn) >= warnEvery
	if warn {
		l.lastWarn = now
	}
	o.mu.Unlock()
	if warn {
		o.logger.GetLogger(l.key.instanceID).LogWarn("[%s] webhook kept only in memory, the database did not save it - url: %s, error: %v", l.key.instanceID, utils.RedactURL(l.key.url), err)
	}
}

// Stats devolve o acúmulo atual, para /metrics.
func (o *Outbox) Stats() metrics.OutboxStats {
	o.mu.Lock()
	defer o.mu.Unlock()
	var s metrics.OutboxStats
	for _, l := range o.lanes {
		if len(l.entries) == 0 {
			continue
		}
		s.Pending += len(l.entries)
		s.PendingBytes += l.bytes
		if oldest := l.entries[0].createdAt; s.Oldest.IsZero() || oldest.Before(s.Oldest) {
			s.Oldest = oldest
		}
	}
	return s
}

// Close para os trabalhadores e espera que terminem. O que estava gravado
// continua no banco e sai na próxima inicialização; o que estava só na memória
// se perde.
func (o *Outbox) Close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
	o.cancel()
	o.wg.Wait()
}

func (o *Outbox) laneLocked(key laneKey) *outboxLane {
	l := o.lanes[key]
	if l == nil {
		l = &outboxLane{key: key}
		o.lanes[key] = l
	}
	return l
}

func (o *Outbox) startLocked(l *outboxLane) {
	if l.running || o.closed || len(l.entries) == 0 {
		return
	}
	l.running = true
	o.wg.Add(1)
	go o.run(l)
}

type dropReason string

const (
	dropMaxAge    dropReason = "max_age"
	dropMaxEvents dropReason = "max_events"
	dropMaxBytes  dropReason = "max_bytes"
	dropTransient dropReason = "transient"
	dropRejected  dropReason = "rejected"
	// dropInstanceGone: a instância foi apagada, e sem o token dela não há como
	// assinar a entrega.
	dropInstanceGone dropReason = "instance_gone"
)

type droppedEntry struct {
	key    laneKey
	entry  *outboxEntry
	reason dropReason
}

// trimLocked tira os eventos mais antigos enquanto a fila passa dos limites. O
// evento sendo entregue agora fica.
func (o *Outbox) trimLocked(l *outboxLane) []droppedEntry {
	var dropped []droppedEntry
	for {
		var reason dropReason
		switch {
		case len(l.entries) > o.cfg.MaxEvents:
			reason = dropMaxEvents
		case l.bytes > o.cfg.MaxBytes:
			reason = dropMaxBytes
		default:
			return dropped
		}
		i := 0
		if l.entries[0] == l.inflight {
			i = 1
		}
		if i >= len(l.entries) {
			return dropped
		}
		entry := l.entries[i]
		l.entries = append(l.entries[:i], l.entries[i+1:]...)
		l.bytes -= entry.size
		dropped = append(dropped, droppedEntry{key: l.key, entry: entry, reason: reason})
	}
}

// discard apaga do banco e conta os eventos que saíram sem entrega.
func (o *Outbox) discard(dropped []droppedEntry) {
	if len(dropped) == 0 {
		return
	}
	var ids []int64
	perLane := make(map[laneKey]map[dropReason]int)
	for _, d := range dropped {
		if d.entry.id != 0 {
			ids = append(ids, d.entry.id)
		}
		switch d.reason {
		case dropMaxAge:
			metrics.WebhookDroppedMaxAge.Inc()
		case dropMaxEvents:
			metrics.WebhookDroppedMaxEvents.Inc()
		case dropMaxBytes:
			metrics.WebhookDroppedMaxBytes.Inc()
		case dropTransient:
			metrics.WebhookDroppedTransient.Inc()
		case dropRejected:
			metrics.WebhookGivenUp.Inc()
		case dropInstanceGone:
			metrics.WebhookDroppedInstanceGone.Inc()
		}
		if perLane[d.key] == nil {
			perLane[d.key] = make(map[dropReason]int)
		}
		perLane[d.key][d.reason]++
	}
	o.deleteRows(ids)
	for key, reasons := range perLane {
		for reason, n := range reasons {
			switch reason {
			case dropTransient, dropRejected:
				// Presença descartada é rotina; a recusa já foi registrada com o motivo.
				continue
			case dropInstanceGone:
				// Vai para o log geral: o da instância apagada não seria mais lido.
				logger.LogWarn("[WEBHOOK] %d webhook(s) of a deleted instance discarded without delivery - instance: %s, url: %s", n, key.instanceID, utils.RedactURL(key.url))
				continue
			}
			o.logger.GetLogger(key.instanceID).LogError("[%s] %d webhook(s) discarded without delivery (%s) - url: %s", key.instanceID, n, reason, utils.RedactURL(key.url))
		}
	}
}

func (o *Outbox) deleteRows(ids []int64) {
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if err := o.store.Delete(ctx, ids); err != nil {
		// O evento já saiu da fila. Se a linha ficar, ele é entregue de novo na
		// próxima inicialização; o Whatsflow ignora a repetição.
		logger.LogWarn("[WEBHOOK] Could not delete %d delivered or discarded webhook(s) from the database: %v", len(ids), err)
	}
}

// head devolve o primeiro evento da fila e o marca como em entrega, ou nil se a
// fila acabou (ou a EvoGo está desligando), caso em que o trabalhador termina.
func (o *Outbox) head(l *outboxLane) *outboxEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || len(l.entries) == 0 {
		l.running = false
		l.inflight = nil
		return nil
	}
	l.inflight = l.entries[0]
	return l.inflight
}

// takeAll esvazia a fila, o evento em entrega inclusive, e devolve o que saiu.
func (o *Outbox) takeAll(l *outboxLane, reason dropReason) []droppedEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	dropped := make([]droppedEntry, 0, len(l.entries))
	for _, entry := range l.entries {
		dropped = append(dropped, droppedEntry{key: l.key, entry: entry, reason: reason})
	}
	l.entries = nil
	l.bytes = 0
	l.inflight = nil
	return dropped
}

// pop tira da fila o evento que estava em entrega.
func (o *Outbox) pop(l *outboxLane, entry *outboxEntry) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(l.entries) > 0 && l.entries[0] == entry {
		l.entries[0] = nil
		l.entries = l.entries[1:]
		l.bytes -= entry.size
	}
	l.inflight = nil
}

func (o *Outbox) run(l *outboxLane) {
	defer o.wg.Done()
	log := o.logger.GetLogger(l.key.instanceID)
	instanceID, redacted := l.key.instanceID, utils.RedactURL(l.key.url)

	for {
		entry := o.head(l)
		if entry == nil {
			return
		}

		if age := o.now().Sub(entry.createdAt); age > o.cfg.MaxAge || (entry.transient && age > o.cfg.TransientMaxAge) {
			reason := dropMaxAge
			if entry.transient {
				reason = dropTransient
			}
			o.pop(l, entry)
			o.discard([]droppedEntry{{key: l.key, entry: entry, reason: reason}})
			continue
		}

		// A chave da assinatura é lida a cada tentativa: um token trocado vale já
		// na seguinte, e uma instância apagada leva junto o que tinha na fila.
		ctx, cancel := context.WithTimeout(o.ctx, storeTimeout)
		token, err := o.tokens(ctx, instanceID)
		cancel()
		if errors.Is(err, ErrInstanceGone) {
			o.discard(o.takeAll(l, dropInstanceGone))
			continue
		}
		if err != nil {
			if o.ctx.Err() != nil {
				return
			}
			log.LogWarn("[%s] could not read the signing key of the instance, the webhook waits - error: %v", instanceID, err)
			if !o.sleep(o.cfg.MaxBackoff) {
				return
			}
			continue
		}

		body := entry.payload
		if body == nil {
			ctx, cancel := context.WithTimeout(o.ctx, storeTimeout)
			loaded, err := o.store.Payload(ctx, entry.id)
			cancel()
			if errors.Is(err, errOutboxEventGone) {
				o.pop(l, entry)
				continue
			}
			if err != nil {
				if o.ctx.Err() != nil {
					return
				}
				log.LogWarn("[%s] could not read a pending webhook from the database: %v", instanceID, err)
				if !o.sleep(o.cfg.MaxBackoff) {
					return
				}
				continue
			}
			body = loaded
		}

		status, retryAfter, err := o.deliver(l.key.url, token, body)
		if err == nil {
			o.pop(l, entry)
			metrics.WebhookDelivered.Inc()
			if entry.id != 0 {
				o.deleteRows([]int64{entry.id})
			}
			o.mu.Lock()
			recoveredAfter := l.failures
			l.failures = 0
			o.mu.Unlock()
			if recoveredAfter > 0 {
				log.LogInfo("[%s] webhook delivered again after %d failed attempt(s) - url: %s, status: %d", instanceID, recoveredAfter, redacted, status)
			} else {
				log.LogInfo("[%s] webhook sent successfully - url: %s, status: %d", instanceID, redacted, status)
			}
			continue
		}
		if o.ctx.Err() != nil {
			// Desligando no meio da tentativa: o evento gravado sai na próxima vez.
			return
		}
		metrics.WebhookAttemptFailures.Inc()

		if entry.transient {
			o.pop(l, entry)
			o.discard([]droppedEntry{{key: l.key, entry: entry, reason: dropTransient}})
			o.mu.Lock()
			l.failures++
			o.mu.Unlock()
			continue
		}

		if rejectedStatus(status) || errors.Is(err, errBadWebhookURL) {
			// O destino respondeu: não está fora do ar, recusou este evento.
			entry.rejected++
			o.mu.Lock()
			l.failures = 0
			o.mu.Unlock()
			if entry.rejected >= o.cfg.RejectedAttempts {
				o.pop(l, entry)
				o.discard([]droppedEntry{{key: l.key, entry: entry, reason: dropRejected}})
				log.LogError("[%s] webhook rejected by the destination, discarded after %d attempt(s) - url: %s, error: %v", instanceID, entry.rejected, redacted, redactErrorURL(err))
				continue
			}
			wait := o.cfg.MinBackoff << (entry.rejected - 1)
			log.LogWarn("[%s] webhook rejected - url: %s, attempt: %d, error: %v", instanceID, redacted, entry.rejected, redactErrorURL(err))
			if !o.sleep(wait) {
				return
			}
			continue
		}

		o.mu.Lock()
		l.failures++
		failures := l.failures
		pending := len(l.entries)
		o.mu.Unlock()
		wait := o.backoff(failures, retryAfter)
		log.LogWarn("[%s] webhook failed - url: %s, attempt: %d, error: %v, pending: %d, next attempt in %s", instanceID, redacted, failures, redactErrorURL(err), pending, wait)
		if !o.sleep(wait) {
			return
		}
	}
}

// backoff é a espera depois da falha número failures da fila: dobra a cada
// falha, de MinBackoff até MaxBackoff, e respeita o Retry-After do destino.
func (o *Outbox) backoff(failures int, retryAfter time.Duration) time.Duration {
	wait := o.cfg.MaxBackoff
	if failures <= 30 {
		if d := o.cfg.MinBackoff << (failures - 1); d > 0 && d < wait {
			wait = d
		}
	}
	if retryAfter > wait {
		wait = retryAfter
	}
	if wait > o.cfg.MaxBackoff {
		wait = o.cfg.MaxBackoff
	}
	return wait
}

func (o *Outbox) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-o.ctx.Done():
		return false
	}
}

// deliver faz uma tentativa, assinada com a hora dela. Devolve o status HTTP (0
// se não houve resposta) e o Retry-After do destino, se veio.
func (o *Outbox) deliver(url, token string, body []byte) (int, time.Duration, error) {
	ctx, cancel := context.WithTimeout(o.ctx, o.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", errBadWebhookURL, redactErrorURL(err))
	}
	req.Header.Set("Content-Type", "application/json")
	sign(req, token, o.now(), body)

	resp, err := o.client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	// Lê um pouco da resposta para a conexão poder ser reaproveitada.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After")), errors.New("received non-2xx response: " + resp.Status)
	}
	return resp.StatusCode, 0, nil
}

// rejectedStatus diz se o destino recusou o evento em si. Repetir o mesmo corpo
// não muda a resposta, então ele é tentado poucas vezes e descartado, para não
// travar a fila da instância. 408, 425 e 429 falam do momento, não do evento.
func rejectedStatus(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusRequestTimeout && status != http.StatusTooEarly && status != http.StatusTooManyRequests
}

func parseRetryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}
	return 0
}
