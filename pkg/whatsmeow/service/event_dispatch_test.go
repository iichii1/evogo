package whatsmeow_service

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
)

// orderProducer registra, por instância, a ordem em que os eventos chegam ao
// produtor do webhook. Um evento com "lento" no corpo demora para ser aceito.
type orderProducer struct {
	mu  sync.Mutex
	got map[string][]string
}

func (p *orderProducer) Produce(_ string, payload []byte, _ string, userID string) error {
	if strings.Contains(string(payload), "lento") {
		time.Sleep(30 * time.Millisecond)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.got == nil {
		p.got = make(map[string][]string)
	}
	p.got[userID] = append(p.got[userID], string(payload))
	return nil
}

func (p *orderProducer) CreateGlobalQueues() error { return nil }

func (p *orderProducer) of(instanceID string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.got[instanceID]...)
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("esperando %s: tempo esgotado", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// Cada instância recebe os eventos na ordem em que foram produzidos, mesmo
// quando um deles demora; e a demora de uma não segura a outra. Antes cada
// evento ia numa goroutine própria e um evento rápido passava o lento.
func TestDispatchWebhookKeepsTheOrderOfEachInstanceWithoutHoldingTheOthers(t *testing.T) {
	producer := &orderProducer{}
	w := &whatsmeowService{
		config:          &config.Config{},
		loggerWrapper:   logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()}),
		webhookProducer: producer,
		eventDispatcher: newEventDispatcher(),
	}
	slow := &instance_model.Instance{Id: "lenta", Webhook: "http://hook", Events: "MESSAGE"}
	fast := &instance_model.Instance{Id: "rapida", Webhook: "http://hook", Events: "MESSAGE"}
	payload := func(n string) []byte { return []byte(fmt.Sprintf(`{"event":"Message","n":"%s"}`, n)) }

	var wantSlow, wantFast []string
	for i := 1; i <= 5; i++ {
		n := fmt.Sprintf("%d", i)
		if i == 1 {
			n = "1-lento"
		}
		wantSlow = append(wantSlow, string(payload(n)))
		w.DispatchWebhook(slow, "lenta.message", payload(n))
	}
	for i := 1; i <= 5; i++ {
		wantFast = append(wantFast, string(payload(fmt.Sprintf("r%d", i))))
		w.DispatchWebhook(fast, "rapida.message", payload(fmt.Sprintf("r%d", i)))
	}

	waitUntil(t, "a instância rápida receber tudo", func() bool { return len(producer.of("rapida")) == 5 })
	if got := len(producer.of("lenta")); got == 5 {
		t.Errorf("a instância rápida só recebeu depois da lenta terminar")
	}
	waitUntil(t, "a instância lenta receber tudo", func() bool { return len(producer.of("lenta")) == 5 })

	if got := producer.of("lenta"); strings.Join(got, "|") != strings.Join(wantSlow, "|") {
		t.Errorf("ordem da instância lenta:\n%v\nesperado:\n%v", got, wantSlow)
	}
	if got := producer.of("rapida"); strings.Join(got, "|") != strings.Join(wantFast, "|") {
		t.Errorf("ordem da instância rápida:\n%v\nesperado:\n%v", got, wantFast)
	}
}

// Os eventos só chegam ao webhook pelo despachante: um "go ...CallWebhook(" em
// qualquer ponto voltaria a deixar um evento passar o anterior da mesma instância.
func TestNoEventGoesToTheWebhookInAGoroutineOfItsOwn(t *testing.T) {
	root := filepath.Join("..", "..")
	goCall := regexp.MustCompile(`\bgo\s+[\w.]+\.CallWebhook\(`)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			if goCall.MatchString(line) {
				t.Errorf("%s:%d chama CallWebhook numa goroutine própria; use DispatchWebhook", path, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
