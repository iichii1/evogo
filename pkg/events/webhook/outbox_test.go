package webhook_producer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/metrics"
)

// memoryStore faz o papel do PostgreSQL nos testes de unidade. O mesmo
// comportamento contra um banco de verdade está em outbox_integration_test.go.
type memoryStore struct {
	mu         sync.Mutex
	nextID     int64
	rows       map[int64]OutboxEvent
	inserted   []string // todo corpo já gravado, na ordem, também os que já saíram
	failInsert atomic.Bool
}

func newMemoryStore() *memoryStore { return &memoryStore{rows: make(map[int64]OutboxEvent)} }

func (s *memoryStore) Insert(_ context.Context, event *OutboxEvent) error {
	if s.failInsert.Load() {
		return errors.New("banco fora do ar")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	event.ID = s.nextID
	row := *event
	row.Payload = append([]byte(nil), event.Payload...)
	s.rows[row.ID] = row
	s.inserted = append(s.inserted, string(row.Payload))
	return nil
}

func (s *memoryStore) Payload(_ context.Context, id int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[id]
	if !ok {
		return nil, errOutboxEventGone
	}
	return append([]byte(nil), row.Payload...), nil
}

func (s *memoryStore) Delete(_ context.Context, ids []int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.rows, id)
	}
	return nil
}

func (s *memoryStore) Pending(_ context.Context) ([]OutboxEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []OutboxEvent
	for _, row := range s.rows {
		row.Payload = nil
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *memoryStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows)
}

// fakeWebhook é o destino falso: fora do ar (503) até up ser ligado, e registra
// na ordem os corpos que aceitou.
type fakeWebhook struct {
	*httptest.Server
	up       atomic.Bool
	attempts atomic.Int32
	mu       sync.Mutex
	received []string
	// respond, se definido, escolhe o status pelo corpo (0 = o padrão).
	respond func(body string) int
}

func newFakeWebhook(t *testing.T) *fakeWebhook {
	t.Helper()
	f := &fakeWebhook{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		f.attempts.Add(1)
		status := http.StatusServiceUnavailable
		if f.up.Load() {
			status = http.StatusNoContent
		}
		if f.respond != nil {
			if s := f.respond(body); s != 0 {
				status = s
			}
		}
		if status >= 200 && status < 300 {
			f.mu.Lock()
			f.received = append(f.received, body)
			f.mu.Unlock()
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeWebhook) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.received...)
}

func testOutboxConfig() OutboxConfig {
	return OutboxConfig{
		MaxAge:           time.Hour,
		MaxEvents:        1000,
		MaxBytes:         1 << 20,
		RequestTimeout:   10 * time.Second, // folga para o -race com a máquina ocupada
		MinBackoff:       time.Millisecond,
		MaxBackoff:       20 * time.Millisecond,
		RejectedAttempts: 3,
		TransientMaxAge:  time.Minute,
	}
}

func newTestOutbox(t *testing.T, store OutboxStore, cfg OutboxConfig) (*Outbox, string) {
	t.Helper()
	return newTestOutboxWithClock(t, store, cfg, time.Now)
}

func newTestOutboxWithClock(t *testing.T, store OutboxStore, cfg OutboxConfig, now func() time.Time) (*Outbox, string) {
	t.Helper()
	return newTestOutboxWith(t, store, testTokens, cfg, now)
}

func newTestOutboxWith(t *testing.T, store OutboxStore, tokens TokenSource, cfg OutboxConfig, now func() time.Time) (*Outbox, string) {
	t.Helper()
	dir := t.TempDir()
	o := newOutbox(store, tokens, cfg, logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: dir}), now)
	t.Cleanup(o.Close)
	return o, dir
}

// fakeClock é um relógio que só anda quando o teste manda.
type fakeClock struct{ ns atomic.Int64 }

