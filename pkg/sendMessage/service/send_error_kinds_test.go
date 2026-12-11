package send_service

import (
	"errors"
	"fmt"
	"testing"

	"go.mau.fi/whatsmeow"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/runtimestate"
	whatsmeow_service "github.com/evolution-foundation/evolution-go/pkg/whatsmeow/service"
)

// Pedido inválido recusado antes do envio: o handler responde 400
// (ErrInvalidSendInput) e o texto do erro continua o de antes.
func TestInvalidRequestsAreMarkedWithoutChangingTheText(t *testing.T) {
	fourReplies := &ButtonStruct{Buttons: []Button{{Type: "reply"}, {Type: "reply"}, {Type: "reply"}, {Type: "reply"}}}
	_, _, buttonErr := buildButtonMessage(fourReplies, nil)
	_, _, carouselErr := buildCarouselButton(CarouselButtonStruct{Type: "URL"})

	cases := []struct {
		name string
		err  error
		text string
	}{
		{"botões", buttonErr, "máximo de 3 botões do tipo 'reply' permitidos"},
		{"carrossel", carouselErr, "url button requires `url`"},
		// SendCarousel embrulha o erro do botão com o número do cartão.
		{"carrossel, com o cartão", fmt.Errorf("card 1, button 1: %w", carouselErr), "card 1, button 1: url button requires `url`"},
	}
	for _, c := range cases {
		if c.err == nil {
			t.Errorf("%s: nenhum erro", c.name)
			continue
		}
		if !errors.Is(c.err, ErrInvalidSendInput) {
			t.Errorf("%s: %q não sai como pedido inválido", c.name, c.err)
		}
		if c.err.Error() != c.text {
			t.Errorf("%s: texto %q, esperado %q", c.name, c.err, c.text)
		}
	}
}

// startFails faz o papel do whatsmeowService quando a instância não sobe.
type startFails struct {
	whatsmeow_service.WhatsmeowService
}

func (startFails) StartInstance(string) error { return errors.New("sem conexão") }

// A conferência do número embrulhava com %v o erro do cliente: a instância
// desconectada (409) chegava ao handler como um erro qualquer (500).
func TestUserCheckKeepsTheDisconnectedError(t *testing.T) {
	s := &sendService{
		whatsmeowService: startFails{},
		config:           &config.Config{CheckUserExists: true},
		clientPointer:    runtimestate.New[string, *whatsmeow.Client](),
		loggerWrapper:    logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()}),
	}

	_, err := s.validateAndCheckUserExists("5500000000000", nil, nil, nil, &instance_model.Instance{Id: "i1"})

	if !errors.Is(err, ErrNoActiveSession) {
		t.Fatalf("erro = %v, esperado ErrNoActiveSession", err)
	}
}
