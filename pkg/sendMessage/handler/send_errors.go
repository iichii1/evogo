package send_handler

import (
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	send_service "github.com/evolution-foundation/evolution-go/pkg/sendMessage/service"
	"github.com/evolution-foundation/evolution-go/pkg/sendqueue"
)

// respondSendError responde a um erro de envio:
//
//   - 400: o pedido não vira mensagem (número inválido ou fora do WhatsApp,
//     botões, mídia, campos que faltam);
//   - 409: a instância não está em condições de enviar: sem conta pareada
//     (code "instance_not_logged_in") ou sem cliente conectado
//     (code "instance_disconnected");
//   - 429: a fila de envio recusou, com o cabeçalho Retry-After (em segundos),
//     para quem envia em lote saber quando tentar de novo;
//   - 500: o resto, que pode ter acontecido depois do envio ao WhatsApp.
//
// 400 e 409 saem sempre antes de qualquer envio ao WhatsApp: quem chama pode
// tratá-los como "nada foi enviado". Antes tudo isso era 500.
func respondSendError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, send_service.ErrInvalidSendInput):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	case errors.Is(err, send_service.ErrInstanceNotLoggedIn):
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "instance_not_logged_in"})
		return
	case errors.Is(err, send_service.ErrNoActiveSession), errors.Is(err, send_service.ErrClientDisconnected):
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "instance_disconnected"})
		return
	}
	var rejected *sendqueue.RejectedError
	if errors.As(err, &rejected) {
		seconds := int(math.Ceil(rejected.RetryAfter.Seconds()))
		if seconds < 1 {
			seconds = 1
		}
		ctx.Header("Retry-After", strconv.Itoa(seconds))
		ctx.JSON(http.StatusTooManyRequests, gin.H{
			"error":      err.Error(),
			"retryAfter": seconds,
		})
		return
	}
	ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}