func newFakeClock() *fakeClock {
	c := &fakeClock{}
	c.ns.Store(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}

func (c *fakeClock) now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *fakeClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("esperando %s: tempo esgotado", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func events(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(`{"event":"Message","n":"%s%d"}`, prefix, i+1)
	}
	return out
}

func equal(a, b []string) bool {
	return strings.Join(a, "\n") == strings.Join(b, "\n")
}

type outboxCounters struct {
	delivered, attemptFailures, givenUp, maxAge, maxEvents, maxBytes, transient, persistFailures uint64
}

func outboxSnapshot() outboxCounters {
	return outboxCounters{
		delivered:       metrics.WebhookDelivered.Value(),
		attemptFailures: metrics.WebhookAttemptFailures.Value(),
		givenUp:         metrics.WebhookGivenUp.Value(),
		maxAge:          metrics.WebhookDroppedMaxAge.Value(),
		maxEvents:       metrics.WebhookDroppedMaxEvents.Value(),
		maxBytes:        metrics.WebhookDroppedMaxBytes.Value(),
		transient:       metrics.WebhookDroppedTransient.Value(),
		persistFailures: metrics.WebhookPersistFailures.Value(),
	}
}

// Uma queda do destino mais longa que as cinco tentativas antigas: o que chegou
// durante a queda fica guardado e sai inteiro, na ordem, quando o destino volta.
func TestOutboxDeliversWhatWasKeptDuringAnOutageInOrder(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	o, _ := newTestOutbox(t, store, testOutboxConfig())
	before := outboxSnapshot()

	sent := events("e", 5)
	for _, body := range sent {
		o.Enqueue("i1", hook.URL+"/hook", []byte(body), false)
	}
	if got := store.count(); got != 5 {
		t.Fatalf("eventos gravados = %d, esperado 5 (Enqueue grava antes de voltar)", got)
	}
	// Mais tentativas falharam que as cinco antigas, e nada foi descartado.
	waitFor(t, "várias tentativas falharem", func() bool { return hook.attempts.Load() >= 6 })
	if got := o.Stats().Pending; got != 5 {
		t.Fatalf("acúmulo = %d durante a queda, esperado 5", got)
	}

	hook.up.Store(true)
	waitFor(t, "a entrega de tudo", func() bool { return len(hook.got()) == 5 })
	if got := hook.got(); !equal(got, sent) {
		t.Fatalf("ordem de chegada:\n%v\nesperado:\n%v", got, sent)
	}
	waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 })
	if s := o.Stats(); s.Pending != 0 || s.PendingBytes != 0 || !s.Oldest.IsZero() {
		t.Errorf("acúmulo depois da entrega = %+v, esperado vazio", s)
	}
	after := outboxSnapshot()
	if got := after.delivered - before.delivered; got != 5 {
		t.Errorf("entregas = %d, esperado 5", got)
	}
	if after.givenUp != before.givenUp || after.maxAge != before.maxAge || after.maxEvents != before.maxEvents {
		t.Errorf("nada deveria ter sido descartado: antes %+v, depois %+v", before, after)
	}
}

// A EvoGo reinicia durante a queda: a fila nova retoma o que estava no banco,
// antes dos eventos que chegam depois da reinicialização.
func TestOutboxResumesWhatWasPendingAfterARestart(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	cfg := testOutboxConfig()

	first, _ := newTestOutbox(t, store, cfg)
	for _, body := range events("antes", 3) {
		first.Enqueue("i1", hook.URL, []byte(body), false)
	}
	waitFor(t, "uma tentativa falhar", func() bool { return hook.attempts.Load() >= 1 })
	first.Close()
	if got := store.count(); got != 3 {
		t.Fatalf("eventos no banco depois de parar = %d, esperado 3", got)
	}

	hook.up.Store(true)
	second, _ := newTestOutbox(t, store, cfg)
	second.Enqueue("i1", hook.URL, []byte(`{"event":"Message","n":"depois1"}`), false)

	want := append(events("antes", 3), `{"event":"Message","n":"depois1"}`)
	waitFor(t, "a entrega de tudo", func() bool { return len(hook.got()) == 4 })
	if got := hook.got(); !equal(got, want) {
		t.Fatalf("ordem de chegada:\n%v\nesperado:\n%v", got, want)
	}
	waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 })
}

// Uma instância com o destino fora do ar não atrasa as outras.
func TestOutboxOneInstanceDoesNotHoldTheOthers(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.respond = func(body string) int {
		if strings.Contains(body, `"lenta`) {
			return http.StatusBadGateway
		}
		return http.StatusOK
	}
	o, _ := newTestOutbox(t, newMemoryStore(), testOutboxConfig())

	for _, body := range events("lenta", 3) {
		o.Enqueue("lenta", hook.URL+"/a", []byte(body), false)
	}
	waitFor(t, "a instância lenta falhar", func() bool { return hook.attempts.Load() >= 3 })

	fast := events("rapida", 3)
	for _, body := range fast {
		o.Enqueue("rapida", hook.URL+"/b", []byte(body), false)
	}
	waitFor(t, "a instância rápida receber tudo", func() bool { return len(hook.got()) == 3 && o.Stats().Pending == 3 })
	if got := hook.got(); !equal(got, fast) {
		t.Fatalf("recebido %v, esperado %v", got, fast)
	}
	if got := o.Stats().Pending; got != 3 {
		t.Errorf("acúmulo = %d, esperado os 3 da instância lenta", got)
	}
}

