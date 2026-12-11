package webhook_producer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evolution-foundation/evolution-go/pkg/metrics"
)

// signedRequest é uma tentativa como o destino a recebeu.
type signedRequest struct {
	timestamp, signature, body string
}

// signedHook é um destino falso que guarda o corpo e os cabeçalhos da
// assinatura de cada tentativa. status escolhe a resposta pelo número da
// tentativa (1, 2, ...); onRequest, se definido, roda antes da resposta.
type signedHook struct {
	*httptest.Server
	mu       sync.Mutex
	requests []signedRequest
}

func newSignedHook(t *testing.T, status func(attempt int) int, onRequest func(attempt int)) *signedHook {
	t.Helper()
	h := &signedHook{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.requests = append(h.requests, signedRequest{r.Header.Get(HeaderTimestamp), r.Header.Get(HeaderSignature), string(raw)})
		attempt := len(h.requests)
		h.mu.Unlock()
		if onRequest != nil {
			onRequest(attempt)
		}
		w.WriteHeader(status(attempt))
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *signedHook) got() []signedRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]signedRequest(nil), h.requests...)
}

// verify confere a assinatura como quem recebe confere, sem passar pelo código
// que assina: HMAC-SHA256 de "<timestamp>.<corpo recebido>" com o token.
func verify(token string, r signedRequest) bool {
	hexSignature, ok := strings.CutPrefix(r.signature, "v1=")
	if !ok || r.timestamp == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(r.timestamp + "." + r.body))
	return hmac.Equal([]byte(hexSignature), []byte(hex.EncodeToString(mac.Sum(nil))))
}

