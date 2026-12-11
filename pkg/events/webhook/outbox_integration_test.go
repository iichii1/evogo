//go:build integration

package webhook_producer

import (
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
)

// openOutboxDB abre o banco de testes (EVOGO_TEST_POSTGRES_USERS_DSN, o mesmo
// dos outros testes de integração), cria a tabela como a inicialização faz e a
// deixa vazia.
func openOutboxDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("EVOGO_TEST_POSTGRES_USERS_DSN")
	if dsn == "" {
		t.Skip("EVOGO_TEST_POSTGRES_USERS_DSN não definido")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&OutboxEvent{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DELETE FROM webhook_outbox").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM webhook_outbox")
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	return db
}

func countRows(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&OutboxEvent{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// O caso que motivou a fila, contra o PostgreSQL de verdade: o destino cai, os
// eventos ficam na tabela, a EvoGo reinicia no meio da queda e, quando o destino
// volta, a fila nova entrega tudo na ordem e esvazia a tabela.
func TestWebhookOutboxInPostgresSurvivesAnOutageAndARestart(t *testing.T) {
	db := openOutboxDB(t)
	store := NewGormOutboxStore(db)
	hook := newFakeWebhook(t)
	cfg := testOutboxConfig()
	logs := logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()})

	sent := events("pg", 4)
	first := NewOutbox(store, testTokens, cfg, logs)
	for _, body := range sent[:3] {
		first.Enqueue("i1", hook.URL+"/hook?token=segredo", []byte(body), false)
	}
	waitFor(t, "duas tentativas falharem", func() bool { return hook.attempts.Load() >= 2 })
	first.Close()
	if got := countRows(t, db); got != 3 {
		t.Fatalf("linhas na tabela depois de parar = %d, esperado 3", got)
	}

	var stored OutboxEvent
	if err := db.Order("id").First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if string(stored.Payload) != sent[0] || stored.InstanceID != "i1" || stored.Size != int64(len(sent[0])) {
		t.Fatalf("linha gravada = %+v", stored)
	}

	hook.up.Store(true)
	second := NewOutbox(store, testTokens, cfg, logs)
	t.Cleanup(second.Close)
	second.Enqueue("i1", hook.URL+"/hook?token=segredo", []byte(sent[3]), false)

	waitFor(t, "a entrega de tudo", func() bool { return len(hook.got()) == 4 })
	if got := hook.got(); !equal(got, sent) {
		t.Fatalf("ordem de chegada:\n%v\nesperado:\n%v", got, sent)
	}
	waitFor(t, "a tabela esvaziar", func() bool { return countRows(t, db) == 0 })
}

// O que passa do limite sai também da tabela, não só da memória.
func TestWebhookOutboxInPostgresDeletesWhatItDiscards(t *testing.T) {
	db := openOutboxDB(t)
	hook := newFakeWebhook(t)
	cfg := testOutboxConfig()
	cfg.MaxEvents = 2
	o := NewOutbox(NewGormOutboxStore(db), testTokens, cfg, logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()}))
	t.Cleanup(o.Close)

	sent := events("lim", 4)
	o.Enqueue("i1", hook.URL, []byte(sent[0]), false)
	waitFor(t, "o primeiro falhar", func() bool { return hook.attempts.Load() >= 1 })
	for _, body := range sent[1:] {
		o.Enqueue("i1", hook.URL, []byte(body), false)
	}
	if got := countRows(t, db); got != 2 {
		t.Fatalf("linhas na tabela = %d, esperado 2", got)
	}
	hook.up.Store(true)
	waitFor(t, "a entrega", func() bool { return len(hook.got()) == 2 })
	if got := hook.got(); !equal(got, []string{sent[0], sent[3]}) {
		t.Fatalf("recebido %v", got)
	}
	waitFor(t, "a tabela esvaziar", func() bool { return countRows(t, db) == 0 })
}
