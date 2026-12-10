package webhook_producer

import (
	"context"
	"errors"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type gormOutboxStore struct {
	db *gorm.DB
}

// NewGormOutboxStore guarda a fila do webhook no banco da EvoGo (a tabela
// webhook_outbox, criada pelo AutoMigrate da inicialização). O log do gorm fica
// desligado nesta tabela: uma consulta lenta seria gravada com os valores, e o
// corpo traz o token da instância e a URL pode trazer um segredo. Os erros voltam
// para quem chamou e são registrados sem os valores.
func NewGormOutboxStore(db *gorm.DB) OutboxStore {
	return &gormOutboxStore{db: db.Session(&gorm.Session{Logger: gormlogger.Discard})}
}

func (s *gormOutboxStore) Insert(ctx context.Context, event *OutboxEvent) error {
	return s.db.WithContext(ctx).Create(event).Error
}

func (s *gormOutboxStore) Payload(ctx context.Context, id int64) ([]byte, error) {
	var row OutboxEvent
	err := s.db.WithContext(ctx).Select("payload").Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errOutboxEventGone
	}
	if err != nil {
		return nil, err
	}
	return row.Payload, nil
}

func (s *gormOutboxStore) Delete(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&OutboxEvent{}).Error
}

func (s *gormOutboxStore) Pending(ctx context.Context) ([]OutboxEvent, error) {
	var rows []OutboxEvent
	err := s.db.WithContext(ctx).
		Select("id", "instance_id", "url", "size", "created_at").
		Order("id").
		Find(&rows).Error
	return rows, err
}