// event monta um evento como o handler monta, com o token no corpo ou sem ele.
func event(n string, withToken bool) []byte {
	fields := map[string]interface{}{
		"event":        "Message",
		"data":         map[string]interface{}{"n": n, "texto": "<b>oi</b> & até já", "id": 12345678901234567},
		"instanceId":   "i1",
		"instanceName": "Instância de teste",
	}
	if withToken {
		fields["instanceToken"] = testToken
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return raw
}

func timestamps(t *testing.T, requests []signedRequest) []int64 {
	t.Helper()
	out := make([]int64, len(requests))
	for i, r := range requests {
		ts, err := strconv.ParseInt(r.timestamp, 10, 64)
		if err != nil {
			t.Fatalf("tentativa %d: X-Evogo-Timestamp %q não é um número", i+1, r.timestamp)
		}
		out[i] = ts
	}
	return out
}

// O vetor combinado com o Whatsflow: os dois lados têm de chegar ao mesmo valor.
func TestSignatureMatchesTheVectorSharedWithTheWhatsflow(t *testing.T) {
	const want = "v1=a9777196feb3bbf3a7f19f19b4dadb894610fe5dd00e410ff5aa66b1ff42d3d6"
	body := []byte(`{"a":1}`)
	if got := signature("test-token", 1700000000, body); got != want {
		t.Fatalf("signature = %s, esperado %s", got, want)
	}

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	sign(req, "test-token", time.Unix(1700000000, 999_000_000), body)
	if got := req.Header.Get("X-Evogo-Timestamp"); got != "1700000000" {
		t.Errorf("X-Evogo-Timestamp = %q, esperado os segundos Unix", got)
	}
	if got := req.Header.Get("X-Evogo-Signature"); got != want {
		t.Errorf("X-Evogo-Signature = %q, esperado %q", got, want)
	}
}

func TestWithoutInstanceTokenRemovesOnlyTheToken(t *testing.T) {
	if got, want := withoutInstanceToken(event("1", true)), event("1", false); !bytes.Equal(got, want) {
		t.Errorf("sem o token:\n%s\nesperado:\n%s", got, want)
	}

	// Nem vazio o campo fica.
	if got := withoutInstanceToken([]byte(`{"event":"X","instanceToken":""}`)); string(got) != `{"event":"X"}` {
		t.Errorf("token vazio: %s", got)
	}

	// Só o campo do primeiro nível é do evento; o mesmo nome dentro dos dados,
	// num texto por exemplo, é conteúdo e fica.
	for _, payload := range []string{
		`{"event":"Message","data":{"texto":"o campo \"instanceToken\" sumiu"}}`,
		`{"event":"Message","data":{"instanceToken":"de outra coisa"}}`,
		`não é JSON "instanceToken"`,
		`{"event":"Message"}`,
	} {
		if got := withoutInstanceToken([]byte(payload)); string(got) != payload {
			t.Errorf("%s mudou para %s", payload, got)
		}
	}
}

// Cada tentativa é assinada de novo, com a hora dela e o token que a instância
// tem naquele momento; o corpo vai sem o token e é gravado sem ele.
func TestOutboxSignsEachAttemptAgainWithTheCurrentTimeAndToken(t *testing.T) {
	clock := newFakeClock()
	var token atomic.Value
	token.Store("token-antigo")
	hook := newSignedHook(t, func(attempt int) int {
		if attempt < 3 {
			return http.StatusServiceUnavailable
		}
		return http.StatusNoContent
	}, func(attempt int) {
		clock.advance(time.Second) // a tentativa seguinte sai um segundo depois
		if attempt == 1 {
			token.Store("token-novo") // e o token foi trocado entre a 1ª e a 2ª
		}
	})
	tokens := func(_ context.Context, instanceID string) (string, error) {
		if instanceID != "i1" {
			return "", fmt.Errorf("instância inesperada %q", instanceID)
		}
		return token.Load().(string), nil
	}
	store := newMemoryStore()
	o, _ := newTestOutboxWith(t, store, tokens, testOutboxConfig(), clock.now)
	p := NewWebhookProducer("", nil, o, tokens)

	if err := p.Produce("i1.message", event("1", true), hook.URL, "i1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == 3 && store.count() == 0 })

	want := string(event("1", false))
	store.mu.Lock()
	inserted := append([]string(nil), store.inserted...)
	store.mu.Unlock()
	if len(inserted) != 1 || inserted[0] != want {
		t.Errorf("gravado no banco %q, esperado o evento sem o token", inserted)
	}

	requests := hook.got()
	ts := timestamps(t, requests)
	start := newFakeClock().now().Unix()
	for i, r := range requests {
		if r.body != want {
			t.Errorf("tentativa %d: corpo %s, esperado %s", i+1, r.body, want)
		}
		if strings.Contains(r.body, "instanceToken") || strings.Contains(r.body, "token-") {
			t.Errorf("tentativa %d: o corpo leva o token: %s", i+1, r.body)
		}
		if ts[i] != start+int64(i) {
			t.Errorf("tentativa %d: timestamp %d, esperado %d (a hora da tentativa)", i+1, ts[i], start+int64(i))
		}
	}
	for i, key := range []string{"token-antigo", "token-novo", "token-novo"} {
		if !verify(key, requests[i]) {
			t.Errorf("tentativa %d: a assinatura não confere com %s", i+1, key)
		}
	}
}

// Instância apagada: o que ela tinha na fila sai sem entrega e sem travar as
// outras.
func TestOutboxDiscardsTheEventsOfADeletedInstance(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.up.Store(true)
	tokens := func(_ context.Context, instanceID string) (string, error) {
		if instanceID == "apagada" {
			return "", ErrInstanceGone
		}
		return testToken, nil
	}
	store := newMemoryStore()
	o, _ := newTestOutboxWith(t, store, tokens, testOutboxConfig(), time.Now)
	before := metrics.WebhookDroppedInstanceGone.Value()

	for _, body := range events("apagada", 3) {
		o.Enqueue("apagada", hook.URL, []byte(body), false)
	}
	o.Enqueue("viva", hook.URL, []byte(`{"n":"viva"}`), false)

	waitFor(t, "o banco esvaziar", func() bool { return store.count() == 0 && len(hook.got()) == 1 })
	if got := metrics.WebhookDroppedInstanceGone.Value() - before; got != 3 {
		t.Errorf("descartados por instância apagada = %d, esperado 3", got)
	}
	if got := hook.got(); got[0] != `{"n":"viva"}` || hook.attempts.Load() != 1 {
		t.Errorf("o destino recebeu %v em %d tentativas, esperado só o evento da instância viva", got, hook.attempts.Load())
	}
}

// Sem o token não há assinatura: o evento espera o banco voltar, nunca sai sem
// ela.
func TestOutboxWaitsWhileTheTokenCannotBeRead(t *testing.T) {
	hook := newFakeWebhook(t)
	hook.up.Store(true)
	var lookups atomic.Int32
	tokens := func(context.Context, string) (string, error) {
		if lookups.Add(1) <= 3 {
			return "", errors.New("banco fora do ar")
		}
		return testToken, nil
	}
	store := newMemoryStore()
	o, dir := newTestOutboxWith(t, store, tokens, testOutboxConfig(), time.Now)
	before := outboxSnapshot()

	o.Enqueue("i1", hook.URL, []byte(`{"n":"1"}`), false)
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == 1 && store.count() == 0 })
	if got := hook.attempts.Load(); got != 1 {
		t.Errorf("tentativas = %d, esperado 1 (nenhuma sem assinatura)", got)
	}
	if got := lookups.Load(); got != 4 {
		t.Errorf("leituras do token = %d, esperado 4", got)
	}
	after := outboxSnapshot()
	if after.givenUp != before.givenUp || after.maxAge != before.maxAge || after.attemptFailures != before.attemptFailures {
		t.Errorf("nada deveria ter falhado nem sido descartado: antes %+v, depois %+v", before, after)
	}
	if log := readLog(t, dir, "i1"); !strings.Contains(log, "could not read the signing key") {
		t.Errorf("o log deveria avisar que o token não foi lido:\n%s", log)
	}
}

