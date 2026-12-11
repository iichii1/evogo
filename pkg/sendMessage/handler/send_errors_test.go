package send_handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	send_service "github.com/evolution-foundation/evolution-go/pkg/sendMessage/service"
	"github.com/evolution-foundation/evolution-go/pkg/sendqueue"
)

func respond(err error) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/x", func(c *gin.Context) { respondSendError(c, err) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	return w
}

func TestRespondSendErrorTurnsAFullQueueInto429WithRetryAfter(t *testing.T) {
	err := fmt.Errorf("envio: %w", &sendqueue.RejectedError{Reason: sendqueue.ErrQueueFull, RetryAfter: 12400 * time.Millisecond})

	w := respond(err)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, esperado 429: %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Retry-After"); got != "13" {
		t.Errorf("Retry-After = %q, esperado 13 (arredondado para cima)", got)
	}
	if !strings.Contains(w.Body.String(), `"retryAfter":13`) {
		t.Errorf("corpo = %s", w.Body)
	}
}

func TestRespondSendErrorRetryAfterIsAtLeastOneSecond(t *testing.T) {
	w := respond(&sendqueue.RejectedError{Reason: sendqueue.ErrQueueTimeout, RetryAfter: 10 * time.Millisecond})
	if got := w.Header().Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After = %q, esperado 1", got)
	}
}

// Instância que não pode enviar agora: 409 com um código, e o texto de antes.
// Antes era 500, que quem chama lê como "pode ter sido enviado".
func TestRespondSendErrorTurnsAnInstanceThatCannotSendInto409(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{fmt.Errorf("failed to connect client: %w", send_service.ErrInstanceNotLoggedIn), "instance_not_logged_in"},
		{send_service.ErrNoActiveSession, "instance_disconnected"},
		{send_service.ErrClientDisconnected, "instance_disconnected"},
	}
	for _, c := range cases {
		w := respond(c.err)
		if w.Code != http.StatusConflict {
			t.Errorf("%v: status %d, esperado 409", c.err, w.Code)
			continue
		}
		if !strings.Contains(w.Body.String(), `"code":"`+c.code+`"`) || !strings.Contains(w.Body.String(), c.err.Error()) {
			t.Errorf("%v: corpo = %s", c.err, w.Body)
		}
	}
}

func TestRespondSendErrorTurnsAnInvalidRequestInto400(t *testing.T) {
	w := respond(fmt.Errorf("envio: %w", send_service.ErrInvalidSendInput))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, esperado 400", w.Code)
	}
}

// O resto segue como antes: 500 com o texto do erro (pode ter vindo depois do
// envio ao WhatsApp).
func TestRespondSendErrorKeepsTheOtherErrorsAs500(t *testing.T) {
	w := respond(errors.New("message 3EB0 failed: context deadline exceeded"))

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, esperado 500", w.Code)
	}
	if w.Header().Get("Retry-After") != "" {
		t.Error("Retry-After só vale para a fila")
	}
	if !strings.Contains(w.Body.String(), "context deadline exceeded") {
		t.Errorf("corpo = %s", w.Body)
	}
}

func TestParseExpirationForm(t *testing.T) {
	if got, err := parseExpirationForm(""); got != nil || err != nil {
		t.Fatalf("vazio: %v, %v", got, err)
	}
	got, err := parseExpirationForm("604800")
	if err != nil || got == nil || *got != 604800 {
		t.Fatalf("número: %v, %v", got, err)
	}
	for _, bad := range []string{"-1", "abc", "99999999999"} {
		if _, err := parseExpirationForm(bad); err == nil {
			t.Errorf("%q deveria dar erro", bad)
		}
	}
}