// Um evento que o destino recusa (4xx) é tentado poucas vezes e descartado; os
// seguintes da mesma instância continuam saindo.
func TestOutboxDiscardsWhatTheDestinationRejects(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.up.Store(true)
	hook.respond = func(body string) int {
		if strings.Contains(body, "recusado") {
			return http.StatusBadRequest
		}
		return 0
	}
	store := newMemoryStore()
	o, _ := newTestOutbox(t, store, testOutboxConfig())
	before := outboxSnapshot()

	o.Enqueue("i1", hook.URL, []byte(`{"n":"recusado"}`), false)
	o.Enqueue("i1", hook.URL, []byte(`{"n":"aceito"}`), false)

	waitFor(t, "o evento seguinte sair", func() bool { return len(hook.got()) == 1 })
	if got := hook.got(); got[0] != `{"n":"aceito"}` {
		t.Fatalf("recebido %v", got)
	}
	waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 })
	after := outboxSnapshot()
	if got := after.givenUp - before.givenUp; got != 1 {
		t.Errorf("descartados = %d, esperado 1", got)
	}
	if got := after.attemptFailures - before.attemptFailures; got != 3 {
		t.Errorf("tentativas que falharam = %d, esperado 3", got)
	}
}

func TestRejectedStatusOnlyCoversRefusalsOfTheEventItself(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 405, 410, 413, 415, 422} {
		if !rejectedStatus(status) {
			t.Errorf("%d deveria ser recusa", status)
		}
	}
	for _, status := range []int{0, 200, 302, 408, 425, 429, 500, 502, 503, 504} {
		if rejectedStatus(status) {
			t.Errorf("%d é falha passageira, deveria ser repetido", status)
		}
	}
}

func TestOutboxBackoffDoublesUpToTheMaximumAndHonorsRetryAfter(t *testing.T) {
	o := &Outbox{cfg: OutboxConfig{MinBackoff: time.Second, MaxBackoff: time.Minute}}
	for failures, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 6: 32 * time.Second, 7: time.Minute, 500: time.Minute} {
		if got := o.backoff(failures, 0); got != want {
			t.Errorf("falha %d: espera %s, esperado %s", failures, got, want)
		}
	}
	if got := o.backoff(1, 5*time.Second); got != 5*time.Second {
		t.Errorf("Retry-After de 5 s: espera %s", got)
	}
	if got := o.backoff(1, time.Hour); got != time.Minute {
		t.Errorf("Retry-After acima do máximo: espera %s, esperado %s", got, time.Minute)
	}
	if got := parseRetryAfter("7"); got != 7*time.Second {
		t.Errorf("Retry-After 7 = %s", got)
	}
	if got := parseRetryAfter("lixo"); got != 0 {
		t.Errorf("Retry-After inválido = %s", got)
	}
}

// Passando do limite de eventos ou de bytes, saem os mais antigos que ainda não
// estão sendo entregues.
func TestOutboxDropsTheOldestWhenAnInstanceGoesOverTheLimits(t *testing.T) {
	t.Run("eventos", func(t *testing.T) {
		hook := newFakeWebhook(t)
		store := newMemoryStore()
		cfg := testOutboxConfig()
		cfg.MaxEvents = 3
		o, _ := newTestOutbox(t, store, cfg)
		before := outboxSnapshot()

		sent := events("e", 5)
		o.Enqueue("i1", hook.URL, []byte(sent[0]), false)
		waitFor(t, "o primeiro falhar", func() bool { return hook.attempts.Load() >= 1 })
		for _, body := range sent[1:] {
			o.Enqueue("i1", hook.URL, []byte(body), false)
		}
		if got := store.count(); got != 3 {
			t.Fatalf("eventos no banco = %d, esperado 3", got)
		}

		hook.up.Store(true)
		want := []string{sent[0], sent[3], sent[4]}
		waitFor(t, "a entrega", func() bool { return len(hook.got()) == 3 })
		if got := hook.got(); !equal(got, want) {
			t.Fatalf("recebido %v, esperado %v", got, want)
		}
		if got := outboxSnapshot().maxEvents - before.maxEvents; got != 2 {
			t.Errorf("descartados por quantidade = %d, esperado 2", got)
		}
	})

	t.Run("bytes", func(t *testing.T) {
		hook := newFakeWebhook(t)
		store := newMemoryStore()
		cfg := testOutboxConfig()
		big := strings.Repeat("x", 100)
		cfg.MaxBytes = 250
		o, _ := newTestOutbox(t, store, cfg)
		before := outboxSnapshot()

		o.Enqueue("i1", hook.URL, []byte("1"+big), false)
		waitFor(t, "o primeiro falhar", func() bool { return hook.attempts.Load() >= 1 })
		o.Enqueue("i1", hook.URL, []byte("2"+big), false)
		o.Enqueue("i1", hook.URL, []byte("3"+big), false)

		hook.up.Store(true)
		waitFor(t, "a entrega", func() bool { return len(hook.got()) == 2 })
		if got := hook.got(); !equal(got, []string{"1" + big, "3" + big}) {
			t.Fatalf("recebido %d eventos fora do esperado", len(got))
		}
		if got := outboxSnapshot().maxBytes - before.maxBytes; got != 1 {
			t.Errorf("descartados por tamanho = %d, esperado 1", got)
		}
		waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 })
	})
}

