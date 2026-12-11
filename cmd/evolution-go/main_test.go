package main

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	webhook_producer "github.com/evolution-foundation/evolution-go/pkg/events/webhook"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	instance_repository "github.com/evolution-foundation/evolution-go/pkg/instance/repository"
)

// instancesByID faz o papel do repositório; a chave do webhook só usa
// GetInstanceByID.
type instancesByID struct {
	instance_repository.InstanceRepository
	instances map[string]*instance_model.Instance
	err       error
}

func (r instancesByID) GetInstanceByID(id string) (*instance_model.Instance, error) {
	if r.err != nil {
		return nil, r.err
	}
	if instance, ok := r.instances[id]; ok {
		return instance, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// A chave da assinatura do webhook é o token atual da instância, lido a cada
// tentativa; instância apagada descarta o evento, banco fora do ar não.
func TestInstanceWebhookTokensReadsTheCurrentTokenOfTheInstance(t *testing.T) {
	ctx := context.Background()
	const id = "0b6a9a52-3c1f-4c55-9d1e-6f1f8f2f5a10"
	instance := &instance_model.Instance{Id: id, Token: "token-1"}
	tokens := instanceWebhookTokens(instancesByID{instances: map[string]*instance_model.Instance{id: instance}})

	if got, err := tokens(ctx, id); err != nil || got != "token-1" {
		t.Fatalf("token = %q, %v; esperado token-1", got, err)
	}
	instance.Token = "token-2"
	if got, err := tokens(ctx, id); err != nil || got != "token-2" {
		t.Fatalf("depois da troca, token = %q, %v; esperado token-2", got, err)
	}

	for _, gone := range []string{"5d0c0f4e-8f43-4c1b-9d55-2f4b3c7e9a01", "nem-e-uuid"} {
		if _, err := tokens(ctx, gone); !errors.Is(err, webhook_producer.ErrInstanceGone) {
			t.Errorf("instância %q: erro %v, esperado ErrInstanceGone", gone, err)
		}
	}

	dbDown := errors.New("banco fora do ar")
	tokens = instanceWebhookTokens(instancesByID{err: dbDown})
	if _, err := tokens(ctx, id); !errors.Is(err, dbDown) || errors.Is(err, webhook_producer.ErrInstanceGone) {
		t.Errorf("banco fora do ar: erro %v, esperado o erro do banco (o evento espera)", err)
	}
}