// A entrega só em memória (WEBHOOK_OUTBOX_ENABLED=false) assina do mesmo jeito:
// cada tentativa com a hora dela e o token do momento.
func TestWebhookWithoutOutboxSignsEachAttemptAgain(t *testing.T) {
	p, _ := newProducer(t)
	clock := newFakeClock()
	p.now = clock.now
	var token atomic.Value
	token.Store("token-antigo")
	p.tokens = func(context.Context, string) (string, error) { return token.Load().(string), nil }
	hook := newSignedHook(t, func(attempt int) int {
		if attempt < 3 {
			return http.StatusBadGateway
		}
		return http.StatusOK
	}, func(attempt int) {
		clock.advance(time.Second)
		if attempt == 1 {
			token.Store("token-novo")
		}
	})

	p.sendWebhookWithRetry(hook.URL, event("1", false), 5, time.Millisecond, "i1")

	requests := hook.got()
	if len(requests) != 3 {
		t.Fatalf("tentativas = %d, esperado 3", len(requests))
	}
	ts := timestamps(t, requests)
	start := newFakeClock().now().Unix()
	for i, key := range []string{"token-antigo", "token-novo", "token-novo"} {
		if !verify(key, requests[i]) {
			t.Errorf("tentativa %d: a assinatura não confere com %s", i+1, key)
		}
		if ts[i] != start+int64(i) {
			t.Errorf("tentativa %d: timestamp %d, esperado %d (a hora da tentativa)", i+1, ts[i], start+int64(i))
		}
	}
}

// Sem a fila, Produce também manda o evento sem o token.
func TestWebhookWithoutOutboxSendsTheEventWithoutTheToken(t *testing.T) {
	p, dir := newProducer(t)
	hook := newSignedHook(t, func(int) int { return http.StatusOK }, nil)

	if err := p.Produce("i1.message", event("1", true), hook.URL, "i1"); err != nil {
		t.Fatal(err)
	}
	// A entrega sai numa goroutine, e o log da entrega é a última coisa que ela faz.
	waitFor(t, "a entrega", func() bool { return logHas(dir, "i1", "webhook sent successfully") })
	requests := hook.got()
	if len(requests) != 1 {
		t.Fatalf("tentativas = %d, esperado 1", len(requests))
	}
	if want := string(event("1", false)); requests[0].body != want {
		t.Errorf("corpo %s, esperado %s", requests[0].body, want)
	}
	if !verify(testToken, requests[0]) {
		t.Error("a assinatura não confere com o token da instância")
	}
}

func TestWebhookWithoutOutboxDiscardsTheEventOfADeletedInstance(t *testing.T) {
	p, _ := newProducer(t)
	p.tokens = func(context.Context, string) (string, error) { return "", ErrInstanceGone }
	hook := newSignedHook(t, func(int) int { return http.StatusOK }, nil)
	before := metrics.WebhookDroppedInstanceGone.Value()

	p.sendWebhookWithRetry(hook.URL, []byte(`{}`), 5, time.Millisecond, "apagada")
	if got := len(hook.got()); got != 0 {
		t.Errorf("tentativas = %d, esperado nenhuma", got)
	}
	if got := metrics.WebhookDroppedInstanceGone.Value() - before; got != 1 {
		t.Errorf("descartados por instância apagada = %d, esperado 1", got)
	}
}

// Nem o token nem a assinatura vão para o log, em entrega, falha ou recusa.
func TestWebhookSigningNeverLogsTheTokenOrTheSignature(t *testing.T) {
	const secret = "TOKEN-SECRETO-DA-INSTANCIA"
	tokens := func(context.Context, string) (string, error) { return secret, nil }
	check := func(t *testing.T, log string, requests []signedRequest) {
		t.Helper()
		if len(requests) == 0 {
			t.Fatal("nenhuma tentativa chegou ao destino")
		}
		leaks := []string{secret}
		for _, r := range requests {
			leaks = append(leaks, strings.TrimPrefix(r.signature, "v1="))
		}
		for _, leak := range leaks {
			if leak != "" && strings.Contains(log, leak) {
				t.Errorf("o log da instância contém %q:\n%s", leak, log)
			}
		}
	}

	t.Run("fila", func(t *testing.T) {
		// 1ª: fora do ar; 2ª: entregue; 3ª a 5ª: recusadas e descartadas.
		hook := newSignedHook(t, func(attempt int) int {
			switch attempt {
			case 1:
				return http.StatusServiceUnavailable
			case 2:
				return http.StatusNoContent
			default:
				return http.StatusUnauthorized
			}
		}, nil)
		o, dir := newTestOutboxWith(t, newMemoryStore(), tokens, testOutboxConfig(), time.Now)
		o.Enqueue("i1", hook.URL, event("1", false), false)
		o.Enqueue("i1", hook.URL, event("2", false), false)
		waitFor(t, "a recusa ir para o log", func() bool { return logHas(dir, "i1", "rejected by the destination") })
		check(t, readLog(t, dir, "i1"), hook.got())
	})

	t.Run("sem fila", func(t *testing.T) {
		hook := newSignedHook(t, func(attempt int) int {
			if attempt == 1 {
				return http.StatusServiceUnavailable
			}
			return http.StatusOK
		}, nil)
		p, dir := newProducer(t)
		p.tokens = tokens
		p.sendWebhookWithRetry(hook.URL, event("1", false), 3, time.Millisecond, "i1")
		check(t, readLog(t, dir, "i1"), hook.got())
	})
}