func TestOutboxDropsEventsOlderThanTheMaximumAge(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	clock := newFakeClock()
	cfg := testOutboxConfig()
	cfg.MaxAge = time.Hour
	o, _ := newTestOutboxWithClock(t, store, cfg, clock.now)
	before := outboxSnapshot()

	// O destino fora do ar segura o evento até ele passar da idade máxima.
	o.Enqueue("i1", hook.URL, []byte(`{"n":"velho"}`), false)
	waitFor(t, "uma tentativa falhar", func() bool { return hook.attempts.Load() >= 1 })
	if got := outboxSnapshot().maxAge - before.maxAge; got != 0 {
		t.Fatalf("descartados por idade antes da hora = %d", got)
	}
	clock.advance(time.Hour + time.Second)
	waitFor(t, "o evento passar da idade", func() bool { return outboxSnapshot().maxAge-before.maxAge == 1 })
	waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 })

	hook.up.Store(true)
	o.Enqueue("i1", hook.URL, []byte(`{"n":"novo"}`), false)
	waitFor(t, "a entrega do novo", func() bool { return len(hook.got()) == 1 })
	if got := hook.got(); got[0] != `{"n":"novo"}` {
		t.Fatalf("recebido %v", got)
	}
}

// Presença não vai para o banco nem é repetida: com a fila travada, é
// descartada na hora; com o destino no ar, sai uma vez, na ordem.
func TestOutboxNeitherKeepsNorRepeatsPresence(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	o, _ := newTestOutbox(t, store, testOutboxConfig())
	before := outboxSnapshot()

	o.Enqueue("i1", hook.URL, []byte(`{"n":"presenca-sozinha"}`), true)
	waitFor(t, "a tentativa única", func() bool { return outboxSnapshot().transient-before.transient == 1 })
	if got := hook.attempts.Load(); got != 1 {
		t.Fatalf("tentativas da presença = %d, esperado 1", got)
	}

	o.Enqueue("i1", hook.URL, []byte(`{"n":"mensagem"}`), false)
	waitFor(t, "a mensagem falhar", func() bool { return hook.attempts.Load() >= 2 })
	o.Enqueue("i1", hook.URL, []byte(`{"n":"presenca-com-fila-travada"}`), true)
	if got := outboxSnapshot().transient - before.transient; got != 2 {
		t.Fatalf("presenças descartadas = %d, esperado 2", got)
	}
	if got := store.count(); got != 1 {
		t.Fatalf("eventos no banco = %d, esperado só a mensagem", got)
	}

	// O destino voltou: a fila destrava quando a mensagem sai, e a presença
	// seguinte vai uma vez, depois dela.
	hook.up.Store(true)
	waitFor(t, "a mensagem sair", func() bool { return len(hook.got()) == 1 && o.Stats().Pending == 0 })
	o.Enqueue("i1", hook.URL, []byte(`{"n":"presenca-depois"}`), true)
	want := []string{`{"n":"mensagem"}`, `{"n":"presenca-depois"}`}
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == 2 })
	if got := hook.got(); !equal(got, want) {
		t.Fatalf("recebido %v, esperado %v", got, want)
	}
}

