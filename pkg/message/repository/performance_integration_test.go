//go:build integration

package message_repository_test

import (
	"context"
	"errors"
	"fmt"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	instance_repository "github.com/evolution-foundation/evolution-go/pkg/instance/repository"
	message_model "github.com/evolution-foundation/evolution-go/pkg/message/model"
	message_repository "github.com/evolution-foundation/evolution-go/pkg/message/repository"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"os"
	"testing"
)

func TestPostgresReceiptBatchAndToken(t *testing.T) {
	dsn := os.Getenv("EVOGO_TEST_POSTGRES_USERS_DSN")
	if dsn == "" {
		t.Skip("requires disposable Postgres")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	tx := db.Begin()
	defer tx.Rollback()
	if err = tx.AutoMigrate(&message_model.Message{}, &instance_model.Instance{}); err != nil {
		t.Fatal(err)
	}
	repo := message_repository.NewMessageRepository(tx)
	first := message_model.Message{MessageID: uuid.NewString(), Referral: []byte("{\"test\":true}"), Status: "Received"}
	if err = repo.InsertMessage(first); err != nil {
		t.Fatal(err)
	}
	rows := make([]message_model.Message, 501)
	for j := range rows {
		rows[j] = message_model.Message{MessageID: fmt.Sprintf("%s-%d", first.MessageID, j), Status: "Read"}
	}
	rows[0].MessageID = first.MessageID
	if err = repo.InsertReceipts(rows); err != nil {
		t.Fatal(err)
	}
	record, err := repo.GetMessageByID(first.MessageID)
	if err != nil || record.Status != "Read" || len(record.Referral) == 0 {
		t.Fatal("referral lost", err)
	}
	var n int64
	if err = tx.Model(&message_model.Message{}).Where("message_id like ?", first.MessageID+"%").Count(&n).Error; err != nil || n != 501 {
		t.Fatal("batch size", n, err)
	}
	instances := instance_repository.NewInstanceRepository(tx)
	for range 2 {
		inst := &instance_model.Instance{Id: uuid.NewString(), Name: uuid.NewString(), Token: uuid.NewString()}
		if err = tx.Create(inst).Error; err != nil {
			t.Fatal(err)
		}
		got, err := instances.WebhookToken(t.Context(), inst.Id)
		if err != nil || got != inst.Token {
			t.Fatal("wrong signing key")
		}
	}
	if _, err = instances.WebhookToken(t.Context(), uuid.NewString()); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing instance")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = instances.WebhookToken(ctx, uuid.NewString()); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}
