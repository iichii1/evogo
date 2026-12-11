package webhook_producer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/gomessguii/logger"

	producer_interfaces "github.com/evolution-foundation/evolution-go/pkg/events/interfaces"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/metrics"
	"github.com/evolution-foundation/evolution-go/pkg/utils"
)

type webhookProducer struct {
	url           string
	loggerWrapper *logger_wrapper.LoggerManager
	// outbox guarda no banco o que não foi entregue. nil: entrega só em
	// memória, com cinco tentativas, como antes (WEBHOOK_OUTBOX_ENABLED=false).
	outbox *Outbox
	// tokens e now assinam cada tentativa da entrega só em memória; a fila
	// assina as dela.
	tokens TokenSource
	now    func() time.Time
}

// NewWebhookProducer cria o produtor do webhook. tokens dá o token atual de cada
// instância, a chave da assinatura de cada entrega (signature.go).
func NewWebhookProducer(
	url string,
	loggerWrapper *logger_wrapper.LoggerManager,
	outbox *Outbox,
	tokens TokenSource,
) producer_interfaces.Producer {
	return &webhookProducer{
		url:           url,
		loggerWrapper: loggerWrapper,
		outbox:        outbox,
		tokens:        tokensOrMissing(tokens),
		now:           time.Now,
	}
}

// transientEvents são os eventos de presença: dizem como algo está agora e
// perdem o sentido em segundos. Não são guardados nem repetidos; reenviado
// depois de uma queda, um "digitando" de minutos atrás apareceria como atual.
var transientEvents = map[string]bool{
	"presence":     true,
	"chatpresence": true,
}

// Produce entrega o evento ao webhook global (WEBHOOK_URL) e ao da instância.
// Com a fila ligada, o evento é gravado antes de Produce voltar e sai na ordem
// em que entrou, um de cada vez por instância e URL.
func (p *webhookProducer) Produce(
	queueName string,
	payload []byte,
	webhookUrl string,
	userID string,
) error {
	splitQueue := strings.Split(queueName, ".")

	if len(splitQueue) < 2 {
		return nil
	}
	transient := transientEvents[strings.ToLower(splitQueue[len(splitQueue)-1])]

	// O token da instância não vai no corpo nem fica guardado na fila: ele só
	// assina cada tentativa.
	payload = withoutInstanceToken(payload)

	for _, url := range []string{p.url, webhookUrl} {
		if url == "" {
			continue
		}
		if p.outbox != nil {
			p.outbox.Enqueue(userID, url, payload, transient)
			continue
		}
		go p.sendWebhookWithRetry(url, payload, 5, 30*time.Second, userID)
	}

	return nil
}

func (p *webhookProducer) sendWebhookWithRetry(url string, body []byte, maxRetries int, retryInterval time.Duration, userID string) {
	for i := 0; i < maxRetries; i++ {
		// Como na fila, o token é lido a cada tentativa.
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		token, err := p.tokens(ctx, userID)
		cancel()
		if errors.Is(err, ErrInstanceGone) {
			metrics.WebhookDroppedInstanceGone.Inc()
			logger.LogWarn("[WEBHOOK] webhook of a deleted instance discarded without delivery - instance: %s, url: %s", userID, utils.RedactURL(url))
			return
		}
		var responseBody []byte
		var statusCode int
		if err != nil {
			err = fmt.Errorf("could not read the signing key of the instance: %w", err)
		} else {
			err, responseBody, statusCode = p.sendWebhook(url, token, body)
		}
		if err == nil {
			metrics.WebhookDelivered.Inc()
			p.loggerWrapper.GetLogger(userID).LogInfo("[%s] webhook sent successfully - url: %s, status: %d, response: %s", userID, utils.RedactURL(url), statusCode, string(responseBody))
			return
		}
		metrics.WebhookAttemptFailures.Inc()
		p.loggerWrapper.GetLogger(userID).LogWarn("[%s] webhook failed - url: %s, attempt: %d, error: %v", userID, utils.RedactURL(url), i+1, redactErrorURL(err))

		time.Sleep(retryInterval)
	}
	metrics.WebhookGivenUp.Inc()
	p.loggerWrapper.GetLogger(userID).LogError("[%s] webhook failed after maximum retries - url: %s", userID, utils.RedactURL(url))
}

func (p *webhookProducer) sendWebhook(url, token string, body []byte) (error, []byte, int) {
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return err, nil, 0
	}

	req.Header.Set("Content-Type", "application/json")
	sign(req, token, p.now(), body)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return err, nil, 0
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("erro ao ler resposta: %v", err), nil, 0
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("received non-2xx response: " + resp.Status), responseBody, resp.StatusCode
	}

	return nil, responseBody, resp.StatusCode
}

// redactErrorURL tira a URL do erro. Os erros do cliente HTTP repetem a URL
// inteira, com a query, e ela pode trazer um token.
func redactErrorURL(err error) error {
	var urlErr *neturl.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// CreateGlobalQueues não faz nada para webhook producer
func (p *webhookProducer) CreateGlobalQueues() error {
	return nil
}