// Banco fora do ar: o evento fica só na memória, mas ainda sai.
func TestOutboxStillDeliversWhenTheDatabaseFails(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.up.Store(true)
	store := newMemoryStore()
	store.failInsert.Store(true)
	o, dir := newTestOutbox(t, store, testOutboxConfig())
	before := outboxSnapshot()

	o.Enqueue("i1", hook.URL, []byte(`{"n":"1"}`), false)
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == 1 })
	if got := outboxSnapshot().persistFailures - before.persistFailures; got != 1 {
		t.Errorf("falhas ao gravar = %d, esperado 1", got)
	}
	if log := readLog(t, dir, "i1"); !strings.Contains(log, "kept only in memory") {
		t.Errorf("o log deveria avisar que o evento ficou só na memória:\n%s", log)
	}
}

// Numa fila acumulada, os corpos ficam no banco, não na memória.
func TestOutboxReadsTheBodiesOfALongBacklogFromTheDatabase(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	o, _ := newTestOutbox(t, store, testOutboxConfig())

	sent := events("e", payloadsInMemory+20)
	for _, body := range sent {
		o.Enqueue("i1", hook.URL, []byte(body), false)
	}
	o.mu.Lock()
	inMemory := 0
	for _, entry := range o.lanes[laneKey{"i1", hook.URL}].entries {
		if entry.payload != nil {
			inMemory++
		}
	}
	o.mu.Unlock()
	if inMemory > payloadsInMemory {
		t.Fatalf("corpos na memória = %d, esperado no máximo %d", inMemory, payloadsInMemory)
	}

	hook.up.Store(true)
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == len(sent) })
	if got := hook.got(); !equal(got, sent) {
		t.Fatal("a fila acumulada saiu fora de ordem")
	}
}

func TestProduceSendsEachEventThroughTheOutbox(t *testing.T) {
	hook := newFakeWebhook(t)
	store := newMemoryStore()
	o, _ := newTestOutbox(t, store, testOutboxConfig())
	p := NewWebhookProducer("", nil, o, testTokens)

	if err := p.Produce("i1.message", []byte(`{"n":"msg"}`), hook.URL, "i1"); err != nil {
		t.Fatal(err)
	}
	if err := p.Produce("i1.chatpresence", []byte(`{"n":"digitando"}`), hook.URL, "i1"); err != nil {
		t.Fatal(err)
	}
	if got := store.count(); got != 1 {
		t.Fatalf("eventos no banco = %d, esperado só a mensagem (presença não é guardada)", got)
	}

	hook.up.Store(true)
	waitFor(t, "a entrega", func() bool { return len(hook.got()) >= 1 })
	if got := hook.got(); got[0] != `{"n":"msg"}` {
		t.Fatalf("recebido %v", got)
	}
}

// A URL do webhook costuma levar um token; nem a fila nem os descartes podem
// gravá-lo no log.
func TestOutboxLogsNeverContainTheURLSecrets(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.respond = func(body string) int {
		if strings.Contains(body, "recusado") {
			return http.StatusUnauthorized
		}
		return 0
	}
	cfg := testOutboxConfig()
	cfg.MaxEvents = 2
	o, dir := newTestOutbox(t, newMemoryStore(), cfg)
	url := hook.URL + "/hooks/CAMINHO-SECRETO?token=QUERY-SECRETA"

	o.Enqueue("i1", url, []byte(`{"n":"1"}`), false)
	waitFor(t, "uma falha", func() bool { return hook.attempts.Load() >= 2 })
	// O primeiro está em entrega; o segundo sai pelo limite quando o terceiro chega.
	o.Enqueue("i1", url, []byte(`{"n":"descartado-pelo-limite"}`), false)
	o.Enqueue("i1", url, []byte(`{"n":"recusado"}`), false)
	hook.up.Store(true)
	// A recusa é a última coisa que a fila registra.
	waitFor(t, "a recusa ir para o log", func() bool { return logHas(dir, "i1", "rejected by the destination") })

	log := readLog(t, dir, "i1")
	for _, secret := range []string{"CAMINHO-SECRETO", "QUERY-SECRETA"} {
		if strings.Contains(log, secret) {
			t.Errorf("o log da instância contém %q:\n%s", secret, log)
		}
	}
	for _, want := range []string{"webhook failed", "webhook delivered again", "discarded without delivery", "rejected by the destination"} {
		if !strings.Contains(log, want) {
			t.Errorf("o log deveria conter %q:\n%s", want, log)
		}
	}
}
